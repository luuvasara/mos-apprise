package main

import (
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
)

// A Field is one box of a service's form. Hint says where the value is found.
type Field struct {
	Key      string `json:"key"`
	Label    string `json:"label"`
	Hint     string `json:"hint"`
	Example  string `json:"example"`
	Secret   bool   `json:"secret"`
	Optional bool   `json:"optional"`
	// Options, when set, are the only values: the page shows them as a list to pick from.
	Options []Option `json:"options,omitempty"`
}

type Option struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

type Service struct {
	Key    string  `json:"key"`
	Name   string  `json:"name"`
	Note   string  `json:"note"`
	Fields []Field `json:"fields"`
	build  func(v map[string]string) (string, error)
}

var esc = url.PathEscape

// server splits an address such as https://host:8080/sub into the parts Apprise wants;
// the second result is "s" for https.
func server(v string) (string, string, error) {
	u, err := url.Parse(v)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", "", errors.New("the server address must look like https://host or http://192.168.1.5:8080")
	}
	s := ""
	if u.Scheme == "https" {
		s = "s"
	}
	return u.Host + strings.TrimRight(u.EscapedPath(), "/"), s, nil
}

// bareServer is server for the services that read a path as topics, targets or a room: a server
// that answers under a path would silently be sent to somewhere else.
func bareServer(v, name string) (string, string, error) {
	h, s, err := server(v)
	if err == nil && strings.Contains(h, "/") {
		err = fmt.Errorf("%s cannot be reached under a path (%s), only at a host and port, ex. https://%s.example.com", name, h[strings.Index(h, "/"):], strings.ToLower(name))
	}
	return h, s, err
}

func webhook(v, prefix string) (string, error) {
	if !strings.HasPrefix(v, prefix) || strings.ContainsAny(v, "?# ") {
		return "", fmt.Errorf("the webhook address must start with %s", prefix)
	}
	return v, nil
}

