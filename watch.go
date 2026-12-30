package main

// Where the messages come from. mos-notify appends every notification to a file of its own,
// which MOS's API watches for its browser notifications; we read the same file. No port is
// opened, so there is none that could collide with a container.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

var (
	messageLog = "/var/mos/notify/notifications.json"
	pollEvery  = time.Second
	// an older entry is never sent: a log that comes back from disk or was away for a
	// while must not turn into a flood
	maxAge = 10 * time.Minute
)

type entry struct {
	ID        json.RawMessage `json:"id"`
	Title     string          `json:"title"`
	Message   string          `json:"message"`
	Priority  string          `json:"priority"`
	Timestamp string          `json:"timestamp"`
}

// key tells entries apart. Whether it was read on MOS's page is left out.
func (e entry) key() string {
	b, _ := json.Marshal(e)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:12])
}

type watcher struct {
	seen  map[string]int // entries of the last read, counted; nil until the first one
	mod   time.Time
	size  int64
	dirty bool
	since time.Time // set when the first look failed: what is newer than this is not old
	bad   error     // the newest entry is not in the form this version knows
}

func seenPath() string { return filepath.Join(runDir, "seen.json") }

// newWatcher takes up where the service stopped, if it ran since the server started.
func newWatcher() *watcher {
	w := &watcher{}
	if b, err := readFile(seenPath(), 1<<20); err == nil {
		if err := json.Unmarshal(b, &w.seen); err != nil {
			w.seen = nil
		}
	}
	return w
}

// poll returns the messages that are new in the log. What is there at the first look is old.
// An error means that the log cannot be followed; messages may come with it.
func (w *watcher) poll() (out []Message, err error) {
	defer func() {
		if err != nil && w.seen == nil && w.since.IsZero() {
			// mos-notify stamps a message a moment before it is written
			w.since = time.Now().Add(-5 * time.Second)
		}
	}()
	fi, err := os.Stat(messageLog)
	if errors.Is(err, fs.ErrNotExist) {
		w.bad = nil
		if w.seen == nil {
			w.seen, w.dirty = map[string]int{}, true
		}
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if fi.ModTime().Equal(w.mod) && fi.Size() == w.size {
		return nil, w.bad
	}
	b, err := readFile(messageLog, 16<<20)
	if err != nil {
		return nil, err
	}
	var all []entry
	// mos-notify rewrites the file in place: half of it does not parse, the next look does
	if err := json.Unmarshal(b, &all); err != nil {
		return nil, fmt.Errorf("%s is not the list of notifications this version knows: %w", messageLog, err)
	}
	now := map[string]int{}
	for _, e := range all {
		k := e.key()
		now[k]++
		t, terr := time.Parse(time.RFC3339Nano, e.Timestamp)
		if w.seen == nil {
			if w.since.IsZero() || terr != nil || t.Before(w.since) {
				continue
			}
		} else if now[k] <= w.seen[k] {
			continue
		}
		if e.Message == "" || terr == nil && time.Since(t) > maxAge {
			continue
		}
		level := e.Priority
		if level == "" {
			level = "normal"
		}
		out = append(out, Message{Title: e.Title, Body: e.Message, Level: level})
	}
	w.seen, w.mod, w.size, w.dirty = now, fi.ModTime(), fi.Size(), true
	// mos-notify gives every entry a message and a priority
	w.bad = nil
	if n := len(all); n > 0 && (all[n-1].Message == "" || all[n-1].Priority == "") {
		w.bad = fmt.Errorf("the newest entry of %s has no message or no priority: the form of the log is not the one this version knows", messageLog)
	}
	return out, w.bad
}

// keep notes what was seen, for a restart of the service.
func (w *watcher) keep() error {
	if !w.dirty {
		return nil
	}
	if err := writeFile(seenPath(), w.seen); err != nil {
		return err
	}
	w.dirty = false
	return nil
}
