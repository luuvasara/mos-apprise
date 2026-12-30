package main

// Versions before 2026.1230.1 had MOS post to a port on this machine, through a provider
// file on MOS's notifications page. The port could be one a container needs (8971 is
// Frigate's), so the provider is taken away and the message log is read instead.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

var (
	providerDir   = "/boot/config/notify/providers"
	restartNotify = func() error {
		out, err := exec.Command("/etc/init.d/notify", "restart").CombinedOutput()
		if err != nil {
			return fmt.Errorf("MOS's notification service did not restart: %v %s", err, cut(string(out), 200))
		}
		return nil
	}
)

const providerPath = "/mos-apprise/notify"

func providerFile() string { return filepath.Join(providerDir, "mos-apprise.json") }

type provider struct {
	Enabled bool     `json:"enabled"`
	URL     string   `json:"url"`
	Levels  []string `json:"levels"`
}

// oldProvider reads the provider an earlier version made. A file someone else made under
// the same name is not ours and is left alone.
func oldProvider() (p provider, ours bool, err error) {
	b, err := readFile(providerFile(), 64<<10)
	if errors.Is(err, fs.ErrNotExist) {
		return p, false, nil
	}
	if err != nil {
		return p, false, err
	}
	if json.Unmarshal(b, &p) != nil {
		return p, false, nil
	}
	return p, strings.HasPrefix(p.URL, "http://127.0.0.1:") && strings.HasSuffix(p.URL, providerPath), nil
}

// retire removes that provider. What was switched off or filtered on MOS's page stays so:
// it is carried over to the destinations.
func retire() error {
	// the provider may be gone already while MOS's notifier still has it, if it did not restart
	if _, err := os.Stat(restartPath()); err == nil {
		if err := restartAfterRemoval(); err != nil {
			return err
		}
	}
	p, ours, err := oldProvider()
	if err != nil || !ours {
		return err
	}
	if _, err := update(func(s *Store) error {
		for i := range s.Destinations {
			d := &s.Destinations[i]
			if len(p.Levels) > 0 {
				d.Levels = slices.DeleteFunc(d.Levels, func(l string) bool { return !slices.Contains(p.Levels, l) })
			}
			d.Enabled = d.Enabled && p.Enabled && len(d.Levels) > 0
		}
		return nil
	}); err != nil {
		return err
	}
	if err := makeRunDir(); err != nil {
		return err
	}
	// noted first: a failed restart is then tried again at the next start
	if err := os.WriteFile(restartPath(), nil, 0o600); err != nil {
		return err
	}
	if err := os.Remove(providerFile()); err != nil {
		return err
	}
	return restartAfterRemoval()
}

// restartPath marks a restart of MOS's notifier that is still owed. A restart of the server
// clears it, and restarts the notifier anyway.
func restartPath() string { return filepath.Join(runDir, "restart-notify") }

func restartAfterRemoval() error {
	if err := restartNotify(); err != nil {
		return err
	}
	return os.Remove(restartPath())
}
