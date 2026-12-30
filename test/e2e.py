# Installs the built package in a container without any network and drives it with
# stand-in services on the loopback address. With /in/mos-notify (the program from a MOS
# image) MOS's own sender feeds it; without, that part is reported as skipped.
import base64
import glob
import json
import os
import socket
import subprocess
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

ok = True
seen = []  # (path, headers, body)
connects = []
peaks = [0]  # kB, the largest sending helper seen
mails = []
uids = set()


def check(cond, text):
    global ok
    ok = ok and bool(cond)
    print(("PASS " if cond else "FAIL ") + text, flush=True)


class Stand(BaseHTTPRequestHandler):
    def do_GET(self):
        self.handle_any()

    do_POST = do_PUT = do_GET

    def do_CONNECT(self):  # a proxy that lets nothing through, but shows where one wanted to go
        connects.append(self.path)
        self.send_response(403, "stand-in")
        self.end_headers()

    def handle_any(self):
        body = self.rfile.read(int(self.headers.get("content-length", 0)))
        seen.append((self.path, dict(self.headers), body.decode(errors="replace")))
        for p in glob.glob("/proc/[0-9]*"):
            try:
                if b"send.py" in open(p + "/cmdline", "rb").read():
                    # real, effective, saved and file system user
                    status = open(p + "/status").read()
                    uids.add(tuple(status.split("Uid:")[1].split("\n")[0].split()))
                    peaks.append(int(status.split("VmHWM:")[1].split()[0]))
            except OSError:
                pass
        code, extra, out = 200, {}, b'{"result":"ok","event_id":"$1","room_id":"!r:h","access_token":"at","home_server":"h","user_id":"@u:h"}'
        if self.path.startswith("/redir-away"):
            code, extra = 307, {"Location": "http://127.0.0.2:8099/stolen"}
        elif self.path.startswith("/redir-near"):
            code, extra = 307, {"Location": "http://127.0.0.1:8099/landed"}
        elif self.path.startswith("/refuse"):
            code, out = 401, ("no such token " + self.path).encode()
            if self.path.startswith("/refuse-long"):  # the secret lies across the place where an answer is cut
                out = ("x" * 490 + self.path.rsplit("/", 1)[-1]).encode()
        self.send_response(code)
        for k, v in extra.items():
            self.send_header(k, v)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(out)))
        self.end_headers()
        self.wfile.write(out)

    def log_message(self, *a):
        pass


def smtp(listener):
    while True:
        c, _ = listener.accept()
        f = c.makefile("rwb")
        say = lambda s: (f.write((s + "\r\n").encode()), f.flush())
        say("220 stand-in")
        lines, data = [], False
        for raw in f:
            line = raw.decode(errors="replace").rstrip("\r\n")
            lines.append(line)
            if data:
                if line == ".":
                    data = False
                    say("250 queued")
            elif line.upper().startswith("EHLO"):
                say("250-stand-in\r\n250 AUTH PLAIN LOGIN")
            elif line.upper().startswith("AUTH PLAIN"):
                say("235 ok")
            elif line.upper() == "DATA":
                data = True
                say("354 go on")
            elif line.upper() == "QUIT":
                say("221 bye")
                break
            else:
                say("250 ok")
        mails.append(lines)
        f.close()
        c.close()


server = ThreadingHTTPServer(("0.0.0.0", 8099), Stand)
threading.Thread(target=server.serve_forever, daemon=True).start()
mail = socket.create_server(("127.0.0.1", 8025))
threading.Thread(target=smtp, args=(mail,), daemon=True).start()

B = "/usr/bin/plugins/mos-apprise"
real = os.path.exists("/in/mos-notify")
OLD = "/boot/config/notify/providers/mos-apprise.json"
os.makedirs("/boot/config/notify/providers", exist_ok=True)
os.makedirs("/etc/init.d", exist_ok=True)
with open("/etc/init.d/notify", "w") as f:
    f.write("#!/bin/sh\n[ -f /run/n.pid ] && kill $(cat /run/n.pid) 2>/dev/null\nsleep 0.3\n")
    if real:
        f.write("/in/mos-notify --verbose >>/tmp/notify.log 2>&1 &\necho $! >/run/n.pid\n")
