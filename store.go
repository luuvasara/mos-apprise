package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// Paths are variables so that tests run in a folder of their own.
var (
	storeDir = "/boot/optional/plugins/apprise" // MOS removes it with the plugin
	runDir   = "/run/mos-apprise"               // memory: gone at a restart of the server
)

const (
	maxDestinations = 20
	defaultPort     = 8971
)

type Destination struct {
	ID      string            `json:"id"`
	Name    string            `json:"name"`
	Service string            `json:"service"`
	Values  map[string]string `json:"values"`
	Levels  []string          `json:"levels"`
	Enabled bool              `json:"enabled"`
}

type Store struct {
	Port         int           `json:"port"`
	Token        string        `json:"token"` // what MOS shows to the service on 127.0.0.1
	Destinations []Destination `json:"destinations"`
}

func randomHex(n int) string {
	b := make([]byte, n)
	rand.Read(b) // never fails
	return hex.EncodeToString(b)
}

func storePath() string { return filepath.Join(storeDir, "destinations.json") }

// readFile refuses links and anything that is not a plain file of bounded size.
func readFile(path string, limit int64) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() || fi.Size() > limit {
		return nil, errors.New(path + " is not a plain file of a sensible size")
	}
	b := make([]byte, fi.Size())
	n, err := f.Read(b)
	if err != nil && fi.Size() > 0 {
		return nil, err
	}
	return b[:n], nil
}

// writeFile replaces a file in one step, so a reader never sees half of it.
func writeFile(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".new-*") // 0600
	if err != nil {
		return err
	}
	defer os.Remove(f.Name()) // no effect after the rename
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// loadStore gives an empty store when there is none yet; a damaged one is an error,
// so that it is never overwritten with an empty one.
func loadStore() (Store, error) {
	s := Store{Port: defaultPort}
	b, err := readFile(storePath(), 1<<20)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(b, &s); err != nil {
		return s, errors.New(storePath() + " is damaged and was left as it is: " + err.Error())
	}
	return s, nil
}

// update changes the store under a lock and writes it.
func update(change func(*Store) error) (Store, error) {
	var s Store
	if err := os.MkdirAll(storeDir, 0o700); err != nil {
		return s, err
	}
	unlock, err := lock("store.lock")
	if err != nil {
		return s, err
	}
	defer unlock()
	if s, err = loadStore(); err != nil {
		return s, err
	}
	if s.Token == "" {
		s.Token = randomHex(24)
	}
	if err := change(&s); err != nil {
		return s, err
	}
	return s, writeFile(storePath(), s)
}

func makeRunDir() error {
	if err := os.Mkdir(runDir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	return nil
}

func lock(name string) (func(), error) {
	if err := makeRunDir(); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(runDir, name), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, err
	}
	return func() { f.Close() }, nil
}
