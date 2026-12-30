package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The real helper, with stand-ins for Apprise and requests: an answer and a message that carry
// the secret just across the place where they are shortened.
func TestASecretIsRemovedBeforeAnythingIsShortened(t *testing.T) {
	dir := sandbox(t)
	real, err := exec.LookPath("python3")
	must(t, err)
	helper, err := os.ReadFile("python/send.py")
	must(t, err)
	must(t, os.MkdirAll(filepath.Join(dir, "site", "apprise"), 0o755))
	must(t, os.MkdirAll(filepath.Join(dir, "site", "requests"), 0o755))
	write(t, filepath.Join(dir, "site", "requests", "__init__.py"), `
class Session:
    def get_redirect_target(self, resp): return None
    def send(self, request, **kwargs):
        class R: status_code, text = 401, "x" * 492 + " tk_supersecret99 end"
        return R()
`, 0o644)
	write(t, filepath.Join(dir, "site", "apprise", "__init__.py"), `
import logging, requests
__version__ = "stand-in"
class AppriseAsset:
    def __init__(self, **kw): pass
class Apprise:
    def __init__(self, **kw): pass
    def add(self, url): return True
    def notify(self, **kw):
        class Q: url = "https://ntfy.example.org/t"
        requests.Session().send(Q())
        logging.getLogger("apprise").warning("y" * 392 + " tk_supersecret99 end")
        return False
`, 0o644)
	python, sender = real, filepath.Join(dir, "send.py")
	write(t, sender, string(helper), 0o644)
	r := deliver(ntfy("alert"), "t", "b", "info", false)
	if len(r.Answers) != 1 || len(r.Messages) != 1 {
		t.Fatalf("control: %+v", r)
	}
	for what, s := range map[string]string{"answer": r.Answers[0].Body, "message": r.Messages[0]} {
		if strings.Contains(s, "tk_s") || !strings.Contains(s, "***") {
			t.Errorf("%s ends in %q", what, s[len(s)-20:])
		}
	}
	if len(r.Answers[0].Body) > 503 || len(r.Messages[0]) > 403 {
		t.Errorf("not shortened: %d, %d", len(r.Answers[0].Body), len(r.Messages[0]))
	}
}
