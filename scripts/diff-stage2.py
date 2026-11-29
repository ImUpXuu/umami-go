#!/usr/bin/env python3
"""Stage-2 differential harness: table-level comparison of the ingestion path.

Both servers must be running against freshly migrated databases built from the
same migrations (the reference via `prisma migrate deploy`, the Go server via
`umamid -migrate`) and must share the same APP_SECRET, because the session and
visit ids are UUIDv5 hashes of the payload fingerprint.

The harness:
  1. truncates the analytics tables on both sides;
  2. creates one website with a fixed id via the API;
  3. posts an identical, explicitly timestamped persona matrix to /api/send,
     /api/batch and the error endpoint on both sides;
  4. dumps session / website_event / event_data / session_data / session_link /
     revenue / error_issue / error_event and compares them column by column.

Deterministic ids (session_id, visit_id, issue_id, fingerprint) must match
byte-for-byte. Row ids that the reference generates with UUIDv4 (event_id,
event_data_id, revenue_id) are replaced by a stable synthetic key derived from
the row's natural columns, so the comparison stays positional.

Usage:
  scripts/pg.sh start
  python3 scripts/diff-stage2.py
"""

import argparse
import pathlib
import csv
import io
import json
import subprocess
import sys
import time
import urllib.error
import urllib.request

PSQL = ["scripts/pg.sh", "psql"]

REF_DB = "umami_diff_ref"
GO_DB = "umami_diff_go"

WEBSITE_ID = "1e5a0000-0000-4000-8000-00000000ee10"
LINK_ID = "1e5a0000-0000-4000-8000-00000000ee11"
PIXEL_ID = "1e5a0000-0000-4000-8000-00000000ee12"

# Chosen so the visit window, identity claim and historical branches all run.
BASE = 1795824000  # 2026-11-28T00:00:00Z

# The 43-byte 1x1 GIF /p/{slug} answers with (the reference's base64 is unpadded).
PIXEL_GIF = bytes.fromhex(
    "47494638396101000100800000ffffff00000021f90401000000002c"
    "00000000010001000002024401003b")


# The bot gate is live on both sides, so every request carries a real browser UA
# unless the caller overrides it (the bot-gate probe passes curl/8.4.0).
DEFAULT_UA = ("Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 "
              "(KHTML, like Gecko) Chrome/124.0.0.0 Safari/537.36")


class NoRedirect(urllib.request.HTTPRedirectHandler):
    """Keeps 3xx responses instead of chasing them (/q redirects off-host)."""

    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


NO_REDIRECT = urllib.request.build_opener(NoRedirect)


def header(headers, name):
    """Case-insensitive header lookup for the dicts urllib returns."""
    for k, v in headers.items():
        if k.lower() == name.lower():
            return v
    return None


def content_type(headers):
    return header(headers, "content-type")


def get_raw(base, path, headers=None):
    """GET without following redirects; returns (status, bytes, headers)."""
    req = urllib.request.Request(f"{base}{path}", method="GET")
    req.add_header("user-agent", DEFAULT_UA)
    for k, v in (headers or {}).items():
        req.add_header(k, v)
    try:
        resp = NO_REDIRECT.open(req, timeout=20)
        return resp.status, resp.read(), dict(resp.headers)
    except urllib.error.HTTPError as e:
        return e.code, e.read(), dict(e.headers)


def request(base, method, path, body=None, headers=None):
    data = json.dumps(body).encode() if body is not None else None
    req = urllib.request.Request(f"{base}{path}", data=data, method=method)
    req.add_header("content-type", "application/json")
    req.add_header("user-agent", DEFAULT_UA)
    for k, v in (headers or {}).items():
        req.add_header(k, v)
    try:
        with urllib.request.urlopen(req) as resp:
            raw = resp.read()
            try:
                return resp.status, json.loads(raw)
            except Exception:
                return resp.status, raw
    except urllib.error.HTTPError as e:
        raw = e.read()
        try:
            return e.code, json.loads(raw)
        except Exception:
            return e.code, raw


def psql(db, sql):
    out = subprocess.run(PSQL + ["-d", db, "-tAc", sql], capture_output=True, text=True)
    if out.returncode != 0:
        raise SystemExit(f"psql failed on {db}: {out.stderr.strip()}")
    return out.stdout


