// mos-apprise forwards MOS notifications to the services Apprise knows. It adds to
// MOS's own providers and changes none of them. It reads the notification log MOS keeps and
// opens no port.
//
// MOS runs it from the plugin page (query) and from the plugin's functions file.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

var levels = []string{"info", "normal", "warning", "alert"}

var (
	logFile = "/var/log/mos-apprise.log"
	// daemonCommand starts the service; a variable so that the tests can start their own.
	daemonCommand = func(self string) *exec.Cmd { return exec.Command(self, "serve") }
)

// View is a destination as the page may see it: secrets are only marked as set.
type View struct {
	Destination
	Set     []string `json:"set"` // secret fields that have a value
	Summary string   `json:"summary"`
	Status  Status   `json:"status"`
}

func view(d Destination, st map[string]*Status) View {
	v := View{Destination: d, Set: []string{}}
	v.Values = map[string]string{}
	s := serviceByKey(d.Service)
	var shown []string
	if s != nil {
		for _, f := range s.Fields {
			switch val := d.Values[f.Key]; {
			case val == "":
			case f.Secret:
				v.Set = append(v.Set, f.Key)
				shown = append(shown, f.Label+" ••••")
			default:
				v.Values[f.Key] = val
				shown = append(shown, f.Label+" "+val)
			}
		}
	}
	v.Summary = strings.Join(shown, ", ")
	if x := st[d.ID]; x != nil {
		v.Status = *x
	}
	return v
}

// readyPath is where the service notes its number once it has read the message log.
func readyPath() string { return filepath.Join(runDir, "ready") }

// problemPath holds why the service did not come up, for the page.
func problemPath() string { return filepath.Join(runDir, "problem") }

// running is true when our service says it is reading the message log.
func running() bool {
	n, err := pid()
	if err != nil {
		return false
	}
	b, err := readFile(readyPath(), 64)
	return err == nil && string(b) == strconv.Itoa(n)
}

