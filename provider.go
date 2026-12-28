package main

// The provider is one JSON file of MOS's own, the same as "+" on the notifications page
// makes. mos-notify reads it when it starts and posts every notification to us.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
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

const (
	providerName = "mos-apprise"
	providerPath = "/mos-apprise/notify"
)

func providerFile() string { return filepath.Join(providerDir, providerName+".json") }

type provider struct {
	Enabled      bool              `json:"enabled"`
	User         any               `json:"user"`
	Token        any               `json:"token"`
	URL          string            `json:"url"`
	Method       string            `json:"method"`
	Headers      map[string]string `json:"headers"`
	Body         map[string]any    `json:"body"`
	AlertMapping map[string]any    `json:"alert_mapping"`
	ColorPrio    any               `json:"color_prio"`
	Levels       []string          `json:"levels"`
}

func wanted(s Store) provider {
	return provider{
		Enabled: true, User: false, Token: s.Token,
		URL:     fmt.Sprintf("http://127.0.0.1:%d%s", s.Port, providerPath),
		Method:  "POST",
		Headers: map[string]string{"Content-Type": "application/json", "Authorization": "Bearer {{.Token}}"},
		Body:    map[string]any{"title": "{{.Title}}", "body": "{{.Message}}", "level": "{{.Priority}}"},
		// no mapping: the level arrives as MOS names it; each destination picks its levels
		AlertMapping: map[string]any{}, ColorPrio: map[string]any{},
		Levels: []string{"info", "normal", "warning", "alert"},
	}
}

// current reads the provider file. ours is false for a file someone else made.
func current() (p provider, found, ours bool, err error) {
	b, err := readFile(providerFile(), 64<<10)
	if errors.Is(err, fs.ErrNotExist) {
		return p, false, false, nil
	}
	if err != nil {
		return p, true, false, err
	}
	if err := json.Unmarshal(b, &p); err != nil {
		return p, true, false, nil
	}
	ours = strings.HasPrefix(p.URL, "http://127.0.0.1:") && strings.HasSuffix(p.URL, providerPath)
	return p, true, ours, nil
}

// connect writes the provider, keeping what the admin chose on MOS's page (on or off,
// levels), and restarts MOS's notification service if anything changed.
func connect(s Store) error {
	old, found, ours, err := current()
	if err != nil {
		return err
	}
	if found && !ours {
		return fmt.Errorf("%s exists and was not made by this plugin, so it was left alone. Rename or delete that provider on MOS's notifications page", providerFile())
	}
	p := wanted(s)
	if found {
		p.Enabled = old.Enabled
		if len(old.Levels) > 0 {
			p.Levels = old.Levels
		}
		a, _ := json.Marshal(old)
		b, _ := json.Marshal(p)
		if string(a) == string(b) {
			return nil
		}
	}
	if err := os.MkdirAll(providerDir, 0o755); err != nil {
		return err
	}
	if err := writeFile(providerFile(), p); err != nil {
		return err
	}
	return restartNotify()
}

// disconnect removes the provider, only if it is ours.
func disconnect() error {
	_, found, ours, err := current()
	if err != nil || !found || !ours {
		return err
	}
	if err := os.Remove(providerFile()); err != nil {
		return err
	}
	return restartNotify()
}