def ingest(base):
    """Posts the shared persona matrix. Returns the first cache token."""
    tokens = {}

    def send(payload, cache=None, expect=200, label=""):
        headers = {"x-umami-cache": cache} if cache else {}
        status, body = request(base, "POST", "/api/send", payload, headers)
        if status != expect:
            raise SystemExit(f"{base} {label}: expected {expect}, got {status}: {body}")
        return body

    ua_win = DEFAULT_UA
    ua_iphone = ("Mozilla/5.0 (iPhone; CPU iPhone OS 17_4 like Mac OS X) AppleWebKit/605.1.15 "
                 "(KHTML, like Gecko) Version/17.4 Mobile/15E148 Safari/604.1")
    ua_linux = "Mozilla/5.0 (X11; Linux x86_64; rv:125.0) Gecko/20100101 Firefox/125.0"

    def page(ip, ua, url, **extra):
        p = {"website": WEBSITE_ID, "hostname": "diff.test", "url": url, "ip": ip,
             "userAgent": ua, "timestamp": BASE}
        p.update(extra)
        return {"type": "event", "payload": p}

    # 1. pageview with UTM + click ids + referrer (historical timestamp)
    first = send(page("10.0.1.1", ua_win, "/a?utm_source=news&utm_medium=email&gclid=g1&fbclid=f2",
                      title="Page A", referrer="https://www.google.com/search?q=umami",
                      screen="1920x1080", language="en-US"), label="pageview")
    tokens["first"] = first["cache"]

    # 2. second pageview continuing the visit through the cache token
    send(page("10.0.1.1", ua_win, "/b#frag", title="Page B", screen="1920x1080"),
         cache=first["cache"], label="continue")

    # 3. custom event with mixed data types (string, number, bool, date, array,
    #    nested object, revenue + currency)
    send(page("10.0.1.1", ua_win, "/b", name="signup", tag="beta", timestamp=BASE + 60,
              data={"plan": "pro", "seats": 3, "trial": True,
                    "started": "2026-11-28T10:00:00.000Z",
                    "tags": ["a", "b"], "meta": {"source": "ads", "score": 1.5},
                    "revenue": "19.99", "currency": " USD "}), label="custom")

    # 4. identify: claims the anonymous session, then writes session data
    send({"type": "identify", "payload": {
        "website": WEBSITE_ID, "hostname": "diff.test", "url": "/b",
        "ip": "10.0.1.1", "userAgent": ua_win, "timestamp": BASE + 90,
        "id": "user-1", "data": {"email": "a@b.c", "tier": "gold", "visits": 2}}},
        cache=tokens["first"], label="identify")

    # 5. identify from a *different* identity on the same session: the claim must
    #    fail and the request must start a new session
    send({"type": "identify", "payload": {
        "website": WEBSITE_ID, "hostname": "diff.test", "url": "/b",
        "ip": "10.0.1.1", "userAgent": ua_win, "timestamp": BASE + 120,
        "id": "user-2", "data": {"tier": "silver"}}},
        cache=tokens["first"], label="identify-conflict")

    # 6. performance row
    send({"type": "performance", "payload": {
        "website": WEBSITE_ID, "hostname": "diff.test", "url": "/b", "ip": "10.0.1.1",
        "userAgent": ua_win, "timestamp": BASE + 150, "title": "Page B",
        "lcp": 1234.5, "inp": 100, "cls": 0.05, "fcp": 500, "ttfb": 50}},
        label="performance")

    # 7. a different device / persona: new session, no identity
    send(page("10.0.1.2", ua_iphone, "/mobile", title="Mobile", screen="390x844",
              language="es-ES", timestamp=BASE + 200), label="mobile")

    # 8. a bot: swallowed with {beep:"boop"} because DISABLE_BOT_CHECK is not set
    status, body = request(base, "POST", "/api/send",
                           page("10.0.1.3", "curl/8.4.0", "/bot", timestamp=BASE + 210),
                           headers={"user-agent": "curl/8.4.0"})
    if status != 200 or body != {"beep": "boop"}:
        raise SystemExit(f"{base} bot gate: {status} {body}")

    # 9. link + pixel sources (eventType 3 and 4)
    send({"type": "event", "payload": {"link": LINK_ID, "url": "/q/clk",
                                       "ip": "10.0.1.4", "userAgent": ua_linux,
                                       "timestamp": BASE + 300}}, label="link-event")
    send({"type": "event", "payload": {"pixel": PIXEL_ID, "url": "/p/px",
                                       "ip": "10.0.1.5", "userAgent": ua_linux,
                                       "timestamp": BASE + 310}}, label="pixel-event")

    # 10. batch with one bad item
    status, body = request(base, "POST", "/api/batch", [
        page("10.0.1.6", ua_linux, "/batch-1", timestamp=BASE + 400),
        {"type": "event", "payload": {}},
        page("10.0.1.6", ua_linux, "/batch-2", timestamp=BASE + 401),
    ])
    if status != 200 or body["size"] != 3 or body["processed"] != 2 or body["errors"] != 1:
        raise SystemExit(f"{base} batch: {status} {body}")

    # 10b. p/q endpoints: the pixel GIF and the link redirect, with their
    #      synthesised events.
    status, body, hdrs = get_raw(base, "/p/diffpixel-s2")
    if status != 200 or body != PIXEL_GIF:
        raise SystemExit(f"{base} pixel-route: {status} {body!r}")
    if content_type(hdrs) != "image/gif":
        raise SystemExit(f"{base} pixel-route content-type: {content_type(hdrs)}")
    status, _, hdrs = get_raw(base, "/q/difflink-s2")
    if status != 307 or header(hdrs, "location") != "https://diff.test/q":
        raise SystemExit(f"{base} link-route: {status} {header(hdrs, 'location')}")
    status, _, _ = get_raw(base, "/q/nope")
    if status != 404:
        raise SystemExit(f"{base} unknown link slug: {status}")

    # 11. two error occurrences of one issue, one of another
    def err(name, message, url, ts):
        return {"type": "error", "payload": {
            "version": 1, "website": WEBSITE_ID,
            "eventId": "11111111-1111-4111-8111-111111111111" if name == "TypeError"
            else "22222222-2222-4222-8222-222222222222",
            "timestamp": (BASE + ts) * 1000, "name": name, "message": message,
            "stack": "TypeError: boom\n    at checkout (https://diff.test/app.3f2b1c9d.js:10:5)",
            "url": url, "release": "1.0.0", "tags": {"plan": "pro", "token": "secret"}}}
    send(err("TypeError", "Cannot read props", "https://diff.test/checkout?step=2", 500),
         label="error-1")
    send(err("TypeError", "Cannot read props", "https://diff.test/checkout?step=3", 510),
         label="error-2")
    send(err("RangeError", "Invalid array length", "/cart", 520), label="error-3")

    # 12. validation failures (status only; bodies are compared by main()).
    for bad, expect in [
        ({"type": "event", "payload": {"website": WEBSITE_ID, "name": "=cmd()"}}, 400),
        ({"type": "event", "payload": {"website": WEBSITE_ID, "url": "/a", "link": LINK_ID}}, 400),
        ({"type": "bogus", "payload": {}}, 400),
        ({"type": "performance",
          "payload": {"website": WEBSITE_ID, "lcp": -1}}, 400),
        ({"type": "event",
          "payload": {"website": WEBSITE_ID, "data": {"revenue": 1e14, "currency": "USD"}}}, 400),
        ({"type": "event",
          "payload": {"website": WEBSITE_ID, "data": "x"}}, 400),
        ({"type": "event", "payload": {"website": "nope"}}, 400),
        ({"type": "event", "payload": {"website": WEBSITE_ID, "hostname": "not a host"}}, 400),
        ({"type": "event", "payload": {"website": WEBSITE_ID, "timestamp": -1}}, 400),
        ({"type": "event", "payload": {"website": WEBSITE_ID, "timestamp": 1.5}}, 400),
        ({"type": "error", "payload": {"version": 2}}, 400),
    ]:
        status, body = request(base, "POST", "/api/send", bad)
        if status != expect:
            raise SystemExit(f"{base} validation {json.dumps(bad)[:60]}: {status} {body}")

    return tokens