// pid is the running service of this program, checked so that a reused number is never hit.
func pid() (int, error) {
	b, err := readFile(filepath.Join(runDir, "pid"), 32)
	if err != nil {
		return 0, err
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || n < 2 {
		return 0, errors.New("no process number")
	}
	cmd, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", n))
	if err != nil {
		return 0, err
	}
	a := strings.Split(string(cmd), "\x00")
	if len(a) < 2 || filepath.Base(a[0]) != "mos-apprise" || a[1] != "serve" {
		return 0, errors.New("not running")
	}
	return n, nil
}

// start brings the service up. A failure is told to MOS as a notification of its own:
// MOS drops the output of a plugin's functions and only says that one "reported an error".
func start() error {
	err := launch()
	if err == nil {
		if err := os.Remove(problemPath()); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	if running() {
		// only the old provider could not be taken away: notifications are sent
		if err := os.Remove(problemPath()); err != nil && !errors.Is(err, fs.ErrNotExist) {
			log.Print(err)
		}
		if terr := tell("old provider", "The Apprise plugin runs and sends, but could not take away the provider of its old version and tries again at the next start: "+err.Error(), "warning"); terr != nil {
			log.Print("MOS was not told: ", terr)
		}
		return err
	}
	if merr := makeRunDir(); merr == nil {
		if werr := os.WriteFile(problemPath(), []byte(cut(err.Error(), 500)), 0o600); werr != nil {
			log.Print(werr)
		}
	}
	if terr := tell("not started", "The Apprise plugin could not start, so it sends nothing: "+err.Error(), "alert"); terr != nil {
		log.Print("MOS was not told: ", terr)
	}
	return err
}

func launch() error {
	// one start at a time: two would each launch a service and overwrite the other's number
	unlock, err := lock("start.lock")
	if err != nil {
		return err
	}
	defer unlock()
	// after an update from a version that opened a port; a failure here does not keep the
	// service from starting
	old := retire()
	if running() {
		return old
	}
	// one of ours that is not ready, ex. left from before an update
	if err := stop(); err != nil {
		return errors.Join(old, err)
	}
	if err := os.Remove(readyPath()); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return errors.Join(old, err)
	}
	out, err := os.OpenFile(logFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return errors.Join(old, err)
	}
	defer out.Close()
	self, err := os.Executable()
	if err != nil {
		return errors.Join(old, err)
	}
	cmd := daemonCommand(self)
	cmd.Dir = "/"
	cmd.Stdout, cmd.Stderr = out, out
	// its own session and no pipe of the caller, so MOS does not wait for it
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return errors.Join(old, err)
	}
	if err := os.WriteFile(filepath.Join(runDir, "pid"), []byte(strconv.Itoa(cmd.Process.Pid)), 0o600); err != nil {
		// without its number nothing could stop it, and the next start would add a second one
		kerr := cmd.Process.Kill()
		cmd.Wait() // its own end is all there is to learn
		return errors.Join(old, err, kerr)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	for range 50 {
		select {
		case <-done:
			return errors.Join(old, fmt.Errorf("the service stopped at once: see %s", logFile))
		case <-time.After(100 * time.Millisecond):
		}
		if running() {
			return old
		}
	}
	return errors.Join(old, fmt.Errorf("the service did not come up: see %s", logFile))
}

func stop() error {
	n, err := pid()
	if err != nil {
		return nil // nothing of ours runs
	}
	if err := syscall.Kill(n, syscall.SIGTERM); err != nil {
		return err
	}
	for range 30 {
		if _, err := pid(); err != nil {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return errors.New("the service did not stop")
}

type State struct {
	Services []Service `json:"services"`
	Levels   []string  `json:"levels"`
	Running  bool      `json:"running"`
	Problem  string    `json:"problem"` // why the last start failed
	Fault    string    `json:"fault"`   // why MOS's notifications cannot be followed
	Dests    []View    `json:"destinations"`
}

func state() (State, error) {
	s, err := loadStore()
	if err != nil {
		return State{}, err
	}
	st := map[string]*Status{}
	if b, err := readFile(statusPath(), 1<<20); err == nil {
		if err := json.Unmarshal(b, &st); err != nil {
			return State{}, err
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return State{}, err
	}
	out := State{Services: services, Levels: levels, Running: running(), Dests: []View{}}
	if !out.Running {
		if b, err := readFile(problemPath(), 4<<10); err == nil {
			out.Problem = string(b)
		}
	}
	if out.Running {
		if b, err := readFile(faultPath(), 4<<10); err == nil {
			out.Fault = string(b)
		}
	}
	for _, d := range s.Destinations {
		out.Dests = append(out.Dests, view(d, st))
	}
	return out, nil
}

// The page leaves a destination to be saved in a file of its own, written through MOS's file
// call, so that secrets travel in a request body and never on a command line. One name per save:
// two pages saving at once do not overwrite each other.
var incomingName = regexp.MustCompile(`^incoming-[0-9a-f]{12}\.json$`)

func prepare() (string, error) {
	if err := makeRunDir(); err != nil {
		return "", err
	}
	// what a save that never finished left behind
	old, err := filepath.Glob(filepath.Join(runDir, "incoming-*.json"))
	if err != nil {
		return "", err
	}
	for _, p := range old {
		if fi, err := os.Stat(p); err == nil && time.Since(fi.ModTime()) > 10*time.Minute {
			if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return "", err
			}
		}
	}
	return filepath.Join(runDir, "incoming-"+randomHex(6)+".json"), nil
}

// save adds or changes one destination. A secret field left empty keeps its value,
// but only while the server it is sent to stays the same.
func save(in Destination) error {
	s := serviceByKey(in.Service)
	if s == nil {
		return fmt.Errorf("unknown service %q", in.Service)
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		in.Name = s.Name
	}
	if utf8.RuneCountInString(in.Name) > 60 {
		return errors.New("the name is longer than 60 characters")
	}
	if in.Levels == nil {
		in.Levels = []string{} // the page expects a list
	}
	if in.Enabled && len(in.Levels) == 0 {
		return errors.New("pick at least one level, or switch the destination off")
	}
	for _, l := range in.Levels {
		if !slices.Contains(levels, l) {
			return fmt.Errorf("unknown level %q", l)
		}
	}
	_, err := update(func(st *Store) error {
		at := -1
		for i, d := range st.Destinations {
			if in.ID != "" && d.ID == in.ID {
				at = i
			}
		}
		if in.ID != "" && at < 0 {
			return errors.New("this destination no longer exists")
		}
		values := map[string]string{}
		for _, f := range s.Fields {
			v := strings.TrimSpace(in.Values[f.Key])
			if f.Key == "password" {
				v = in.Values[f.Key]
			}
			if v == "" && f.Secret && at >= 0 && st.Destinations[at].Service == in.Service {
				old := st.Destinations[at].Values
				for _, g := range s.Fields {
					if (g.Key == "server" || g.Key == "host") && strings.TrimSpace(in.Values[g.Key]) != old[g.Key] && old[f.Key] != "" {
						return fmt.Errorf("%s: enter %s again, because the server changed", s.Name, f.Label)
					}
				}
				v = old[f.Key]
			}
			if v != "" {
				values[f.Key] = v
			}
		}
		in.Values = values
		if _, err := address(in); err != nil {
			return err
		}
		if at >= 0 {
			st.Destinations[at] = in
			return nil
		}
		if len(st.Destinations) >= maxDestinations {
			return fmt.Errorf("there are %d destinations already, the most this plugin keeps", maxDestinations)
		}
		in.ID = randomHex(6)
		st.Destinations = append(st.Destinations, in)
		return nil
	})
	return err
}

func apply(file string) error {
	if filepath.Dir(file) != runDir || !incomingName.MatchString(filepath.Base(file)) {
		return errors.New("that is not a file a save was prepared for")
	}
	b, err := readFile(file, 64<<10)
	if err != nil {
		return fmt.Errorf("nothing to save: %w", err)
	}
	if err := os.Remove(file); err != nil {
		return err
	}
	var d Destination
	if err := json.Unmarshal(b, &d); err != nil {
		return errors.New("what the page sent is not a destination")
	}
	return save(d)
}

func remove(id string) error {
	_, err := update(func(s *Store) error {
		n := len(s.Destinations)
		s.Destinations = slices.DeleteFunc(s.Destinations, func(d Destination) bool { return d.ID == id })
		if len(s.Destinations) == n {
			return errors.New("this destination no longer exists")
		}
		return nil
	})
	return err
}

func run(args []string) (any, error) {
	cmd, arg := "", ""
	if len(args) > 0 {
		cmd = args[0]
	}
	if len(args) > 1 {
		arg = args[1]
	}
	done := func(err error) (any, error) {
		if err != nil {
			return nil, err
		}
		return state()
	}
	switch cmd {
	case "state":
		return state()
	case "prepare":
		file, err := prepare()
		return map[string]string{"file": file}, err
	case "apply":
		return done(apply(arg))
	case "delete":
		return done(remove(arg))
	case "test":
		return test(arg)
	case "setup", "start":
		return done(start())
	case "stop":
		return done(stop())
	case "remove":
		return done(errors.Join(retire(), stop()))
	}
	return nil, errors.New("usage: mos-apprise state|prepare|apply FILE|delete ID|test ID|setup|start|stop|remove|serve")
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "serve" {
		log.Fatal(serve())
	}
	out, err := run(os.Args[1:])
	if err != nil {
		// MOS drops stdout when a command fails, so the error goes to stderr
		b, _ := json.Marshal(map[string]string{"error": err.Error()})
		fmt.Fprintln(os.Stderr, string(b))
		os.Exit(1)
	}
	if err := json.NewEncoder(os.Stdout).Encode(out); err != nil {
		log.Fatal(err)
	}
}
