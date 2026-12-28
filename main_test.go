package main

import (
	"encoding/json"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// sandbox points every path into a test folder. The helper is a shell script that logs
// the job it was given and answers with what the test put into "answer".
func sandbox(t *testing.T) string {
	dir := t.TempDir()
	// run as root, the program starts the helper as nobody: let it in
	must(t, os.Chmod(filepath.Dir(dir), 0o755))
	must(t, os.Chmod(dir, 0o777))
	storeDir, runDir, providerDir = filepath.Join(dir, "store"), filepath.Join(dir, "run"), filepath.Join(dir, "providers")
	python, sender = "/bin/sh", filepath.Join(dir, "send.sh")
	notifySocket = filepath.Join(dir, "notify.sock")
	restartNotify = func() error { return nil }
	retryAfter = []time.Duration{time.Millisecond, time.Millisecond}
	noticeEvery = time.Hour
	// python is called as "python -I -B sender"; sh takes -I no better than a script would
	stub := filepath.Join(dir, "python")
	write(t, stub, "#!/bin/sh\nexec /bin/sh \"$3\"\n", 0o755)
	python = stub
	write(t, sender, "cat >>"+dir+"/jobs; echo >>"+dir+"/jobs; cat "+dir+"/answer\n", 0o644)
	answer(t, dir, Result{OK: true})
	if err := makeRunDir(); err != nil {
		t.Fatal(err)
	}
	return dir
}

func write(t *testing.T, path, s string, mode os.FileMode) {
	if err := os.WriteFile(path, []byte(s), mode); err != nil {
		t.Fatal(err)
	}
}

func answer(t *testing.T, dir string, r Result) {
	b, _ := json.Marshal(r)
	write(t, filepath.Join(dir, "answer"), string(b), 0o644)
}

func jobs(dir string) int {
	b, _ := os.ReadFile(filepath.Join(dir, "jobs"))
	return strings.Count(string(b), `"url"`)
}

func ntfy(levels ...string) Destination {
	return Destination{Service: "ntfy", Name: "phone", Enabled: true, Levels: levels,
		Values: map[string]string{"server": "https://ntfy.example.org", "topic": "secrettopic123", "token": "tk_supersecret99"}}
}

func must(t *testing.T, err error) {
	if err != nil {
		t.Helper()
		t.Fatal(err)
	}
}

func first(t *testing.T) Destination {
	s, err := loadStore()
	must(t, err)
	return s.Destinations[0]
}

func TestSecretsNeverLeaveTheStore(t *testing.T) {
	sandbox(t)
	must(t, save(ntfy("alert")))
	st, err := state()
	must(t, err)
	b, _ := json.Marshal(st)
	for _, secret := range []string{"secrettopic123", "tk_supersecret99"} {
		if strings.Contains(string(b), secret) {
			t.Errorf("the page gets %s", secret)
		}
	}
	// control: the store does hold them, and the public value is shown
	raw, _ := os.ReadFile(storePath())
	if !strings.Contains(string(raw), "tk_supersecret99") || !strings.Contains(string(b), "ntfy.example.org") {
		t.Fatal("control failed: the test looks in the wrong place")
	}
	if fi, _ := os.Stat(storePath()); fi.Mode().Perm() != 0o600 {
		t.Errorf("store mode %v", fi.Mode().Perm())
	}
}

func TestAnswersAreRedacted(t *testing.T) {
	dir := sandbox(t)
	d := ntfy("alert")
	answer(t, dir, Result{Messages: []string{"bad token tk_supersecret99"}, Answers: []Answer{{Host: "h", Status: 403, Body: `{"topic":"secrettopic123"}`}}})
	r := deliver(d, "t", "b", "info", false)
	if s := r.Text(); strings.Contains(s, "tk_super") || strings.Contains(s, "secrettopic") || !strings.Contains(s, "403") {
		t.Errorf("not redacted: %s", s)
	}
}

func TestEmptySecretIsKeptOnlyForTheSameServer(t *testing.T) {
	sandbox(t)
	must(t, save(ntfy("alert")))
	d := first(t)
	edit := Destination{ID: d.ID, Service: "ntfy", Name: "x", Enabled: true, Levels: []string{"alert"},
		Values: map[string]string{"server": "https://ntfy.example.org", "topic": "", "token": ""}}
	must(t, save(edit))
	if first(t).Values["token"] != "tk_supersecret99" {
		t.Fatal("the token was lost")
	}
	edit.Values = map[string]string{"server": "https://other.example.net", "topic": "", "token": ""}
	if err := save(edit); err == nil || !strings.Contains(err.Error(), "server changed") {
		t.Fatalf("a saved secret would go to another server: %v", err)
	}
}

func TestSaveRefuses(t *testing.T) {
	sandbox(t)
	for name, d := range map[string]Destination{
		"no level":    ntfy(),
		"wrong level": ntfy("loud"),
		"no topic":    {Service: "ntfy", Levels: []string{"alert"}, Values: map[string]string{"server": "https://a.example"}},
		"bad server":  {Service: "gotify", Levels: []string{"alert"}, Values: map[string]string{"server": "ftp://a", "token": "abc"}},
		"bad webhook": {Service: "discord", Levels: []string{"alert"}, Values: map[string]string{"webhook": "https://evil.example/api/webhooks/1/2"}},
		"no scheme":   {Service: "url", Levels: []string{"alert"}, Values: map[string]string{"url": "hello"}},
		"unknown":     {Service: "nope", Levels: []string{"alert"}},
		"gone":        {ID: "abcdef", Service: "url", Levels: []string{"alert"}, Values: map[string]string{"url": "json://h"}},
	} {
		if err := save(d); err == nil {
			t.Errorf("%s: saved", name)
		}
	}
}

func TestEveryServiceBuildsFromItsExamples(t *testing.T) {
	for _, s := range services {
		d := Destination{Service: s.Key, Values: map[string]string{}}
		for _, f := range s.Fields {
			if f.Hint == "" || f.Example == "" {
				t.Errorf("%s %s: no hint or example", s.Key, f.Key)
			}
			d.Values[f.Key] = f.Example
		}
		if a, err := address(d); err != nil || !strings.Contains(a, "://") {
			t.Errorf("%s: %q %v", s.Key, a, err)
		}
	}
	if len(services) != 11 {
		t.Errorf("ten services and the free address expected, got %d", len(services))
	}
}

func post(d *daemon, token, level, title string) int {
	b, _ := json.Marshal(Message{Title: title, Body: "disk 3", Level: level})
	r := httptest.NewRequest(http.MethodPost, providerPath, strings.NewReader(string(b)))
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	d.ServeHTTP(w, r)
	return w.Code
}

func wait(t *testing.T, what string, ok func() bool) {
	for range 500 {
		if ok() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("waited in vain for " + what)
}

func (d *daemon) get(id string) Status {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.status[id] == nil {
		return Status{}
	}
	return *d.status[id]
}

func TestDaemonNeedsTheTokenAndHonoursLevels(t *testing.T) {
	dir := sandbox(t)
	must(t, save(ntfy("alert")))
	s, err := loadStore()
	must(t, err)
	d := newDaemon()
	if c := post(d, "wrong", "alert", "x"); c != http.StatusUnauthorized {
		t.Fatalf("wrong token: %d", c)
	}
	if c := post(d, s.Token, "normal", "x"); c != http.StatusAccepted {
		t.Fatal(c)
	}
	post(d, s.Token, "alert", "host - "+noticeMark+"delivery failed")
	post(d, s.Token, "alert", "x")
	id := s.Destinations[0].ID
	wait(t, "a send", func() bool { return d.get(id).LastSent != "" })
	if n := jobs(dir); n != 1 {
		t.Fatalf("%d sends; only the alert that is not our own notice should go", n)
	}
}

func TestRetriesAreLimitedAndMOSIsToldOnce(t *testing.T) {
	dir := sandbox(t)
	l, err := net.Listen("unix", notifySocket)
	must(t, err)
	defer l.Close()
	notices := make(chan string, 10)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			b := make([]byte, 4096)
			n, _ := c.Read(b)
			notices <- string(b[:n])
			c.Close()
		}
	}()
	long := ntfy("alert")
	long.Name = strings.Repeat("é", 29)
	must(t, save(long))
	answer(t, dir, Result{Messages: []string{strings.Repeat("\"broken\" ", 90) + "tk_supersecret99"}})
	s, _ := loadStore()
	d := newDaemon()
	post(d, s.Token, "alert", "one")
	post(d, s.Token, "alert", "two")
	id := s.Destinations[0].ID
	wait(t, "both to fail", func() bool { return jobs(dir) == 6 && !d.get(id).Retrying && d.get(id).Waiting == 0 })
	time.Sleep(100 * time.Millisecond)
	if jobs(dir) != 6 {
		t.Fatalf("%d sends, 2 messages x 3 tries expected", jobs(dir))
	}
	n := <-notices
	if len(notices) != 0 {
		t.Error("more than one notice within the hour")
	}
	if len(n) > 1024 || !strings.Contains(n, noticeMark) || strings.Contains(n, "tk_super") || !json.Valid([]byte(n)) {
		t.Errorf("notice of %d bytes: %s", len(n), n)
	}
	if st := d.get(id); st.LastError == "" || st.LastSent != "" {
		t.Errorf("status: %+v", st)
	}
}