os.chmod("/etc/init.d/notify", 0o755)
# MOS's own kind of provider, to show that it works with and without this plugin
json.dump({"enabled": True, "url": "http://127.0.0.1:8099/mos-own", "method": "POST", "headers": {"Content-Type": "application/json"},
           "body": {"message": "{{.Message}}"}}, open("/boot/config/notify/providers/Own.json", "w"))

deb = glob.glob("/in/*.deb")[0]
subprocess.run(["dpkg", "-i", deb], check=True, stdout=subprocess.DEVNULL)


def app(*args, env=None):
    p = subprocess.run([B, *args], capture_output=True, text=True, env=env)
    return p.returncode, json.loads(p.stdout or p.stderr)


def save(service, name, values, levels=("alert", "warning", "normal"), enabled=False):
    upload = app("prepare")[1]["file"]
    with open(upload, "w") as f:
        json.dump({"service": service, "name": name, "values": values, "levels": list(levels), "enabled": enabled}, f)
    code, out = app("apply", upload)
    if code:
        print("save refused:", out)
        return None
    return [d for d in out["destinations"] if d["name"] == name][0]["id"]


subprocess.run(["bash", "-c", "source /in/functions; install"], check=True)
code, st = app("state")
check(st["running"] and not st["problem"], "install starts the service")
check(not os.path.exists(OLD), "and adds no provider to MOS")


def listening(pid):
    """local addresses of the network sockets a process holds"""
    held = set()
    for fd in glob.glob("/proc/%s/fd/*" % pid):
        try:
            link = os.readlink(fd)
        except OSError:
            continue
        if link.startswith("socket:["):
            held.add(link[8:-1])
    out = []
    for table in ("/proc/net/tcp", "/proc/net/tcp6", "/proc/net/udp", "/proc/net/udp6"):
        out += [line.split()[1] for line in open(table).readlines()[1:] if line.split()[9] in held]
    return out


service = open("/run/mos-apprise/pid").read()
check(listening(service) == [], "the service opens no port: %s" % listening(service))
# port 8971, Frigate's, held by somebody else: nothing to us
frigate = socket.create_server(("0.0.0.0", 8971))
app("stop")
code, st = app("start")
check(st.get("running"), "starts while another program holds port 8971")
check(listening(os.getpid()) != [], "control: a held port is seen by that look")
frigate.close()

LOG = "/var/mos/notify/notifications.json"


def stand_in_notifier():
    """what mos-notify does for us: take a message on its socket and add it to the log"""
    s = socket.socket(socket.AF_UNIX)
    s.bind("/run/mos-notify.sock")
    s.listen()

    def run():
        entries = []
        while True:
            c, _ = s.accept()
            m = json.loads(c.recv(4096))
            c.close()
            entries.append(dict(m, id=time.time_ns(), timestamp=time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime())))
            os.makedirs(os.path.dirname(LOG), exist_ok=True)
            with open(LOG, "w") as f:
                json.dump(entries, f)

    threading.Thread(target=run, daemon=True).start()


# "Test" goes through MOS's notifier and its log, so a notifier has to run
if real:
    subprocess.run(["/etc/init.d/notify"], check=True)
else:
    stand_in_notifier()
    print("SKIPPED every part that needs mos-notify itself: no /in/mos-notify, a stand-in writes the log")
time.sleep(1)

# every form against a stand-in
base = "http://127.0.0.1:8099"
S = "SECRETvalue0123456789"
local = {
    "ntfy": ({"server": base, "topic": "topic" + S, "token": "tk_" + S}, lambda: any(S in json.dumps(x) for x in seen)),
    "gotify": ({"server": base, "token": S}, lambda: any("/message" in p for p, _, _ in seen)),
    "homeassistant": ({"server": base, "token": S}, lambda: any("persistent_notification" in p for p, _, _ in seen)),
    "matrix": ({"server": base, "user": "nasbot", "password": "p@ss:w/rd" + S, "room": "#nas:stand.in"}, lambda: any("p@ss:w/rd" + S in b for _, _, b in seen)),
    "signal": ({"server": base, "from": "+358401234567", "to": "+358407654321"}, lambda: any("/v2/send" in p for p, _, _ in seen)),
    "url": ({"url": "json://127.0.0.1:8099/hook/" + S}, lambda: any(p.startswith("/hook/") for p, _, _ in seen)),
}
for service, (values, arrived) in local.items():
    seen.clear()
    i = save(service, service, values)
    code, r = app("test", i) if i else (1, {})
    check(i and r.get("ok") and arrived(), "%s: the stand-in got the message (%s)" % (service, [p[:60] for p, _, _ in seen][-2:]))
    check(S not in json.dumps(r), "%s: no secret in the test answer" % service)