var services = []Service{
	{Key: "discord", Name: "Discord", Note: "A webhook posts into one channel.", Fields: []Field{
		{Key: "webhook", Label: "Webhook URL", Secret: true, Example: "https://discord.com/api/webhooks/123456/abcDEF",
			Hint: "Discord: channel settings, Integrations, Webhooks, New Webhook, Copy Webhook URL."}},
		build: func(v map[string]string) (string, error) {
			return webhook(v["webhook"], "https://discord.com/api/webhooks/")
		}},
	{Key: "telegram", Name: "Telegram", Note: "Messages come from a bot you own.", Fields: []Field{
		{Key: "token", Label: "Bot token", Secret: true, Example: "123456789:AAH4-exampleexample",
			Hint: "Write to @BotFather in Telegram, send /newbot and copy the token."},
		{Key: "chat", Label: "Chat ID", Example: "987654321",
			Hint: "Send your bot a message, then open https://api.telegram.org/botTOKEN/getUpdates and read chat, id. A group ID starts with -."}},
		build: func(v map[string]string) (string, error) {
			return "tgram://" + esc(v["token"]) + "/" + esc(v["chat"]), nil
		}},
	{Key: "email", Name: "Email", Note: "Sends through your mail provider's SMTP server.", Fields: []Field{
		{Key: "host", Label: "SMTP server", Example: "smtp.example.com", Hint: "Your mail provider's help pages name it under SMTP or outgoing mail."},
		{Key: "port", Label: "Port", Optional: true, Example: "587", Hint: "Empty means 587 with STARTTLS, 465 with TLS."},
		{Key: "security", Label: "Encryption", Optional: true, Example: "starttls",
			Options: []Option{{"starttls", "STARTTLS (port 587)"}, {"tls", "TLS (port 465)"}, {"none", "None"}},
			Hint:    "STARTTLS is the usual one, TLS is for servers on port 465. None only for a server in your own network: the password then travels in the clear."},
		{Key: "user", Label: "User name", Optional: true, Example: "nas@example.com", Hint: "Usually the full mail address. Empty if the server asks for no login."},
		{Key: "password", Label: "Password", Optional: true, Secret: true, Example: "app password",
			Hint: "Many providers want an app password made for this, not your normal one."},
		{Key: "from", Label: "Sender address", Example: "nas@example.com", Hint: "Most providers accept only your own address."},
		{Key: "to", Label: "Receiver address", Example: "you@example.com", Hint: "Where the messages go."}},
		build: func(v map[string]string) (string, error) {
			scheme, mode := "mailtos", "starttls"
			switch v["security"] {
			case "", "starttls":
			case "tls":
				mode = "ssl"
			case "none":
				scheme, mode = "mailto", ""
			}
			if strings.ContainsAny(v["host"], "/?#@ ") {
				return "", errors.New("the SMTP server is a name or address only, ex. smtp.example.com")
			}
			host := v["host"]
			if p := v["port"]; p != "" {
				if !digits(p) {
					return "", errors.New("the port is a number, ex. 587")
				}
				host += ":" + p
			}
			q := url.Values{"from": {v["from"]}, "to": {v["to"]}, "smtp": {v["host"]}}
			if mode != "" {
				q.Set("mode", mode)
			}
			if v["user"] != "" {
				q.Set("user", v["user"])
				q.Set("pass", v["password"])
			}
			return scheme + "://" + host + "?" + q.Encode(), nil
		}},
	{Key: "ntfy", Name: "ntfy", Note: "Push messages to the ntfy app, from ntfy.sh or your own server.", Fields: []Field{
		{Key: "server", Label: "Server", Example: "https://ntfy.sh", Hint: "https://ntfy.sh or the address of your own ntfy server."},
		{Key: "topic", Label: "Topic", Secret: true, Example: "nas-7f3k9q",
			Hint: "The name you subscribe to in the app. On ntfy.sh anyone who knows it can read it, so pick a long random one."},
		{Key: "token", Label: "Access token", Optional: true, Secret: true, Example: "tk_exampleexample", Hint: "Only for protected topics: ntfy account page, Access tokens."}},
		build: func(v map[string]string) (string, error) {
			h, s, err := bareServer(v["server"], "ntfy")
			if err != nil {
				return "", err
			}
			auth, q := "", ""
			if v["token"] != "" {
				auth, q = esc(v["token"])+"@", "?auth=token"
			}
			return "ntfy" + s + "://" + auth + h + "/" + esc(v["topic"]) + q, nil
		}},
	{Key: "gotify", Name: "Gotify", Note: "Your own Gotify server.", Fields: []Field{
		{Key: "server", Label: "Server", Example: "https://gotify.example.com", Hint: "The address you open Gotify at."},
		{Key: "token", Label: "Application token", Secret: true, Example: "AbCdEf123456789", Hint: "Gotify: Apps, Create application, copy the token."}},
		build: func(v map[string]string) (string, error) {
			h, s, err := server(v["server"])
			if err != nil {
				return "", err
			}
			return "gotify" + s + "://" + h + "/" + esc(v["token"]), nil
		}},
	{Key: "pushover", Name: "Pushover", Note: "A paid app for phone push messages.", Fields: []Field{
		{Key: "user", Label: "User key", Secret: true, Example: "uQiRzpo4DXghDmr9QzzfQu27cmVRsG", Hint: "Shown at the top of pushover.net after signing in."},
		{Key: "token", Label: "API token", Secret: true, Example: "azGDORePK8gMaC0QOYAMyEEuzJnyUi", Hint: "pushover.net, Create an Application/API Token."}},
		build: func(v map[string]string) (string, error) {
			return "pover://" + esc(v["user"]) + "@" + esc(v["token"]), nil
		}},
	{Key: "slack", Name: "Slack", Note: "An incoming webhook posts into one channel.", Fields: []Field{
		{Key: "webhook", Label: "Webhook URL", Secret: true, Example: "https://hooks.slack.com/services/T000/B000/XXXX",
			Hint: "api.slack.com/apps: your app, Incoming Webhooks, Add New Webhook to Workspace."}},
		build: func(v map[string]string) (string, error) {
			return webhook(v["webhook"], "https://hooks.slack.com/services/")
		}},
	{Key: "matrix", Name: "Matrix", Note: "Posts into a room as a Matrix account.", Fields: []Field{
		{Key: "server", Label: "Homeserver", Example: "https://matrix.org", Hint: "The server of the account that sends."},
		{Key: "user", Label: "User name", Example: "nasbot", Hint: "An account made for this, without @ and server part."},
		{Key: "password", Label: "Password", Secret: true, Example: "password of that account", Hint: "The password of the sending account."},
		{Key: "room", Label: "Room", Example: "#nas:matrix.org", Hint: "Room settings, Advanced or Addresses. The sender must have joined it."}},
		build: func(v map[string]string) (string, error) {
			h, s, err := bareServer(v["server"], "Matrix")
			if err != nil {
				return "", err
			}
			return "matrix" + s + "://" + esc(v["user"]) + ":" + escSecret(v["password"]) + "@" + h + "/" + esc(v["room"]), nil
		}},
	{Key: "signal", Name: "Signal", Note: "Needs a signal-cli-rest-api server of your own with a registered number.", Fields: []Field{
		{Key: "server", Label: "signal-cli-rest-api server", Example: "http://192.168.1.5:8080", Hint: "Where you run signal-cli-rest-api."},
		{Key: "from", Label: "Sender number", Example: "+358401234567", Hint: "The number registered in signal-cli-rest-api."},
		{Key: "to", Label: "Receiver number", Example: "+358407654321", Hint: "Who gets the message, with country code."}},
		build: func(v map[string]string) (string, error) {
			h, s, err := bareServer(v["server"], "Signal")
			if err != nil {
				return "", err
			}
			return "signal" + s + "://" + h + "/" + esc(v["from"]) + "/" + esc(v["to"]), nil
		}},
	{Key: "homeassistant", Name: "Home Assistant", Note: "Shows as a notification in Home Assistant.", Fields: []Field{
		{Key: "server", Label: "Home Assistant address", Example: "http://homeassistant.local:8123", Hint: "The address you open Home Assistant at."},
		{Key: "token", Label: "Long-lived access token", Secret: true, Example: "eyJhbGciOi.example",
			Hint: "Home Assistant: your profile, Security, Long-lived access tokens, Create token."}},
		build: func(v map[string]string) (string, error) {
			h, s, err := server(v["server"])
			if err != nil {
				return "", err
			}
			return "hassio" + s + "://" + h + "/" + esc(v["token"]), nil
		}},
	{Key: "url", Name: "Other (Apprise address)", Note: "Any of the services Apprise knows, written as one address.", Fields: []Field{
		{Key: "url", Label: "Apprise address", Secret: true, Example: "json://192.168.1.5:9000/hook",
			Hint: "The format of each service is listed at appriseit.com/services. The whole address is treated as a secret."}},
		build: func(v map[string]string) (string, error) {
			u := v["url"]
			if i := strings.Index(u, "://"); i < 1 || strings.ContainsAny(u, " \n") {
				return "", errors.New("an Apprise address looks like name://..., ex. json://192.168.1.5:9000/hook")
			}
			return u, nil
		}},
}

