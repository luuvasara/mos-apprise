package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strings"
	"syscall"
	"time"
)

var (
	python      = "/usr/bin/python3"
	sender      = "/usr/lib/mos-apprise/send.py"
	sendTimeout = 40 * time.Second // below the 60 s MOS gives a page's request
)

type Answer struct {
	Host   string `json:"host"`
	Status int    `json:"status"`
	Body   string `json:"body"`
}

type Result struct {
	OK       bool     `json:"ok"`
	Answers  []Answer `json:"answers"`
	Messages []string `json:"messages"`
}

// Text says what happened in one line.
func (r Result) Text() string {
	parts := append([]string(nil), r.Messages...)
	for _, a := range r.Answers {
		if a.Status >= 300 || !r.OK {
			parts = append(parts, strings.TrimSpace(fmt.Sprintf("%s answered %d %s", a.Host, a.Status, a.Body)))
		}
	}
	if len(parts) == 0 {
		if r.OK {
			return "Accepted by the service."
		}
		return "Apprise reports a failure and gives no reason."
	}
	return cut(strings.Join(parts, " | "), 600)
}

func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "") + "..."
}

func redactor(secrets []string) *strings.Replacer {
	// longest first, so that a secret containing another is replaced whole
	sort.Slice(secrets, func(i, j int) bool { return len(secrets[i]) > len(secrets[j]) })
	var pairs []string
	for _, s := range secrets {
		pairs = append(pairs, s, "***")
	}
	return strings.NewReplacer(pairs...)
}

type job struct {
	URL   string `json:"url"`
	Title string `json:"title"`
	Body  string `json:"body"`
	Type  string `json:"type"`
	Check bool   `json:"check,omitempty"`
}

// deliver runs the Python helper once. It runs without root's rights: it needs none.
func deliver(d Destination, title, body, kind string, check bool) Result {
	fail := func(msg string) Result { return Result{Messages: []string{msg}} }
	addr, err := address(d)
	if err != nil {
		return fail(err.Error())
	}
	red := redactor(secretsOf(d, addr))
	in, err := json.Marshal(job{addr, title, body, kind, check})
	if err != nil {
		return fail(err.Error())
	}
	ctx, cancel := context.WithTimeout(context.Background(), sendTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, python, "-I", "-B", sender)
	cmd.Dir = "/"
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=/nonexistent", "LANG=C.UTF-8"}
	for _, k := range []string{"http_proxy", "https_proxy", "no_proxy", "HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY"} {
		if v, ok := os.LookupEnv(k); ok {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
	}
	if os.Geteuid() == 0 {
		cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: 65534, Gid: 65534, Groups: []uint32{}}}
	}
	cmd.Stdin = bytes.NewReader(in)
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	cmd.WaitDelay = time.Second
	err = cmd.Run()
	if ctx.Err() != nil {
		return fail(fmt.Sprintf("No answer within %s.", sendTimeout))
	}
	var r Result
	if err != nil || json.Unmarshal(out.Bytes(), &r) != nil {
		lines := strings.Split(strings.TrimSpace(errOut.String()), "\n")
		return fail(cut(red.Replace(fmt.Sprintf("The sending helper failed: %v %s", err, lines[len(lines)-1])), 400))
	}
	for i := range r.Messages {
		r.Messages[i] = red.Replace(r.Messages[i])
	}
	for i := range r.Answers {
		r.Answers[i].Body = red.Replace(r.Answers[i].Body)
		r.Answers[i].Host = red.Replace(r.Answers[i].Host)
	}
	return r
}
