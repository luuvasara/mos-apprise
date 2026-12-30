package main

import (
	"os"
	"strings"
	"testing"
	"time"
)

// faults collects the notifications that say the log cannot be followed.
func faults(got <-chan map[string]string, during time.Duration) (out []map[string]string) {
	for end := time.After(during); ; {
		select {
		case m := <-got:
			if strings.Contains(m["title"], "not arriving") {
				out = append(out, m)
			}
		case <-end:
			return out
		}
	}
}

func fault_(t *testing.T) string {
	st, err := state()
	must(t, err)
	return st.Fault
}

func TestALogInAnotherFormIsSaidOnce(t *testing.T) {
	for name, content := range map[string]string{
		"not a list":        `{"notifications":[{"message":"x","priority":"alert"}]}`,
		"other field names": `[{"text":"x","level":"alert","time":"now"}]`,
		"never readable":    `garbage`,
	} {
		dir := sandbox(t)
		must(t, save(ntfy("alert")))
		got := notifier(t, false)
		write(t, messageLog, content, 0o644)
		service(t, dir, "APPRISE_TEST_FAULT=300ms")
		told := faults(got, 1500*time.Millisecond)
		if len(told) != 1 || told[0]["priority"] != "alert" || !strings.Contains(told[0]["message"], "notifications.json") {
			t.Errorf("%s: MOS was told %v", name, told)
		}
		if f := fault_(t); !strings.Contains(f, "notifications.json") {
			t.Errorf("%s: the page gets %q", name, f)
		}
		// a restart of the service does not tell again
		must(t, stop())
		service(t, dir, "APPRISE_TEST_FAULT=300ms")
		if again := faults(got, time.Second); len(again) != 0 {
			t.Errorf("%s: told again: %v", name, again)
		}
		// and a log that is right again ends it
		logged(t, map[string]any{"message": "back"})
		wait(t, "the fault to end", func() bool { return fault_(t) == "" })
		must(t, stop())
	}
}

func TestAHalfWrittenLogIsNoFault(t *testing.T) {
	dir := sandbox(t)
	got := notifier(t, false)
	write(t, messageLog, "[]", 0o644)
	service(t, dir, "APPRISE_TEST_FAULT=1s")
	write(t, messageLog, `[{"id":1,"mess`, 0o644)
	time.Sleep(200 * time.Millisecond)
	logged(t, map[string]any{"message": "x"})
	if told := faults(got, 1500*time.Millisecond); len(told) != 0 || fault_(t) != "" {
		t.Errorf("%v %q", told, fault_(t))
	}
}

// No log after a start is usual: the service gives MOS a message and looks whether it appears.
func TestALogThatNeverAppears(t *testing.T) {
	for _, writes := range []bool{false, true} {
		dir := sandbox(t)
		got := notifier(t, writes)
		service(t, dir, "APPRISE_TEST_FAULT=500ms")
		select {
		case m := <-got:
			if !strings.Contains(m["title"], noticeMark+"check") || m["priority"] != "info" {
				t.Fatalf("writes=%v: %v", writes, m)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("writes=%v: no check was given to MOS", writes)
		}
		told := faults(got, 1500*time.Millisecond)
		if writes && (len(told) != 0 || fault_(t) != "") {
			t.Errorf("control, the log appears: %v %q", told, fault_(t))
		}
		if !writes && (len(told) != 1 || !strings.Contains(fault_(t), "does not write")) {
			t.Errorf("no log: %v %q", told, fault_(t))
		}
		if _, err := os.Stat(messageLog); (err == nil) != writes {
			t.Fatal("control: the stand-in")
		}
		must(t, stop())
	}
}

// A log that was there and is gone for good, with a notifier that no longer writes it.
func TestALogThatDisappears(t *testing.T) {
	dir := sandbox(t)
	got := notifier(t, false)
	write(t, messageLog, "[]", 0o644)
	service(t, dir, "APPRISE_TEST_FAULT=300ms")
	must(t, os.Remove(messageLog))
	if told := faults(got, 1500*time.Millisecond); len(told) != 1 || !strings.Contains(fault_(t), "does not write") {
		t.Errorf("%v %q", told, fault_(t))
	}
}

func TestANotifierThatCannotBeReached(t *testing.T) {
	dir := sandbox(t)
	service(t, dir, "APPRISE_TEST_FAULT=300ms")
	wait(t, "the fault", func() bool { return strings.Contains(fault_(t), "cannot be reached") })
}