// escSecret also escapes what would end the password part of an address.
func escSecret(s string) string {
	return strings.NewReplacer("@", "%40", ":", "%3A").Replace(esc(s))
}

func digits(s string) bool {
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return s != "" && len(s) <= 5
}

func serviceByKey(k string) *Service {
	for i := range services {
		if services[i].Key == k {
			return &services[i]
		}
	}
	return nil
}

// address checks the values of a destination and returns its Apprise address.
func address(d Destination) (string, error) {
	s := serviceByKey(d.Service)
	if s == nil {
		return "", fmt.Errorf("unknown service %q", d.Service)
	}
	for _, f := range s.Fields {
		v := d.Values[f.Key]
		if v == "" && !f.Optional {
			return "", fmt.Errorf("%s: %s is missing, ex. %s", s.Name, f.Label, f.Example)
		}
		if len(v) > 2000 || strings.ContainsAny(v, "\r\n\x00") {
			return "", fmt.Errorf("%s: %s is too long or has line breaks", s.Name, f.Label)
		}
		if v != "" && f.Options != nil && !slices.ContainsFunc(f.Options, func(o Option) bool { return o.Value == v }) {
			return "", fmt.Errorf("%s: %s is not one of the choices, ex. %s", s.Name, f.Label, f.Options[0].Value)
		}
	}
	return s.build(d.Values)
}

// secretsOf lists the strings that must never show up in an answer, a status or a log.
func secretsOf(d Destination, addr string) []string {
	var out []string
	// add takes a secret of any length
	add := func(s string) {
		if s == "" {
			return
		}
		out = append(out, s, url.QueryEscape(s), url.PathEscape(s))
		if u, err := url.PathUnescape(s); err == nil && u != s {
			out = append(out, u)
		}
	}
	s := serviceByKey(d.Service)
	if s != nil {
		for _, f := range s.Fields {
			if f.Secret {
				add(d.Values[f.Key])
			}
		}
	}
	// Parts of the address: a service's answer often repeats a token without the rest.
	rest := addr
	if i := strings.Index(rest, "://"); i >= 0 {
		rest = rest[i+3:]
	}
	end := strings.IndexAny(rest, "/?#")
	if end < 0 {
		end = len(rest)
	}
	authority, tail := rest[:end], rest[end:]
	// what stands before the @ is a login: the password whatever it looks like
	if at := strings.LastIndex(authority, "@"); at >= 0 {
		user, password, has := strings.Cut(authority[:at], ":")
		switch {
		case has:
			add(password)
			// the name before a password is not a secret by itself
			if len(user) >= 6 && !strings.Contains(user, ".") {
				add(user)
			}
		default:
			add(user) // alone it is usually a token
		}
		authority = authority[at+1:]
	}
	separator := func(r rune) bool { return strings.ContainsRune("/@:?&=#", r) }
	for _, p := range strings.FieldsFunc(authority, separator) {
		// a host name with a dot is not a secret and helps to find the fault
		if len(p) >= 6 && !strings.Contains(p, ".") {
			add(p)
		}
	}
	// short words here are option names and the like
	for _, p := range strings.FieldsFunc(tail, separator) {
		if len(p) >= 6 {
			add(p)
		}
	}
	// In a free address nobody said which part is secret: also a short host without a dot, short
	// parts of the path and short values of options, from three characters on. Option names stay.
	if d.Service == "url" {
		host, port, has := strings.Cut(authority, ":")
		if has && !digits(port) {
			host = authority
		}
		path, query, _ := strings.Cut(tail, "?")
		parts := append(strings.FieldsFunc(path, separator), host)
		for _, pair := range strings.Split(query, "&") {
			if _, v, ok := strings.Cut(pair, "="); ok {
				parts = append(parts, v)
			}
		}
		for _, p := range parts {
			if len(p) >= 3 && len(p) < shortSecret && !strings.Contains(p, ".") {
				add(p)
			}
		}
	}
	return out
}
