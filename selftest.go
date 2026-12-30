// What proves that notifications really arrive: the test of a destination goes through MOS's
// notifier and its log like any message, and a log that cannot be followed is said out loud.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var (
	testWait   = 10 * time.Second // for a message given to MOS to show in its log
	faultAfter = 30 * time.Second // a half written log is over long before this, and MOS has started
)

const testMark = noticeMark + "test "

var nonceForm = regexp.MustCompile(`^[0-9a-f]{16}$`)

func testRequest(nonce string) string { return filepath.Join(runDir, "test-"+nonce+".json") }
func testResult(nonce string) string  { return filepath.Join(runDir, "result-"+nonce+".json") }

// testNonce finds a test message among what the log holds.
func testNonce(title string) (at int, nonce string, ok bool) {
	at = strings.Index(title, testMark)
	if at < 0 {
		return 0, "", false
	}
	nonce = title[at+len(testMark):]
	return at, nonce, nonceForm.MatchString(nonce)
}

// test asks the service to send to one destination, and reaches it through MOS.
func test(id string) (Result, error) {
	d, ok, err := find(id)
	if err != nil {
		return Result{}, err
	}
	if !ok {
		return Result{}, errors.New("this destination no longer exists")
	}
	if !running() {
		return Result{}, errors.New("the service of the plugin is not running: press Start first")
	}
	nonce := randomHex(8)
	if err := writeFile(testRequest(nonce), id); err != nil {
		return Result{}, err
	}
	defer func() {
		for _, p := range []string{testRequest(nonce), testResult(nonce)} {
			if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
				log.Print(err)
			}
		}
	}()
	failed := func(format string, a ...any) (Result, error) {
		return Result{Messages: []string{fmt.Sprintf(format, a...)}}, nil
	}
	if err := tell("test "+nonce, "A test message from the Apprise plugin, sent to "+cut(d.Name, 60)+" through MOS's notifications.", "info"); err != nil {
		return failed("MOS's notification service cannot be reached, so no notification gets here: %v", err)
	}
	// the service takes the request away when the message reaches it
	for end := time.Now().Add(testWait); ; time.Sleep(50 * time.Millisecond) {
		if _, err := os.Stat(testRequest(nonce)); errors.Is(err, fs.ErrNotExist) {
			break
		} else if err != nil {
			return Result{}, err
		}
		if time.Now().After(end) {
			why, err := readFile(faultPath(), 4<<10)
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				log.Print(err)
			}
			if len(why) > 0 {
				why = []byte(" The service says: " + string(why) + ".")
			}
			return failed("The test was given to MOS and did not arrive through its notification log %s within %s, so MOS's notifications do not reach this destination.%s", messageLog, testWait, why)
		}
	}
	for end := time.Now().Add(sendTimeout + 5*time.Second); ; time.Sleep(50 * time.Millisecond) {
		b, err := readFile(testResult(nonce), 1<<20)
		if err == nil {
			var r Result
			if err := json.Unmarshal(b, &r); err != nil {
				return Result{}, err
			}
			return r, nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return Result{}, err
		}
		if time.Now().After(end) {
			return failed("The test arrived through MOS, but sending it gave no answer.")
		}
	}
}

// testRun is the service's part of a test. A test message nobody waits for is ignored.
func (d *daemon) testRun(nonce, title, body string) {
	var id string
	b, err := readFile(testRequest(nonce), 256)
	if err != nil || json.Unmarshal(b, &id) != nil {
		return
	}
	if err := os.Remove(testRequest(nonce)); err != nil {
		return // the page gave up
	}
	d.slots <- struct{}{}
	defer func() { <-d.slots }()
	x, ok, err := find(id)
	var r Result
	switch {
	case err != nil:
		r = Result{Messages: []string{err.Error()}}
	case !ok:
		r = Result{Messages: []string{"This destination no longer exists."}}
	default:
		r = deliver(x, title, body, "info", false)
		if r.OK && len(r.Messages) == 0 {
			r.Messages = []string{r.Text()}
		}
	}
	if err := writeFile(testResult(nonce), r); err != nil {
		log.Print("the result of a test was not written: ", err)
	}
}

// faultPath holds why MOS's notifications cannot be followed, for the page; toldPath that MOS
// was told, so that one fault gives one notification.
func faultPath() string { return filepath.Join(runDir, "fault") }
func toldPath() string  { return filepath.Join(runDir, "fault-told") }

type fault struct {
	since time.Time // when the present trouble began
	set   bool
	noted string // the last error put in the log, so that it is not written every second
	quiet bool   // that MOS could not be told is in the log once
}

func (f *fault) note(err error) {
	if err == nil {
		if f.set {
			for _, p := range []string{faultPath(), toldPath()} {
				if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
					log.Print(err)
				}
			}
			log.Print("the notification log can be followed again")
		}
		*f = fault{}
		return
	}
	if f.since.IsZero() {
		f.since = time.Now()
	}
	if time.Since(f.since) < faultAfter {
		return
	}
	f.set = true
	if err.Error() != f.noted {
		f.noted = err.Error()
		log.Print(err)
		if werr := os.WriteFile(faultPath(), []byte(cut(err.Error(), 500)), 0o600); werr != nil {
			log.Print(werr)
		}
	}
	if _, serr := os.Stat(toldPath()); serr == nil {
		return
	}
	text := "The Apprise plugin cannot follow MOS's notifications, so it sends none on: " + cut(err.Error(), 300) + ". A MOS update can cause this: look for a new version of the plugin."
	if terr := tell("not arriving", text, "alert"); terr != nil {
		if !f.quiet {
			log.Print("MOS was not told: ", terr)
			f.quiet = true
		}
		return // tried again at the next look
	}
	if werr := os.WriteFile(toldPath(), nil, 0o600); werr != nil {
		log.Print(werr)
	}
}
