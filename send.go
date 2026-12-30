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
	"unicode"
	"unicode/utf8"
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

// A secret shorter than this is replaced only where it stands as a word of its own: replaced
// everywhere, a password like "a1" would blank parts of half the words of an answer.
const shortSecret = 6

type redaction struct {
	long  *strings.Replacer
	short []string
}

func redactor(secrets []string) redaction {
	// longest first, so that a secret containing another is replaced whole
	sort.Slice(secrets, func(i, j int) bool { return len(secrets[i]) > len(secrets[j]) })
	var r redaction
	var pairs []string
	for _, s := range secrets {
		if len(s) < shortSecret {
			r.short = append(r.short, s)
		} else {
			pairs = append(pairs, s, "***")
		}
	}
	r.long = strings.NewReplacer(pairs...)
	return r
}

func (r redaction) Replace(text string) string {
	text = r.long.Replace(text)
	for _, s := range r.short {
		text = replaceWord(text, s)
	}
	return text
}

func wordRune(c rune) bool { return unicode.IsLetter(c) || unicode.IsDigit(c) }

// replaceWord blanks s where no letter or digit continues it.
func replaceWord(text, s string) string {
	first, _ := utf8.DecodeRuneInString(s)
	last, _ := utf8.DecodeLastRuneInString(s)
	var out strings.Builder
	done := 0
	for from := 0; ; {
		i := strings.Index(text[from:], s)
		if i < 0 {
			break
		}
		start, end := from+i, from+i+len(s)
		before, _ := utf8.DecodeLastRuneInString(text[:start])
		after, _ := utf8.DecodeRuneInString(text[end:])
		if (start > 0 && wordRune(first) && wordRune(before)) || (end < len(text) && wordRune(last) && wordRune(after)) {
			from = start + 1
			continue
		}
		out.WriteString(text[done:start])
		out.WriteString("***")
		done, from = end, end
	}
	out.WriteString(text[done:])
	return out.String()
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
		r.Messages[i] = cut(red.Replace(r.Messages[i]), 400)
	}
	for i := range r.Answers {
		r.Answers[i].Body = cut(red.Replace(r.Answers[i].Body), 500)
		r.Answers[i].Host = red.Replace(r.Answers[i].Host)
	}
	return r
}
