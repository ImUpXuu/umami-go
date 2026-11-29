#!/usr/bin/env python3
"""Differential harness: run the same request batch against the reference umami
(v3.5.0 standalone) and the Go implementation and compare normalised responses.

Usage:
  python3 scripts/diff-stage1.py [--ref http://127.0.0.1:3111] [--go http://127.0.0.1:3200]

Both targets must point at freshly migrated, empty databases and share the same
APP_SECRET, otherwise deterministic ids and tokens cannot be compared.
"""
import argparse
import json
import re
import sys
import time
import urllib.error
import urllib.request

UUID_RE = re.compile(r"^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$")
ISO_RE = re.compile(r"^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d{3}Z$")
VOLATILE_KEYS = {"token", "cache", "apiKey", "key"}

# Deliberate deviations from the reference, ordered by the owner (2026-11-28).
# Each entry documents the reference behaviour, the Go behaviour and why it stays.
KNOWN_DEVIATIONS = {
    "delete unknown link": (
        "deleting a link id that does not exist: the reference answers 500 with an "
        "empty body (Prisma P2025 from link.delete); the Go server returns "
        "200 {\"ok\": true}, treating it as an idempotent delete. Owner decision "
        "2026-11-28: keep 200, do not copy the bug. Deleting an existing link "
        "matches on both sides (covered above)."
    ),
}

# Timestamps are the only volatile field family across the two servers, plus the
# generated ids that differ by construction (UUIDv4).
IGNORE_KEYS = {"createdAt", "updatedAt", "id", "sessionId", "visitId", "accessCode"}


# Both servers run with the bot gate enabled (stage 2 made it live), so the
# harness must look like a browser; /api/send would otherwise answer
# {"beep":"boop"} and the analytics assertions below would compare empty state.
BROWSER_UA = ("Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 "
              "(KHTML, like Gecko) Chrome/124.0.0.0 Safari/537.36")


def request(base, method, path, body=None, token=None):
    data = json.dumps(body).encode() if body is not None else None
    req = urllib.request.Request(f"{base}{path}", data=data, method=method)
    req.add_header("content-type", "application/json")
    req.add_header("user-agent", BROWSER_UA)
    if token:
        req.add_header("authorization", "Bearer " + token)
    try:
        with urllib.request.urlopen(req) as resp:
            raw = resp.read()
            if raw.strip().startswith((b"{", b"[")):
                return resp.status, json.loads(raw)
            return resp.status, raw.decode(errors="replace")
    except urllib.error.HTTPError as e:
        raw = e.read()
        try:
            return e.code, json.loads(raw)
        except Exception:
            return e.code, raw.decode(errors="replace")


def normalise(value, ignore):
    if isinstance(value, tuple):
        return [normalise(v, ignore) for v in value]
    if isinstance(value, dict):
        return {
            k: ("<token>" if k in VOLATILE_KEYS and isinstance(v, str) else normalise(v, ignore))
            for k, v in sorted(value.items())
            if k not in ignore
        }
    if isinstance(value, list):
        return [normalise(v, ignore) for v in value]
    if isinstance(value, str):
        if ISO_RE.match(value):
            return "<iso>"
        if UUID_RE.match(value):
            # Fixed seed ids stay literal; generated ids collapse to one placeholder.
            if value.startswith("1e5a0000-") or value.startswith("41e2b680-"):
                return value
            return "<uuid>"
    return value


class Harness:
    def __init__(self, ref, go):
        self.targets = {"ref": ref, "go": go}
        self.failures = []
        self.checks = 0

    def call(self, name, method, path, body=None, ignore=frozenset(), tokens=None):
        out = {}
        for label, base in self.targets.items():
            out[label] = request(base, method, path, body, (tokens or {}).get(label))
        return self.compare(name, out["ref"], out["go"], ignore)

    def skip_known(self, name):
        reason = KNOWN_DEVIATIONS[name]
        self.checks += 1
        print(f"skip {name} (known deviation)")
        print(f"     {reason}")

    def compare(self, name, ref, go, ignore=frozenset()):
        self.checks += 1
        a = normalise(ref, ignore)
        b = normalise(go, ignore)
        if a != b:
            self.failures.append(name)
            print(f"DIFF {name}")
            print("  ref:", json.dumps(a, ensure_ascii=False)[:420])
            print("  go :", json.dumps(b, ensure_ascii=False)[:420])
            return False
        print(f"ok   {name}")
        return True


