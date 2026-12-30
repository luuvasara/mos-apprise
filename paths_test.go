package main

import (
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// notifier stands in for mos-notify on its socket. With write it appends what it gets to
// the message log, as mos-notify does; without, the messages are only reported.
func notifier(t *testing.T, write bool) <-chan map[string]string {
	l, err := net.Listen("unix", notifySocket)
	must(t, err)
	t.Cleanup(func() { l.Close() })
	got := make(chan map[string]string, 100)
	logAt := messageLog
	go func() {
		var all []map[string]any
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			b := make([]byte, 4096)
			n, _ := c.Read(b)
			c.Close()
			var m map[string]string
			if json.Unmarshal(b[:n], &m) != nil {
				continue
			}
			if write {
				all = append(all, map[string]any{"id": time.Now().UnixNano(), "title": "host - " + m["title"], "message": m["message"],
					"priority": m["priority"], "timestamp": time.Now().Format(time.RFC3339Nano), "read": false})
				out, _ := json.Marshal(all)
				os.WriteFile(logAt, out, 0o644)
			}
			got <- m
		}
	}()
	return got
}

// service starts the test program as the service and ends it with the test.
func service(t *testing.T, dir string, env ...string) {
	daemonCommand = asService(append(env, "APPRISE_TEST_DIR="+dir)...)
	t.Cleanup(func() {
		for _, n := range launched(t, dir) {
			syscall.Kill(n, syscall.SIGKILL)
		}
	})
	must(t, start())
}

func TestShortSecretsAreRemovedAsWholeWords(t *testing.T) {
	for name, c := range map[string]struct {
		url, secret, keeps string
	}{
		"short part of a path":     {"json://example.org/hook/k9x", "k9x", "mk9xy"},
		"short value of a query":   {"json://example.org/?key=z7q", "z7q", "az7qb"},
		"short password":           {"json://bob:q7@example.org/x", "q7", "aq7b"},
		"short host that is token": {"name://ab3x/room", "ab3x", "cab3xd"},
	} {
		d := Destination{Service: "url", Values: map[string]string{"url": c.url}}
		got := redactor(secretsOf(d, c.url)).Replace("bad " + c.secret + ", not " + c.keeps + " at example.org (" + c.secret + ")")
		if want := "bad ***, not " + c.keeps + " at example.org (***)"; got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
	// the names of options and words of one or two letters stay
	u := "json://example.org/a?to=b"
	if got := redactor(secretsOf(Destination{Service: "url", Values: map[string]string{"url": u}}, u)).Replace("a way to do it"); got != "a way to do it" {
		t.Errorf("shredded: %q", got)
	}
}

func TestAFailedMigrationIsNotAFailedStart(t *testing.T) {
	dir := sandbox(t)
	got := notifier(t, false)
	restartNotify = func() error { return errors.New("notify did not restart") }
	must(t, os.MkdirAll(providerDir, 0o755))
	write(t, providerFile(), `{"enabled":true,"url":"http://127.0.0.1:8971/mos-apprise/notify"}`, 0o644)
	daemonCommand = asService("APPRISE_TEST_DIR=" + dir)
	t.Cleanup(func() {
		for _, n := range launched(t, dir) {
			syscall.Kill(n, syscall.SIGKILL)
		}
	})
	write(t, messageLog, "[]", 0o644)
	if err := start(); err == nil {
		t.Fatal("the failed restart is not reported")
	}
	if !running() {
		t.Fatal("control: the service should run")
	}
	for {
		select {
		case m := <-got:
			if strings.Contains(m["message"], "did not restart") {
				if strings.Contains(m["message"], "sends nothing") || strings.Contains(m["title"], "not started") {
					t.Errorf("told as a failed start: %v", m)
				}
				return
			}
		case <-time.After(3 * time.Second):
			t.Fatal("MOS was not told")
		}
	}
}

func TestAFailedRestartOfTheNotifierIsTriedAgain(t *testing.T) {
	sandbox(t)
	restarts := 0
	restartNotify = func() error {
		restarts++
		if restarts == 1 {
			return errors.New("busy")
		}
		return nil
	}
	must(t, os.MkdirAll(providerDir, 0o755))
	write(t, providerFile(), `{"enabled":true,"url":"http://127.0.0.1:8971/mos-apprise/notify"}`, 0o644)
	if err := retire(); err == nil {
		t.Fatal("control: the first restart fails")
	}
	must(t, retire())
	must(t, retire())
	if restarts != 2 {
		t.Errorf("%d restarts, the failed one and one more expected", restarts)
	}
}

func TestAFailedFirstReadSwallowsNothing(t *testing.T) {
	sandbox(t)
	w := newWatcher()
	write(t, messageLog, `[{"id":1,"mess`, 0o644)
	if _, err := w.poll(); err == nil {
		t.Fatal("control: half a file")
	}
	logged(t, map[string]any{"message": "old", "timestamp": time.Now().Add(-time.Minute).Format(time.RFC3339Nano)},
		map[string]any{"message": "since"})
	if got := bodies(t, w); got != "since/alert" {
		t.Fatalf("%q", got)
	}
}

func TestADestinationSwitchedOffWhileWaitingGetsNothing(t *testing.T) {
	dir := sandbox(t)
	must(t, save(ntfy("alert")))
	s, err := loadStore()
	must(t, err)
	d := newDaemon()
	d.slots <- struct{}{}
	d.slots <- struct{}{}
	d.accept(s, Message{Title: "x", Body: "b", Level: "alert"})
	time.Sleep(100 * time.Millisecond) // the worker now waits for a slot
	off := first(t)
	off.Enabled = false
	must(t, save(off))
	<-d.slots
	<-d.slots
	time.Sleep(300 * time.Millisecond)
	if n := jobs(dir); n != 0 {
		t.Fatalf("%d sends to a destination that is off", n)
	}
}

func TestAStoreThatCannotBeReadLosesNoMessage(t *testing.T) {
	dir := sandbox(t)
	must(t, save(ntfy("alert")))
	good, err := os.ReadFile(storePath())
	must(t, err)
	id := first(t).ID
	d := newDaemon()
	write(t, storePath(), "{broken", 0o600)
	q := make(chan Message, 1)
	done := make(chan struct{})
	go func() { d.one(id, q, Message{Title: "x", Body: "b", Level: "alert"}); close(done) }()
	time.Sleep(100 * time.Millisecond)
	write(t, storePath(), string(good), 0o600)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("never sent")
	}
	if n := jobs(dir); n != 1 {
		t.Fatalf("%d sends, the waiting message expected", n)
	}
}