if real:
    logged = json.load(open(LOG))
    check(sum("mos-apprise: test " in e["title"] for e in logged) == len(local),
          "every test went through the log of the real mos-notify")
    # the same without the notifier: the test says that nothing gets through
    os.kill(int(open("/run/n.pid").read()), 15)
    time.sleep(0.5)
    code, r = app("test", save("url", "nonotify", local["url"][0]))
    check(not r["ok"] and "cannot be reached" in json.dumps(r), "without mos-notify the test fails and says why")
    subprocess.run(["/etc/init.d/notify"], check=True)
    time.sleep(1)
check(uids == {("65534",) * 4}, "the sending helper runs as nobody (saw uids %s)" % uids)

i = save("email", "email", {"host": "127.0.0.1", "port": "8025", "security": "none", "user": "nas@example.org",
                             "password": "pw " + S, "from": "nas@example.org", "to": "me@example.org"})
code, r = app("test", i)
time.sleep(0.5)
auth = [base64.b64decode(line.split()[2]).decode() for m in mails for line in m if line.upper().startswith("AUTH PLAIN ")]
check(r.get("ok") and any("RCPT TO:<me@example.org>" in line or "rcpt to:<me@example.org>" in line for m in mails for line in m),
      "email: the stand-in SMTP server got a mail for the receiver (%s)" % r.get("messages"))
check(any(S in a for a in auth), "email: logged in with the saved password")

# the service sends, so it is the service that needs the proxy
env = dict(os.environ, HTTPS_PROXY=base)
app("stop")
app("start", env=env)
# samples in the form of a service's secrets are put together from parts
# (not the form's own examples, which every state answer carries)
push_user, push_token = "uQiRzpo4" + "DXghDmr9QzzfQu27cmTEST", "azGDORe" + "PK8gMaC0QOYAMyEEuzTEST"
slack_parts = ("T1JJ3T" + "3L2", "A1BRT" + "D4RD", "TIiajkd" + "nlazkcOXrIdevi7F9")
fixed = {
    "discord": ({"webhook": "https://discord.com/api/webhooks/123456789012345678/" + S}, "discord.com:443"),
    "telegram": ({"token": "123456789" + ":AAH4" + S, "chat": "987654321"}, "api.telegram.org:443"),
    "pushover": ({"user": push_user, "token": push_token}, "api.pushover.net:443"),
    "slack": ({"webhook": "https://hooks.slack.com/services/" + "/".join(slack_parts)}, "hooks.slack.com:443"),
}
for service, (values, host) in fixed.items():
    connects.clear()
    i = save(service, service, values)
    code, r = app("test", i) if i else (1, {})
    said = json.dumps(r)
    check(i and host in connects and not r.get("ok"), "%s: Apprise takes the form and would call %s; a refusal is reported" % (service, host))
    check(S not in said and "azGDORe" not in said and "TIiajkd" not in said, "%s: no secret in the failure text: %s" % (service, str(r.get("messages"))[:120]))

# redirects
for path, landed, want in (("redir-away", "/stolen", False), ("redir-near", "/landed", True)):
    seen.clear()
    i = save("url", path, {"url": "json://127.0.0.1:8099/%s/%s" % (path, S)})
    code, r = app("test", i)
    got = any(p == landed for p, _, _ in seen)
    check(got == want, "%s: %s" % (path, "followed (control)" if want else "not followed to another server"))
    if not want:
        check(not r["ok"] and "redirect" in json.dumps(r["messages"]), "and the page says why")

seen.clear()
i = save("url", "refused", {"url": "json://127.0.0.1:8099/refuse/" + S})
code, r = app("test", i)
check(not r["ok"] and r["answers"][0]["status"] == 401 and "no such token" in r["answers"][0]["body"] and S not in json.dumps(r),
      "the service's own answer is shown, secrets removed: %s" % r["answers"][0]["body"])