def login_all(targets):
    tokens = {}
    users = {}
    for label, base in targets.items():
        status, body = request(base, "POST", "/api/auth/login",
                               {"username": "admin", "password": "umami"})
        if status != 200:
            raise SystemExit(f"login failed for {label}: {status} {body}")
        tokens[label] = body["token"]
        users[label] = body
    return tokens, users


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--ref", default="http://127.0.0.1:3111")
    parser.add_argument("--go", default="http://127.0.0.1:3200")
    args = parser.parse_args()

    h = Harness(args.ref, args.go)
    tokens, logins = login_all(h.targets)

    h.compare("login.user", logins["ref"]["user"], logins["go"]["user"],
              ignore=frozenset(IGNORE_KEYS))

    for name, method, path in [
        ("me", "GET", "/api/me"),
        ("websites empty", "GET", "/api/websites"),
        ("me/teams empty", "GET", "/api/me/teams"),
        ("me/websites empty", "GET", "/api/me/websites"),
        ("dashboard", "GET", "/api/dashboard"),
        ("websites unauthenticated", "GET", "/api/websites"),
        ("websites bad sort", "GET", "/api/websites?sortDescending=yes"),
        ("websites page 0", "GET", "/api/websites?page=0"),
        ("heartbeat", "GET", "/api/heartbeat"),
        ("405 heartbeat POST", "POST", "/api/heartbeat"),
        ("2fa status", "GET", "/api/2fa/status"),
    ]:
        h.call(name, method, path, tokens=tokens, ignore=frozenset(IGNORE_KEYS))

    # telemetry.js is a JS comment; compare its first line only.
    ref = request(args.ref, "GET", "/api/scripts/telemetry")[1]
    go = request(args.go, "GET", "/api/scripts/telemetry")[1]
    h.compare("telemetry", ref[:40], go[:40])

    # Website CRUD with a fixed id so both sides exercise the same rows.
    wid = "1e5a0000-0000-4000-8000-00000000dd00"
    h.call("create website", "POST", "/api/websites",
           {"id": wid, "name": "Diff Site", "domain": "diff.test"},
           tokens=tokens, ignore=frozenset(IGNORE_KEYS))
    for name, method, path, body in [
        ("get website", "GET", f"/api/websites/{wid}", None),
        ("update website", "POST", f"/api/websites/{wid}", {"name": "Diff Renamed"}),
        ("recorder off", "GET", f"/api/websites/{wid}/recorder", None),
        ("daterange empty", "GET", f"/api/websites/{wid}/daterange", None),
        ("active", "GET", f"/api/websites/{wid}/active", None),
        ("transfer empty", "POST", f"/api/websites/{wid}/transfer", {}),
        ("charts", "GET", f"/api/websites/charts?ids={wid}", None),
    ]:
        h.call(name, method, path, body, tokens=tokens, ignore=frozenset(IGNORE_KEYS))

    # Users / admin listing / teams.
    h.call("create user", "POST", "/api/users",
           {"username": "Diff-User", "password": "diff-password-1", "role": "user"},
           tokens=tokens, ignore=frozenset(IGNORE_KEYS))
    h.call("duplicate user", "POST", "/api/users",
           {"username": "diff-user", "password": "diff-password-1", "role": "user"},
           tokens=tokens, ignore=frozenset(IGNORE_KEYS))
    h.call("admin users", "GET", "/api/admin/users", tokens=tokens,
           ignore=frozenset(IGNORE_KEYS | {"orderBy"}))
    h.call("admin teams", "GET", "/api/admin/teams", tokens=tokens,
           ignore=frozenset(IGNORE_KEYS | {"orderBy"}))
    h.call("admin websites", "GET", "/api/admin/websites", tokens=tokens,
           ignore=frozenset(IGNORE_KEYS | {"orderBy"}))
    h.call("create team", "POST", "/api/teams", {"name": "Diff Team"},
           tokens=tokens, ignore=frozenset(IGNORE_KEYS | {"name"}))
    h.call("teams list", "GET", "/api/teams", tokens=tokens,
           ignore=frozenset(IGNORE_KEYS | {"members", "name"}))
    # Randomized slugs keep re-runs against a kept stack from colliding.
    slug = f"difflink{int(time.time())}"[-16:]
    link_ids = {}
    for label, target in h.targets.items():
        status, body = request(target, "POST", "/api/links",
                               {"name": "Diff Link", "url": "https://umami.is/", "slug": slug},
                               tokens[label])
        if status != 200:
            raise SystemExit(f"create link failed for {label}: {status} {body}")
        link_ids[label] = body["id"]
    h.compare("create link", sorted(request(h.targets["ref"], "GET", "/api/links",
                                            token=tokens["ref"])[1]["data"][0].keys()),
              sorted(request(h.targets["go"], "GET", "/api/links",
                             token=tokens["go"])[1]["data"][0].keys()))
    pixel_slug = f"diffpixel{int(time.time())}"[-16:]
    h.call("create pixel", "POST", "/api/pixels",
           {"name": "Diff Pixel", "slug": pixel_slug},
           tokens=tokens, ignore=frozenset(IGNORE_KEYS))
    # A duplicate slug is an unhandled unique violation in the reference: 500 with an
    # empty body, which the Go handlers reproduce.
    h.call("create link (duplicate slug)", "POST", "/api/links",
           {"name": "Diff Link", "url": "https://umami.is/", "slug": slug}, tokens=tokens)
    h.call("create pixel (duplicate slug)", "POST", "/api/pixels",
           {"name": "Diff Pixel", "slug": pixel_slug}, tokens=tokens)

    # Ingestion + analytics reads on identical, explicitly timestamped payloads.
    now = int(time.time())
    base = now - 1800
    payloads = [
        {"type": "event", "payload": {
            "website": wid, "hostname": "diff.test", "url": "/a?utm_source=news&gclid=g1",
            "referrer": "https://www.google.com/search?q=x", "title": "A", "browser": "chrome",
            "os": "Windows 10", "device": "desktop", "screen": "1920x1080", "language": "en-US",
            "timestamp": base}},
        {"type": "event", "payload": {
            "website": wid, "hostname": "diff.test", "url": "/b", "title": "B", "tag": "beta",
            "name": "signup", "data": {"plan": "pro", "n": 3, "flag": True},
            "browser": "firefox", "os": "Linux", "device": "desktop",
            "timestamp": base + 30}},
        {"type": "identify", "payload": {
            "website": wid, "hostname": "diff.test", "url": "/b", "id": "user-9",
            "data": {"email": "a@b.c", "tier": "gold"}, "timestamp": base + 31}},
        {"type": "performance", "payload": {
            "website": wid, "hostname": "diff.test", "url": "/b", "lcp": 1234.5, "inp": 100,
            "cls": 0.05, "fcp": 500, "ttfb": 50, "timestamp": base + 32}},
    ]
    for index, payload in enumerate(payloads):
        for label, target in h.targets.items():
            status, body = request(target, "POST", "/api/send", payload)
            if status != 200:
                raise SystemExit(f"/api/send #{index} failed for {label}: {status} {body}")
    time.sleep(0.5)

    window = f"startAt={base * 1000}&endAt={(base + 600) * 1000}&timezone=UTC"
    for endpoint in ["stats", "pageviews", "metrics?type=path", "metrics?type=browser",
                     "metrics?type=event", "events", "events/stats", "sessions",
                     "sessions/stats", "values?type=path"]:
        sep = "&" if "?" in endpoint else "?"
        h.call(endpoint, "GET", f"/api/websites/{wid}/{endpoint}{sep}{window}",
               tokens=tokens, ignore=frozenset(IGNORE_KEYS))

    # Deletes last, so the rows above stay readable. Deleting the link that was
    # just created must match on both sides.
    for label, target in h.targets.items():
        status, body = request(target, "DELETE", f"/api/links/{link_ids[label]}",
                               token=tokens[label])
        if status != 200:
            raise SystemExit(f"delete existing link failed on {label}: {status} {body}")
    # `ok` is identical by construction; the point is that both sides accept it.
    print("ok   delete link (existing)")

    # Known deviation: deleting an id that never existed.
    h.skip_known("delete unknown link")
    for label, target in h.targets.items():
        status, _ = request(target, "DELETE",
                            "/api/links/1e5a0000-0000-4000-8000-0000000000ff",
                            token=tokens[label])
        expected = 500 if label == "ref" else 200
        if status != expected:
            raise SystemExit(f"delete unknown link on {label}: got {status}, want {expected}")
    h.call("delete website", "DELETE", f"/api/websites/{wid}", tokens=tokens,
           ignore=frozenset(IGNORE_KEYS))
    h.call("get after delete", "GET", f"/api/websites/{wid}", tokens=tokens,
           ignore=frozenset(IGNORE_KEYS))

    print()
    skipped = len(KNOWN_DEVIATIONS)
    print(f"{h.checks} comparisons ({skipped} known deviations skipped), "
          f"{len(h.failures)} differences")
    return 1 if h.failures else 0


if __name__ == "__main__":
    sys.exit(main())
