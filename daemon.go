package main

import (
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	noticeMark  = "mos-apprise: " // in the title of our own notices; such a message is never forwarded
	queueLength = 50
)

var (
	retryAfter   = []time.Duration{30 * time.Second, 2 * time.Minute, 10 * time.Minute}
	noticeEvery  = time.Hour
	notifySocket = "/run/mos-notify.sock"
)

type Message struct {
	Title string `json:"title"`
	Body  string `json:"body"`
	Level string `json:"level"`
}

type Status struct {
	LastSent  string `json:"lastSent,omitempty"`
	LastError string `json:"lastError,omitempty"`
	ErrorAt   string `json:"errorAt,omitempty"`
	Waiting   int    `json:"waiting"`
	Retrying  bool   `json:"retrying"`
	Dropped   int    `json:"dropped"`
}

// kind is Apprise's message type for a MOS level.
func kind(level string) string {
	switch level {
	case "warning":
		return "warning"
	case "alert":
		return "failure"
	}
	return "info"
}

type daemon struct {
	mu      sync.Mutex
	queues  map[string]chan Message
	status  map[string]*Status
	noticed map[string]time.Time
	slots   chan struct{} // sends at the same time: each is a Python process of some 40 MB
}

func newDaemon() *daemon {
	return &daemon{queues: map[string]chan Message{}, status: map[string]*Status{}, noticed: map[string]time.Time{}, slots: make(chan struct{}, 2)}
}

func statusPath() string { return filepath.Join(runDir, "status.json") }

func (d *daemon) change(id string, f func(*Status)) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.status[id] == nil {
		d.status[id] = &Status{}
	}
	f(d.status[id])
	if err := writeFile(statusPath(), d.status); err != nil {
		log.Print("status not written: ", err)
	}
}

func find(id string) (Destination, bool) {
	s, err := loadStore()
	if err != nil {
		log.Print(err)
	}
	for _, x := range s.Destinations {
		if x.ID == id {
			return x, true
		}
	}
	return Destination{}, false
}

// accept puts a message into the queue of every destination that wants its level.
func (d *daemon) accept(s Store, m Message) {
	if strings.Contains(m.Title, noticeMark) {
		return
	}
	for _, x := range s.Destinations {
		if !x.Enabled || !slices.Contains(x.Levels, m.Level) {
			continue
		}
		d.mu.Lock()
		q := d.queues[x.ID]
		if q == nil {
			q = make(chan Message, queueLength)
			d.queues[x.ID] = q
			go d.work(x.ID, q)
		}
		d.mu.Unlock()
		select {
		case q <- m:
			d.change(x.ID, func(st *Status) { st.Waiting = len(q) })
		default:
			d.change(x.ID, func(st *Status) { st.Dropped++ })
		}
	}
}

// work sends the messages of one destination in order, so a slow one holds up no other.
func (d *daemon) work(id string, q chan Message) {
	for m := range q {
		d.one(id, q, m)
	}
}

func (d *daemon) one(id string, q chan Message, m Message) {
	for try := 0; ; try++ {
		x, ok := find(id)
		if !ok || !x.Enabled {
			d.change(id, func(st *Status) { st.Waiting, st.Retrying = len(q), false })
			return
		}
		d.slots <- struct{}{}
		r := deliver(x, m.Title, m.Body, kind(m.Level), false)
		<-d.slots
		now := time.Now().Format(time.RFC3339)
		if r.OK {
			d.change(id, func(st *Status) { *st = Status{LastSent: now, Waiting: len(q), Dropped: st.Dropped} })
			return
		}
		last := try >= len(retryAfter)
		d.change(id, func(st *Status) { st.LastError, st.ErrorAt, st.Waiting, st.Retrying = r.Text(), now, len(q), !last })
		log.Printf("sending to %q failed (try %d of %d): %s", x.Name, try+1, len(retryAfter)+1, r.Text())
		if last {
			d.notice(x, r.Text())
			return
		}
		time.Sleep(retryAfter[try])
	}
}

// notice tells MOS that a destination failed, so it shows on MOS's own page and goes to
// MOS's own providers. It is marked so that it never comes back here.
func (d *daemon) notice(x Destination, why string) {
	d.mu.Lock()
	recent := time.Since(d.noticed[x.ID]) < noticeEvery
	if !recent {
		d.noticed[x.ID] = time.Now()
	}
	d.mu.Unlock()
	if recent {
		return
	}
	// mos-notify reads at most 1024 bytes of a message
	text := fmt.Sprintf("Could not send to %s after %d tries. %s See Plugins, Apprise.", cut(x.Name, 60), len(retryAfter)+1, why)
	var b []byte
	for n := 600; ; n -= 100 {
		b, _ = json.Marshal(map[string]string{"title": noticeMark + "delivery failed", "message": cut(text, n), "priority": "warning"})
		if len(b) <= 1000 || n <= 100 {
			break
		}
	}
	c, err := net.DialTimeout("unix", notifySocket, 5*time.Second)
	if err != nil {
		log.Print("MOS was not told: ", err)
		return
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.Write(b); err != nil {
		log.Print("MOS was not told: ", err)
	}
}

// ServeHTTP takes what MOS's provider posts. It answers at once: mos-notify waits
// without a time limit.
func (d *daemon) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s, err := loadStore()
	if err != nil {
		log.Print(err)
		http.Error(w, "store not readable", http.StatusInternalServerError)
		return
	}
	got := []byte(r.Header.Get("Authorization"))
	if s.Token == "" || subtle.ConstantTimeCompare(got, []byte("Bearer "+s.Token)) != 1 {
		http.Error(w, "wrong or missing token", http.StatusUnauthorized)
		return
	}
	if r.Method != http.MethodPost || r.URL.Path != providerPath {
		http.NotFound(w, r)
		return
	}
	var m Message
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&m); err != nil || m.Body == "" {
		http.Error(w, "expected JSON with title, body and level", http.StatusBadRequest)
		return
	}
	d.accept(s, m)
	w.WriteHeader(http.StatusAccepted)
}

// serve runs the service until it is told to stop. It listens on this machine only.
func serve() error {
	s, err := loadStore()
	if err != nil {
		return err
	}
	unlock, err := lock("serve.lock")
	if err != nil {
		return err
	}
	defer unlock()
	l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", s.Port))
	if err != nil {
		return err
	}
	d := newDaemon()
	if err := writeFile(statusPath(), d.status); err != nil {
		return err
	}
	// only now: the port is ours
	if err := os.WriteFile(readyPath(), []byte(readyNote(os.Getpid(), s.Port)), 0o600); err != nil {
		return err
	}
	srv := &http.Server{Handler: d, ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second, IdleTimeout: 30 * time.Second}
	return srv.Serve(l)
}
