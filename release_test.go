package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// homepage, support and author are written once, in the listing; the page's build adds them
// to the manifest.
func TestListingFieldsOnce(t *testing.T) {
	read := func(file string) string {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	var listing struct{ Homepage, Support, Author string }
	if err := json.Unmarshal([]byte(read("plugins/apprise.json")), &listing); err != nil {
		t.Fatal(err)
	}
	if listing.Homepage == "" || listing.Support == "" || listing.Author == "" {
		t.Fatalf("the listing lacks one of them: %+v", listing)
	}
	if twice := regexp.MustCompile(`(?m)^\s*(homepage|author|support|donate):`).FindString(read("page/plugin.config.js")); twice != "" {
		t.Fatal("also written in page/plugin.config.js:", twice)
	}
	if !strings.Contains(read("page/vite.config.js"), "plugins/${config.name}.json") {
		t.Fatal("the build does not read the listing")
	}
}

// hookCalls runs one of the functions MOS calls, with a stand-in for the program, and says
// with which words it was called.
func hookCalls(t *testing.T, hook string) string {
	t.Helper()
	b, err := os.ReadFile("functions")
	if err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(t.TempDir(), "calls")
	script := "record() { echo \"$*\" >>\"$LOG\"; }\n" + strings.ReplaceAll(string(b), "/usr/bin/plugins/mos-apprise", "record") + "\n" + hook + "\n"
	cmd := exec.Command("bash", "-c", script)
	cmd.Env = append(os.Environ(), "LOG="+log)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s: %v %s", hook, err, out)
	}
	said, err := os.ReadFile(log)
	if err != nil {
		t.Fatalf("%s called nothing: %v", hook, err)
	}
	return strings.Join(strings.Fields(string(said)), " ")
}

// install also runs over a running plugin: the program of the version before must not stay.
func TestInstallReplacesTheRunningProgram(t *testing.T) {
	for _, hook := range []string{"install", "plugin_update"} {
		if got := hookCalls(t, hook); got != "stop setup" {
			t.Fatalf("%s called: %s", hook, got)
		}
	}
}

// The service starts again at an update too, and what it keeps in memory is gone.
func TestTextsSayAnUpdateEmptiesWhatIsKept(t *testing.T) {
	for file, want := range map[string]string{
		"README.md":           "A restart of the server or an update of the plugin loses them.",
		"page/src/Plugin.vue": "nothing since the plugin's service started",
	} {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), want) {
			t.Errorf("%s does not say %q", file, want)
		}
	}
}
