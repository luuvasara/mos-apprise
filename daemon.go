package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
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

// find tells "no such destination" apart from "the store cannot be read".
func find(id string) (Destination, bool, error) {
	s, err := loadStore()
	if err != nil {
		return Destination{}, false, err
	}
	for _, x := range s.Destinations {
		if x.ID == id {
			return x, true, nil
		}
	}
	return Destination{}, false, nil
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
	said := false
	for try := 0; ; {
		d.slots <- struct{}{}
		// read only now: it may have been changed while this waited for its turn
		x, ok, err := find(id)
		if err != nil {
			// the message stays until the store can be read again
			<-d.slots
			if !said {
				log.Print(err)
				said = true
			}
			time.Sleep(retryAfter[0])
			continue
		}
		if !ok || !x.Enabled {
			<-d.slots
			d.change(id, func(st *Status) { st.Waiting, st.Retrying = len(q), false })
			return
		}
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
		try++
	}
}

// notice tells MOS that a destination failed, so it shows on MOS's own page and goes to
// MOS's own providers.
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
	text := fmt.Sprintf("Could not send to %s after %d tries. %s See Plugins, Apprise.", cut(x.Name, 60), len(retryAfter)+1, why)
	if err := tell("delivery failed", text, "warning"); err != nil {
		log.Print("MOS was not told: ", err)
	}
}

// tell sends MOS a notification of our own, marked so that it never comes back here.
func tell(title, text, priority string) error {
	// mos-notify reads at most 1024 bytes of a message
	var b []byte
	for n := 600; ; n -= 100 {
		b, _ = json.Marshal(map[string]string{"title": noticeMark + title, "message": cut(text, n), "priority": priority})
		if len(b) <= 1000 || n <= 100 {
			break
		}
	}
	c, err := net.DialTimeout("unix", notifySocket, 5*time.Second)
	if err != nil {
		return err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	_, err = c.Write(b)
	return err
}

// serve runs the service until it is told to stop: it reads MOS's message log and opens
// no port.
func serve() error {
	unlock, err := lock("serve.lock")
	if err != nil {
		return err
	}
	defer unlock()
	d := newDaemon()
	if err := writeFile(statusPath(), d.status); err != nil {
		return err
	}
	if err := os.Remove(faultPath()); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	w := newWatcher()
	var (
		trouble fault
		probed  time.Time // when MOS was given a message to see that the log appears
		pending []Message // not yet in a queue, because the store could not be read
		said    = ""
		ready   = false
	)
	for ; ; time.Sleep(pollEvery) {
		msgs, err := w.poll()
		_, serr := os.Stat(messageLog)
		missing := errors.Is(serr, fs.ErrNotExist)
		switch {
		case !missing:
			probed = time.Time{}
		case probed.IsZero():
			// No log is usual on a server without a notification since its start, and it may
			// be taken away later: give MOS a message and see that the log appears.
			terr := tell("check", "The Apprise plugin checks that it can follow MOS's notifications.", "info")
			if terr != nil {
				err = fmt.Errorf("MOS's notification service cannot be reached: %w", terr)
			} else {
				probed = time.Now()
			}
		case err == nil && time.Since(probed) >= faultAfter:
			err = fmt.Errorf("MOS does not write its notification log %s: a message given to it did not appear there", messageLog)
			trouble.since = probed
		}
		trouble.note(err)
		for _, m := range msgs {
			if i, nonce, ok := testNonce(m.Title); ok {
				go d.testRun(nonce, m.Title[:i]+"Test", m.Body)
				continue
			}
			pending = append(pending, m)
		}
		if len(pending) > queueLength {
			log.Printf("%d messages dropped while the destinations could not be read", len(pending)-queueLength)
			pending = pending[len(pending)-queueLength:]
		}
		if len(pending) > 0 {
			s, err := loadStore()
			switch {
			case err == nil:
				for _, m := range pending {
					d.accept(s, m)
				}
				pending, said = nil, ""
			case err.Error() != said:
				said = err.Error()
				log.Print(err)
			}
		}
		if len(pending) == 0 {
			if err := w.keep(); err != nil {
				log.Print("what was seen is not noted: ", err)
			}
		}
		// from here on nothing that arrives is missed
		if !ready {
			if err := os.WriteFile(readyPath(), []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
				return err
			}
			ready = true
		}
	}
}