TABLES = {
    # name: (query, synthetic-id columns to normalise)
    # The p/q routes synthesise an event with the wall clock, so their
    # created_at is not comparable across the two servers; it is masked here and
    # the row shape is still compared column by column.
    "session": (
        "select session_id, website_id, browser, os, device, screen, language, country,"
        " region, city, distinct_id,"
        " case when created_at between '2026-11-28 00:00:00+00' and '2026-11-28 00:20:00+00'"
        "  then created_at else null end"
        " from session order by website_id, session_id",
        [],
    ),
    "website_event": (
        "select website_id, session_id, visit_id,"
        " case when created_at between '2026-11-28 00:00:00+00' and '2026-11-28 00:20:00+00'"
        "  then created_at else null end,"
        " url_path, url_query,"
        " utm_source, utm_medium, utm_campaign, utm_content, utm_term, referrer_path,"
        " referrer_query, referrer_domain, page_title, gclid, fbclid, msclkid, ttclid,"
        " li_fat_id, twclid, event_type, event_name, tag, hostname, lcp, inp, cls, fcp, ttfb"
        " from website_event order by website_id, event_type, created_at, url_path,"
        " coalesce(event_name, '')",
        [],
    ),
    "event_data": (
        "select d.website_id, e.event_type, e.url_path, d.data_key, d.string_value,"
        " d.number_value, d.date_value, d.data_type from event_data d"
        " join website_event e on e.event_id = d.website_event_id"
        " order by 1,2,3,4",
        [],
    ),
    "session_data": (
        "select website_id, session_id, data_key, string_value, number_value, date_value,"
        " data_type, distinct_id from session_data order by website_id, session_id, data_key",
        [],
    ),
    "session_link": (
        "select website_id, session_id, distinct_id from session_link order by 1,2,3", []),
    "revenue": (
        "select website_id, session_id, event_name, currency, revenue from revenue"
        " order by 1,2,3", []),
    "error_issue": (
        "select issue_id, website_id, fingerprint, grouping_version, title, status,"
        " resolved_at from error_issue order by website_id, issue_id", []),
    "error_event": (
        "select website_id, event_id, issue_id, session_id, visit_id, created_at, name,"
        " message, stack, frames, tags, handled, url_path, release, environment, browser,"
        " os, device from error_event order by website_id, event_id", []),
}