func TestProviderIsOursOrLeftAlone(t *testing.T) {
	sandbox(t)
	restarts := 0
	restartNotify = func() error { restarts++; return nil }
	s, err := update(func(*Store) error { return nil })
	must(t, err)
	must(t, connect(s))
	must(t, connect(s))
	if restarts != 1 {
		t.Fatalf("%d restarts; an unchanged provider must not restart MOS's service", restarts)
	}
	p, _, ours, err := current()
	must(t, err)
	if !ours || !slices.Contains(p.Levels, "info") {
		t.Fatalf("%+v", p)
	}
	// what the admin chose on MOS's page stays
	p.Enabled, p.Levels = false, []string{"alert"}
	must(t, writeFile(providerFile(), p))
	s.Port = 9999
	must(t, connect(s))
	p, _, _, _ = current()
	if p.Enabled || len(p.Levels) != 1 || !strings.Contains(p.URL, ":9999/") {
		t.Fatalf("%+v", p)
	}
	must(t, disconnect())
	if _, found, _, _ := current(); found {
		t.Fatal("still there")
	}
	foreign := `{"url":"http://apprise.lan:8000/notify/x","enabled":true}`
	write(t, providerFile(), foreign, 0o644)
	if err := connect(s); err == nil {
		t.Fatal("someone else's provider was overwritten")
	}
	must(t, disconnect())
	if b, _ := os.ReadFile(providerFile()); string(b) != foreign {
		t.Fatal("someone else's provider was touched")
	}
}

