# Sends one notification with Apprise and reports what the service answered.
# Reads one JSON object from stdin: {"url", "title", "body", "type"}. The address never
# appears on a command line, where every user of the server could read it.
# Writes one JSON object to stdout: {"ok", "answers", "messages"}. The caller removes secrets.
import json
import logging
import os
import sys
from urllib.parse import urljoin, urlsplit

here = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, os.path.join(here, "site"))

import apprise  # noqa: E402
import requests  # noqa: E402

# Only so that nothing grows without end: the caller removes secrets first and shortens after, so no
# secret is ever cut in half and shown.
LIMIT = 65536

answers = []
messages = []


class Collect(logging.Handler):
    def emit(self, record):
        if len(messages) < 20:
            messages.append(record.getMessage()[:LIMIT])


def origin(url):
    u = urlsplit(url)
    return (u.scheme, (u.hostname or "").lower(), u.port or {"http": 80, "https": 443}.get(u.scheme))


def guard_requests():
    """A redirect to another server would take the message, and often the secret, with it."""
    get_target = requests.Session.get_redirect_target
    send = requests.Session.send

    def get_redirect_target(self, resp):
        target = get_target(self, resp)
        if target is None:
            return None
        new = urljoin(resp.url, target)
        a, b = origin(resp.url), origin(new)
        upgrade = a[0] == "http" and b[0] == "https" and a[1] == b[1] and b[2] == 443
        if a == b or upgrade:
            return target
        messages.append(
            "The service answered with a redirect to another server (%s://%s), which was not followed."
            % (b[0], b[1])
        )
        return None

    def recording_send(self, request, **kwargs):
        resp = send(self, request, **kwargs)
        if len(answers) < 10:
            text = "" if kwargs.get("stream") else resp.text[:LIMIT]
            answers.append({"host": urlsplit(request.url).netloc.rsplit("@", 1)[-1], "status": resp.status_code, "body": text})
        return resp

    requests.Session.get_redirect_target = get_redirect_target
    requests.Session.send = recording_send


def main():
    job = json.load(sys.stdin)
    # a private certificate authority added to the system is honoured
    if os.path.exists("/etc/ssl/certs/ca-certificates.crt"):
        os.environ.setdefault("REQUESTS_CA_BUNDLE", "/etc/ssl/certs/ca-certificates.crt")
    log = logging.getLogger("apprise")
    log.handlers = [Collect()]
    log.setLevel(logging.WARNING)
    log.propagate = False
    guard_requests()
    asset = apprise.AppriseAsset(app_id="MOS", app_desc="MOS", image_url_mask="", image_url_logo="")
    a = apprise.Apprise(asset=asset)
    ok = False
    if not a.add(job["url"]):
        messages.append("Apprise %s does not understand this address." % apprise.__version__)
    elif job.get("check"):
        ok = True
    else:
        ok = bool(a.notify(title=job["title"], body=job["body"], notify_type=job["type"]))
    json.dump({"ok": ok, "answers": answers, "messages": messages}, sys.stdout)


if __name__ == "__main__":
    main()