def dump(db, sql):
    out = subprocess.run(PSQL + ["-d", db, "-tAc",
                                 "copy (%s) to stdout with (format csv)" % sql],
                         capture_output=True, text=True)
    if out.returncode != 0:
        raise SystemExit(f"psql failed on {db}: {out.stderr.strip()}")
    rows = list(csv.reader(io.StringIO(out.stdout)))
    return [r for r in rows if r]


def truncate(db):
    psql(db, "truncate session, website_event, event_data, session_data, session_link,"
             " revenue, error_issue, error_event, error_rate_limit restart identity")


def compare_validation_bodies(ref, go):
    """Field-for-field comparison of the zod error trees."""
    # 11b. validation error *bodies* must match field for field, not only the
    #      status: these are the zod trees the stage-2 brief calls out.
    validation_bodies = [
        {"type": "event", "payload": {"website": WEBSITE_ID, "name": "=cmd()"}},
        {"type": "event", "payload": {"website": WEBSITE_ID, "uрl": 1}},
        {"type": "event", "payload": {"website": WEBSITE_ID}},
        {"type": "event", "payload": {"website": WEBSITE_ID, "link": LINK_ID}},
        {"type": "bogus", "payload": {}},
        {"type": "performance", "payload": {"website": WEBSITE_ID, "lcp": -1}},
        {"type": "performance", "payload": {"website": WEBSITE_ID, "cls": 100.5}},
        {"type": "event",
         "payload": {"website": WEBSITE_ID, "name": "x", "data": {"revenue": 1e14,
                                                                  "currency": "USD"}}},
        {"type": "event", "payload": {"website": WEBSITE_ID, "name": "x", "data": "x"}},
        {"type": "event", "payload": {"website": WEBSITE_ID, "name": "x", "data": [1]}},
        {"type": "event", "payload": {"website": "nope"}},
        {"type": "event", "payload": {"website": WEBSITE_ID, "hostname": "not a host"}},
        {"type": "event", "payload": {"website": WEBSITE_ID, "url": "http://[bad"}},
        {"type": "event", "payload": {"website": WEBSITE_ID, "timestamp": -1}},
        {"type": "event", "payload": {"website": WEBSITE_ID, "timestamp": 1.5}},
        {"type": "event", "payload": {"website": WEBSITE_ID, "timestamp": 2147483648}},
        {"type": "event", "payload": {"website": WEBSITE_ID, "salt": "x" * 101}},
        {"type": "event", "payload": None},
        {"type": "error", "payload": {"version": 2}},
        {"type": "error", "payload": {}},
        {"type": "error", "payload": {"version": 1, "website": WEBSITE_ID,
                                      "eventId": "11111111-1111-4111-8111-111111111111",
                                      "timestamp": 1e12, "name": "", "message": "m",
                                      "url": "u"}},
        "not-an-object",
        [1, 2],
    ]
    for bad in validation_bodies:
        ref_status, ref_body = request(ref, "POST", "/api/send", bad)
        go_status, go_body = request(go, "POST", "/api/send", bad)
        # A 200 here means the payload was valid (e.g. the unknown-key probe); the
        # cache token is volatile (iat), so keep only the stable fields.
        if isinstance(ref_body, dict) and "cache" in ref_body:
            ref_body = {k: v for k, v in ref_body.items() if k != "cache"}
        if isinstance(go_body, dict) and "cache" in go_body:
            go_body = {k: v for k, v in go_body.items() if k != "cache"}
        if ref_status != go_status or ref_body != go_body:
            raise SystemExit(
                f"validation body mismatch for {json.dumps(bad)[:80]}:\n"
                f"  ref {ref_status} {json.dumps(ref_body)}\n"
                f"  go  {go_status} {json.dumps(go_body)}")



