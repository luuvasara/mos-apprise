package main

import (
	"encoding/json"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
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
	messageLog = filepath.Join(dir, "notifications.json")
	logFile = filepath.Join(dir, "log")
	pollEvery, maxAge = 10*time.Millisecond, 10*time.Minute
	retryAfter = []time.Duration{time.Millisecond, time.Millisecond}
	noticeEvery = time.Hour
	testWait, faultAfter = time.Second, 10*time.Second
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

// logged writes the message log as mos-notify does; an age is how old the entry says it is.
func logged(t *testing.T, entries ...map[string]any) {
	all := []map[string]any{}
	for i, e := range entries {
		full := map[string]any{"id": i + 1, "title": "host - Disk", "priority": "alert", "read": false,
			"timestamp": time.Now().Format(time.RFC3339Nano)}
		for k, v := range e {
			full[k] = v
		}
		all = append(all, full)
	}
	b, err := json.Marshal(all)
	must(t, err)
	write(t, messageLog, string(b), 0o644)
}

func bodies(t *testing.T, w *watcher) string {
	msgs, err := w.poll()
	must(t, err)
	var out []string
	for _, m := range msgs {
		out = append(out, m.Body+"/"+m.Level)
	}
	return strings.Join(out, " ")
}

func TestOnlyNewEntriesOfTheLogAreSent(t *testing.T) {
	sandbox(t)
	stamp := time.Now().Format(time.RFC3339Nano)
	old := map[string]any{"message": "old", "timestamp": stamp}
	one := map[string]any{"message": "one", "priority": "warning", "timestamp": stamp}
	w := newWatcher()
	logged(t, old)
	if got := bodies(t, w); got != "" {
		t.Fatalf("what was there at the start was sent: %s", got)
	}
	logged(t, old, one)
	if got := bodies(t, w); got != "one/warning" {
		t.Fatalf("new entry: %q", got)
	}
	// marked as read on MOS's page: the same entry
	read := map[string]any{"message": "old", "timestamp": stamp, "read": true}
	logged(t, read, one, map[string]any{"message": "stale", "timestamp": time.Now().Add(-time.Hour).Format(time.RFC3339Nano)})
	if got := bodies(t, w); got != "" {
		t.Fatalf("sent again, or an entry of an hour ago: %s", got)
	}
	// half written, as while mos-notify rewrites it
	write(t, messageLog, `[{"id":1,"mess`, 0o644)
	if _, err := w.poll(); err == nil {
		t.Fatal("half a file was taken")
	}
	logged(t, read, one, map[string]any{"message": "two"})
	if got := bodies(t, w); got != "two/alert" {
		t.Fatalf("after half a file: %q", got)
	}
	// what came while the service was down is sent when it is back, once
	must(t, w.keep())
	logged(t, read, one, map[string]any{"message": "two"}, map[string]any{"message": "while down"})
	again := newWatcher()
	if got := bodies(t, again); !strings.Contains(got, "while down/alert") || strings.Contains(got, "one/") {
		t.Fatalf("after a restart of the service: %q", got)
	}
}

// A server that has no log yet: the first message ever is sent.
func TestFirstMessageOfANewLog(t *testing.T) {
	sandbox(t)
	w := newWatcher()
	if got := bodies(t, w); got != "" {
		t.Fatal(got)
	}
	logged(t, map[string]any{"message": "first"})
	if got := bodies(t, w); got != "first/alert" {
		t.Fatalf("%q", got)
	}
}

func TestLevelsAndOwnNotices(t *testing.T) {
	dir := sandbox(t)
	must(t, save(ntfy("alert")))
	s, err := loadStore()
	must(t, err)
	d := newDaemon()
	d.accept(s, Message{Title: "x", Body: "b", Level: "normal"})
	d.accept(s, Message{Title: "host - " + noticeMark + "delivery failed", Body: "b", Level: "alert"})
	d.accept(s, Message{Title: "x", Body: "b", Level: "alert"})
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
	d.accept(s, Message{Title: "one", Body: "disk 3", Level: "alert"})
	d.accept(s, Message{Title: "two", Body: "disk 3", Level: "alert"})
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

// The provider of an earlier version, on whatever port it had, is taken away; what was
// switched off or filtered on MOS's page stays so.
func TestOldProviderIsRetired(t *testing.T) {
	for name, c := range map[string]struct {
		provider        string
		levels          string
		enabled, remove bool
	}{
		"on port 8971":  {`{"enabled":true,"url":"http://127.0.0.1:8971/mos-apprise/notify","levels":["info","normal","warning","alert"]}`, "warning alert", true, true},
		"moved by hand": {`{"enabled":true,"url":"http://127.0.0.1:8979/mos-apprise/notify","levels":["alert"]}`, "alert", true, true},
		"switched off":  {`{"enabled":false,"url":"http://127.0.0.1:8971/mos-apprise/notify","levels":["alert"]}`, "alert", false, true},
		"nothing left":  {`{"enabled":true,"url":"http://127.0.0.1:8971/mos-apprise/notify","levels":["info"]}`, "", false, true},
		"someone's own": {`{"enabled":false,"url":"http://apprise.lan:8000/notify/x","levels":["info"]}`, "warning alert", true, false},
	} {
		sandbox(t)
		restarts := 0
		restartNotify = func() error { restarts++; return nil }
		must(t, save(ntfy("warning", "alert")))
		must(t, os.MkdirAll(providerDir, 0o755))
		write(t, providerFile(), c.provider, 0o644)
		must(t, retire())
		must(t, retire())
		d := first(t)
		if got := strings.Join(d.Levels, " "); got != c.levels || d.Enabled != c.enabled {
			t.Errorf("%s: levels %q, on %v", name, got, d.Enabled)
		}
		_, err := os.Stat(providerFile())
		if removed := err != nil; removed != c.remove || (restarts == 1) != c.remove {
			t.Errorf("%s: removed %v, restarts %d", name, removed, restarts)
		}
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
// mos-apprise it serves, or with APPRISE_TEST_IDLE only waits without reading anything.
func TestMain(m *testing.M) {
	if filepath.Base(os.Args[0]) == "mos-apprise" && len(os.Args) > 1 && os.Args[1] == "serve" {
		if os.Getenv("APPRISE_TEST_IDLE") != "" {
			time.Sleep(time.Minute)
			os.Exit(0)
		}
		dir := os.Getenv("APPRISE_TEST_DIR")
		storeDir, runDir = filepath.Join(dir, "store"), filepath.Join(dir, "run")
		messageLog, pollEvery = filepath.Join(dir, "notifications.json"), 10*time.Millisecond
		python, sender = filepath.Join(dir, "python"), filepath.Join(dir, "send.sh")
		notifySocket = filepath.Join(dir, "notify.sock")
		retryAfter = []time.Duration{time.Millisecond, time.Millisecond}
		if v := os.Getenv("APPRISE_TEST_FAULT"); v != "" {
			faultAfter, _ = time.ParseDuration(v)
		}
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

// A process of ours that does not read the log yet is not ready.
func TestNotReadyUntilTheServiceSaysSo(t *testing.T) {
	dir := sandbox(t)
	self, err := os.Executable()
	must(t, err)
	idle := asService("APPRISE_TEST_IDLE=1")(self)
	must(t, idle.Start())
	defer func() { idle.Process.Kill(); idle.Wait() }()
	write(t, filepath.Join(dir, "run", "pid"), strconv.Itoa(idle.Process.Pid), 0o600)
	wait(t, "the stand-in", func() bool { n, _ := pid(); return n == idle.Process.Pid })
	if running() {
		t.Fatal("taken for ready")
	}
}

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
	daemonCommand = asService("APPRISE_TEST_DIR=" + dir)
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
	if !running() {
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

// What went wrong at a start reaches the user: a notification, and the page.
func TestAFailedStartIsTold(t *testing.T) {
	sandbox(t)
	l, err := net.Listen("unix", notifySocket)
	must(t, err)
	defer l.Close()
	got := make(chan string, 1)
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		b := make([]byte, 4096)
		n, _ := c.Read(b)
		got <- string(b[:n])
		c.Close()
	}()
	daemonCommand = func(string) *exec.Cmd { return exec.Command("false") }
	err = start()
	if err == nil {
		t.Fatal("a service that ends at once was taken for started")
	}
	select {
	case n := <-got:
		if !strings.Contains(n, noticeMark+"not started") || !strings.Contains(n, "stopped at once") || !strings.Contains(n, `"alert"`) {
			t.Errorf("notification: %s", n)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("MOS was not told")
	}
	b, err := os.ReadFile(problemPath())
	must(t, err)
	if !strings.Contains(string(b), "stopped at once") {
		t.Errorf("the page gets %s", b)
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