func TestTheServiceKeepsMessagesWhileTheStoreCannotBeRead(t *testing.T) {
	dir := sandbox(t)
	must(t, save(ntfy("alert")))
	good, err := os.ReadFile(storePath())
	must(t, err)
	write(t, messageLog, "[]", 0o644)
	service(t, dir)
	write(t, storePath(), "{broken", 0o600)
	logged(t, map[string]any{"message": "kept"})
	time.Sleep(200 * time.Millisecond)
	write(t, storePath(), string(good), 0o600)
	wait(t, "the send", func() bool { return jobs(dir) == 1 })
}

func TestANameIsCountedInCharacters(t *testing.T) {
	sandbox(t)
	d := ntfy("alert")
	d.Name = strings.Repeat("é", 60)
	must(t, save(d))
	d.Name += "é"
	if err := save(d); err == nil {
		t.Fatal("61 characters were taken")
	}
}

func TestNoServiceWithoutItsNumber(t *testing.T) {
	dir := sandbox(t)
	must(t, os.Mkdir(filepath.Join(runDir, "pid"), 0o700)) // the number cannot be written
	daemonCommand = asService("APPRISE_TEST_DIR=" + dir)
	t.Cleanup(func() {
		for _, n := range launched(t, dir) {
			syscall.Kill(n, syscall.SIGKILL)
		}
	})
	if err := launch(); err == nil {
		t.Fatal("control: the start should fail")
	}
	time.Sleep(200 * time.Millisecond)
	if n := launched(t, dir); len(n) != 0 {
		t.Fatalf("a service nobody can stop: %v", n)
	}
}

func TestTwoPagesSavingAtOnce(t *testing.T) {
	sandbox(t)
	prepared := func() string {
		out, err := run([]string{"prepare"})
		must(t, err)
		return out.(map[string]string)["file"]
	}
	a, b := prepared(), prepared()
	for file, name := range map[string]string{a: "one", b: "two"} {
		d := ntfy("alert")
		d.Name = name
		j, err := json.Marshal(d)
		must(t, err)
		write(t, file, string(j), 0o600)
	}
	for _, file := range []string{a, b} {
		if _, err := run([]string{"apply", file}); err != nil {
			t.Fatal(err)
		}
	}
	s, err := loadStore()
	must(t, err)
	if len(s.Destinations) != 2 || s.Destinations[0].Name == s.Destinations[1].Name {
		t.Fatalf("%+v", s.Destinations)
	}
	// nothing outside the upload folder is read
	if _, err := run([]string{"apply", storePath()}); err == nil {
		t.Fatal("another file was taken as an upload")
	}
}

func TestAServerPathThatWouldBeLostIsRefused(t *testing.T) {
	for key, values := range map[string]map[string]string{
		"ntfy":   {"topic": "abc"},
		"signal": {"from": "+358401234567", "to": "+358407654321"},
		"matrix": {"user": "u", "password": "p", "room": "#a:b"},
	} {
		values["server"] = "https://example.org/sub"
		if _, err := address(Destination{Service: key, Values: values}); err == nil {
			t.Errorf("%s: a path was taken", key)
		}
		values["server"] = "https://example.org/"
		if _, err := address(Destination{Service: key, Values: values}); err != nil {
			t.Errorf("%s: control: %v", key, err)
		}
	}
	for _, key := range []string{"gotify", "homeassistant"} {
		if a, err := address(Destination{Service: key, Values: map[string]string{"server": "https://example.org/sub", "token": "t"}}); err != nil || !strings.Contains(a, "/sub/") {
			t.Errorf("%s keeps a path: %q %v", key, a, err)
		}
	}
}

// "Test" goes the way every message goes: MOS's notifier, its log, the service.
func TestTheTestGoesThroughTheLog(t *testing.T) {
	for _, writes := range []bool{true, false} {
		dir := sandbox(t)
		must(t, save(ntfy("alert")))
		write(t, messageLog, "[]", 0o644)
		got := notifier(t, writes)
		service(t, dir)
		out, err := run([]string{"test", first(t).ID})
		must(t, err)
		r := out.(Result)
		select {
		case <-got:
		default:
			t.Errorf("writes=%v: nothing was given to MOS's notifier", writes)
		}
		if writes && (!r.OK || jobs(dir) != 1) {
			t.Errorf("through the log: %+v, %d sends", r, jobs(dir))
		}
		if !writes && (r.OK || jobs(dir) != 0 || !strings.Contains(r.Text(), "notifications.json")) {
			t.Errorf("a log that stays empty: %+v, %d sends", r, jobs(dir))
		}
		must(t, stop())
	}
}