def _require_seeded():
    """Fail early with a clear message when the stage-2 fixture is missing."""
    try:
        out = subprocess.run(["scripts/pg.sh", "psql", "-d", REF_DB, "-tAc",
                              "select count(*) from website where website_id = '%s'" % WEBSITE_ID],
                             capture_output=True, text=True, timeout=30)
    except Exception:
        return
    if out.returncode == 0 and out.stdout.strip() == "0":
        raise SystemExit(
            "the diff databases have no stage-2 fixture; run scripts/diff-stage2.py first "
            "(or pass --rebuild here, which wipes and reseeds both databases)")

def _rebuild_databases(parser_args):
    """Rebuild both diff databases before the run (unless --skip-rebuild).

    Stage 6 showed that a full API/e2e run against these databases leaves rows
    behind that the harness's own truncation does not clear; those rows surface
    as diff noise. Rebuilding from the migrations is the only reliable reset.
    """
    if not getattr(parser_args, "rebuild", False):
        _require_seeded()
        return
    here = pathlib.Path(__file__).resolve().parent
    subprocess.run([str(here / "rebuild-diff-dbs.sh")], check=True)

def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--ref", default="http://127.0.0.1:3111")
    parser.add_argument("--go", default="http://127.0.0.1:3200")
    parser.add_argument("--rebuild", action="store_true", default=True,
                        help="rebuild both diff databases from the migrations first (default for stage 2)")
    args = parser.parse_args()
    _rebuild_databases(args)

    for db in (REF_DB, GO_DB):
        truncate(db)
        # The fixed-id entities are recreated by every run.
        psql(db, "delete from website where website_id = '%s';"
                 " delete from link where link_id = '%s';"
                 " delete from pixel where pixel_id = '%s';"
                 % (WEBSITE_ID, LINK_ID, PIXEL_ID))

    # Fixed-id website plus link/pixel so both sides exercise the same rows.
    for base in (args.ref, args.go):
        status, body = request(base, "POST", "/api/auth/login",
                               {"username": "admin", "password": "umami"})
        if status != 200:
            raise SystemExit(f"login failed for {base}: {status} {body}")
        token = {"authorization": "Bearer " + body["token"]}
        for path, payload in [
            ("/api/websites", {"id": WEBSITE_ID, "name": "Diff S2", "domain": "diff.test"}),
            ("/api/links", {"id": LINK_ID, "name": "Diff Link", "url": "https://diff.test/q",
                            "slug": "difflink-s2"}),
            ("/api/pixels", {"id": PIXEL_ID, "name": "Diff Pixel", "slug": "diffpixel-s2"}),
        ]:
            status, body = request(base, "POST", path, payload, token)
            if status != 200:
                raise SystemExit(f"{base} {path}: {status} {body}")

    ingest(args.ref)
    ingest(args.go)
    compare_validation_bodies(args.ref, args.go)
    time.sleep(0.5)

    failures = 0
    for name, (sql, _) in TABLES.items():
        ref_rows = dump(REF_DB, sql)
        go_rows = dump(GO_DB, sql)
        if ref_rows == go_rows:
            print(f"ok   {name}: {len(ref_rows)} rows")
            continue
        failures += 1
        print(f"DIFF {name}: ref {len(ref_rows)} rows, go {len(go_rows)} rows")
        for i in range(max(len(ref_rows), len(go_rows))):
            a = ref_rows[i] if i < len(ref_rows) else None
            b = go_rows[i] if i < len(go_rows) else None
            if a != b:
                print(f"  row {i}:")
                print(f"    ref: {a}")
                print(f"    go : {b}")
                break

    print()
    print(f"{len(TABLES)} tables compared, {failures} differences")
    return 1 if failures else 0


if __name__ == "__main__":
    sys.exit(main())