func TestDamagedStoreAndLinksAreNotUsed(t *testing.T) {
	dir := sandbox(t)
	must(t, os.MkdirAll(storeDir, 0o700))
	write(t, storePath(), "{broken", 0o600)
	if err := save(ntfy("alert")); err == nil {
		t.Fatal("a damaged store was overwritten")
	}
	write(t, filepath.Join(dir, "other"), "{}", 0o600)
	must(t, os.Remove(storePath()))
	must(t, os.Symlink(filepath.Join(dir, "other"), storePath()))
	if _, err := loadStore(); err == nil {
		t.Fatal("a link was followed")
	}
}

// A field with choices takes each of them and nothing else.
func TestChoices(t *testing.T) {
	d := Destination{Service: "email", Values: map[string]string{"host": "smtp.example.com", "from": "a@example.com", "to": "b@example.com"}}
	for _, v := range []string{"", "starttls", "tls", "none"} {
		d.Values["security"] = v
		if _, err := address(d); err != nil {
			t.Errorf("%q refused: %v", v, err)
		}
	}
	d.Values["security"] = "ssl"
	if _, err := address(d); err == nil {
		t.Error("a value that is no choice was taken")
	}
}

// TestMain lets the test program stand in for the service: started under the name
// mos-apprise it serves, or with APPRISE_TEST_IDLE only waits without listening.
func TestMain(m *testing.M) {
	if filepath.Base(os.Args[0]) == "mos-apprise" && len(os.Args) > 1 && os.Args[1] == "serve" {
		if os.Getenv("APPRISE_TEST_IDLE") != "" {
			time.Sleep(time.Minute)
			os.Exit(0)
		}
		dir := os.Getenv("APPRISE_TEST_DIR")
		storeDir, runDir = filepath.Join(dir, "store"), filepath.Join(dir, "run")
		log.Fatal(serve())
	}
	os.Exit(m.Run())
}