seen.clear()
i = save("url", "long", {"url": "json://127.0.0.1:8099/refuse-long/" + S})
code, r = app("test", i)
said = json.dumps(r)
check("***" in said and S[:8] not in said, "no part of a secret is left where an answer is cut: ...%s" % r["answers"][0]["body"][-24:])

raw = subprocess.run([B, "state"], capture_output=True, text=True).stdout
check(not any(x in raw for x in (S, push_user, push_token, slack_parts[2])), "state never returns a secret")
peak = max(peaks)

for d in json.loads(raw)["destinations"]:
    app("delete", d["id"])


def rss(pid):
    s = open("/proc/%s/status" % pid).read()
    return int(s.split("VmRSS:")[1].split()[0])


def notify(priority, message):
    s = socket.socket(socket.AF_UNIX)
    s.connect("/run/mos-notify.sock")
    s.sendall(json.dumps({"title": "Disk", "message": message, "priority": priority}).encode())
    s.close()


if real:
    save("url", "phone", {"url": "json://127.0.0.1:8099/phone"}, levels=("alert", "normal"), enabled=True)
    save("url", "broken", {"url": "json://127.0.0.1:8099/refuse/" + S}, levels=("alert",), enabled=True)
    seen.clear()
    for level in ("normal", "warning", "alert"):
        notify(level, "message " + level)
        time.sleep(3)
    phone = [json.loads(b) for p, _, b in seen if p == "/phone"]
    check([m["type"] for m in phone] == ["info", "failure"], "mos-notify to the plugin: the chosen levels arrive as %s" % [(m["type"], m["message"]) for m in phone])
    check(sum(p == "/mos-own" for p, _, _ in seen) == 3, "MOS's own provider got all three")
    code, st = app("state")
    d = {x["name"]: x["status"] for x in st["destinations"]}
    check(d["phone"].get("lastSent") and not d["phone"].get("lastError"), "last sent is shown")
    check(d["broken"].get("retrying") and "401" in d["broken"].get("lastError", "") and S not in json.dumps(st), "a failed send shows its error and is retried")
    seen.clear()
    time.sleep(32)
    check(sum(p.startswith("/refuse") for p, _, _ in seen) == 1, "one retry after 30 seconds")
    idle = rss(open("/run/mos-apprise/pid").read())
    print("MEMORY service idle: %d kB; largest process of a send: %d kB" % (idle, peak))
    app("stop")
    seen.clear()
    notify("alert", "with the plugin dead")
    time.sleep(2)
    check(any(p == "/mos-own" for p, _, _ in seen) and not any(p == "/phone" for p, _, _ in seen),
          "with the plugin's service stopped MOS's own provider still works")
    code, st = app("state")
    check(not st["running"], "and the page says the service is not running")
else:
    print("SKIPPED the part with mos-notify: no /in/mos-notify")

subprocess.run(["bash", "-c", "source /in/functions; mos_start"], check=True)
check(app("state")[1]["running"], "mos_start starts the service")
# the update from 0.1: its provider, here on a port changed by hand and with only alerts let through
json.dump({"enabled": True, "url": "http://127.0.0.1:8979/mos-apprise/notify", "token": "x", "levels": ["alert"]}, open(OLD, "w"))
save("url", "from-before", {"url": "json://127.0.0.1:8099/before"}, levels=("alert", "normal"), enabled=True)
subprocess.run(["bash", "-c", "source /in/functions; plugin_update"], check=True)
code, st = app("state")
d = [x for x in st["destinations"] if x["name"] == "from-before"][0]
check(st["running"] and not os.path.exists(OLD) and d["levels"] == ["alert"] and d["enabled"],
      "the update takes the old provider away and keeps its level filter: %s" % d["levels"])
subprocess.run(["bash", "-c", "source /in/functions; uninstall"], check=True)
check(os.path.exists("/boot/config/notify/providers/Own.json") and not os.path.exists("/run/mos-apprise"),
      "uninstall removes what is ours and no provider of another")
def serving():
    for p in glob.glob("/proc/[0-9]*/cmdline"):
        try:
            if b"mos-apprise\x00serve" in open(p, "rb").read():
                return True
        except OSError:  # it ended meanwhile
            pass
    return False


check(not serving(), "and stops the service")
print("RESULT", "PASS" if ok else "FAIL")
raise SystemExit(0 if ok else 1)