func asService(env ...string) func(string) *exec.Cmd {
	return func(self string) *exec.Cmd {
		c := exec.Command(self, "serve")
		c.Args[0] = "mos-apprise"
		c.Env = append(os.Environ(), env...)
		return c
	}
}

func freePort(t *testing.T) (net.Listener, int) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	return l, l.Addr().(*net.TCPAddr).Port
}

// Something else answering on the port does not make our service ready.
func TestAnotherProgramOnThePortIsNotReady(t *testing.T) {
	dir := sandbox(t)
	l, port := freePort(t)
	defer l.Close()
	self, err := os.Executable()
	must(t, err)
	idle := asService("APPRISE_TEST_IDLE=1")(self)
	must(t, idle.Start())
	defer func() { idle.Process.Kill(); idle.Wait() }()
	write(t, filepath.Join(dir, "run", "pid"), strconv.Itoa(idle.Process.Pid), 0o600)
	wait(t, "the stand-in", func() bool { n, _ := pid(); return n == idle.Process.Pid })
	if running(port) {
		t.Fatal("taken for ready although it does not listen")
	}
}

// launched lists the services of the test that owns dir, never those of another run.
func launched(t *testing.T, dir string) []int {
	var out []int
	all, err := filepath.Glob("/proc/[0-9]*/cmdline")
	must(t, err)
	for _, p := range all {
		env, err := os.ReadFile(filepath.Join(filepath.Dir(p), "environ"))
		if err != nil || !strings.Contains("\x00"+string(env), "\x00APPRISE_TEST_DIR="+dir+"\x00") {
			continue
		}
		if b, err := os.ReadFile(p); err == nil && string(b) == "mos-apprise\x00serve\x00" {
			n, err := strconv.Atoi(filepath.Base(filepath.Dir(p)))
			must(t, err)
			out = append(out, n)
		}
	}
	return out
}

// Starts that come at the same time launch one service between them.
func TestStartsAtOnceLaunchOneService(t *testing.T) {
	dir := sandbox(t)
	l, port := freePort(t)
	must(t, l.Close())
	_, err := update(func(s *Store) error { s.Port = port; return nil })
	must(t, err)
	logFile, daemonCommand = filepath.Join(dir, "log"), asService("APPRISE_TEST_DIR="+dir)
	t.Cleanup(func() {
		for _, n := range launched(t, dir) {
			syscall.Kill(n, syscall.SIGKILL)
		}
	})
	errs := make(chan error, 6)
	for range cap(errs) {
		go func() { errs <- start() }()
	}
	for range cap(errs) {
		select {
		case err := <-errs:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("a start never returned")
		}
	}
	if n := launched(t, dir); len(n) != 1 {
		t.Errorf("%d services run", len(n))
	}
	if !running(port) {
		t.Error("the service is not ready")
	}
	must(t, stop())
}

// A login in an address and a short secret are removed like any other.
func TestShortAndDottedSecretsAreRemoved(t *testing.T) {
	for name, c := range map[string]struct {
		d      Destination
		secret string
	}{
		"password with a period": {Destination{Service: "url", Values: map[string]string{"url": "json://bob:pa.ss12@example.org/hook"}}, "pa.ss12"},
		"short password":         {Destination{Service: "url", Values: map[string]string{"url": "json://bob:q7@example.org/hook"}}, "q7"},
		"short secret field": {Destination{Service: "email", Values: map[string]string{"host": "smtp.example.com", "from": "a@example.com",
			"to": "b@example.com", "user": "a@example.com", "password": "z9!"}}, "z9!"},
	} {
		a, err := address(c.d)
		must(t, err)
		got := redactor(secretsOf(c.d, a)).Replace("the server said " + c.secret + " is wrong at example.org")
		if strings.Contains(got, c.secret) || !strings.Contains(got, "example.org") {
			t.Errorf("%s: %s", name, got)
		}
	}
}

// A destination that is switched off needs no level, one that is on does.
func TestSwitchedOffNeedsNoLevel(t *testing.T) {
	sandbox(t)
	d := ntfy()
	if err := save(d); err == nil {
		t.Fatal("on without a level was saved")
	}
	d.Enabled = false
	must(t, save(d))
	if l := first(t).Levels; l == nil || len(l) != 0 {
		t.Fatalf("levels %#v, an empty list expected", l)
	}
}
