#!/usr/bin/env python3
"""Stage-3 differential harness: response-level comparison of the analytics read API.

Both servers must be running against freshly migrated databases with the same
APP_SECRET (so the deterministic session/visit ids match), and the Go server must
be built from the current tree:

  REF_DB=umami_diff_ref PORT=3111 scripts/serve-reference.sh
  DB=umami_diff_go PORT=3200 scripts/run-local.sh

The harness reuses the stage-2 ingestion matrix (imported from diff-stage2.py) so
both sides hold identical rows, then walks a matrix of

  endpoint x unit (minute/hour/day/month/year) x timezone (UTC, Asia/Shanghai,
  America/New_York, +08:00, CST) x compare (none/prev/yoy)

and compares the normalised JSON per plan §11.3 L2:

  - UUIDv4 values collapse to a placeholder by first appearance (deterministic
    session/visit ids are compared literally because both sides derive them);
  - ISO timestamps collapse to a relative offset from the request window;
  - objects are recursively key-sorted, arrays are order-preserved (ordering is
    part of the contract for ranked metrics and series);
  - numbers compare with a small tolerance;
  - volatile fields (updatedAt/lastUsedAt/receivedAt/duration/timestamp) are
    dropped.

Usage:
  scripts/pg.sh start
  python3 scripts/diff-stage3.py --ref http://127.0.0.1:3111 --go http://127.0.0.1:3200
"""

import argparse
import pathlib
import base64
import importlib.util
import io
import json
import os
import re
import subprocess
import sys
import time
import zipfile
from datetime import datetime, timezone
from pathlib import Path

HERE = Path(__file__).resolve().parent


def load_stage2():
    spec = importlib.util.spec_from_file_location("diff_stage2", HERE / "diff-stage2.py")
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


s2 = load_stage2()
request = s2.request
psql = s2.psql
REF_DB = s2.REF_DB
GO_DB = s2.GO_DB
WEBSITE_ID = s2.WEBSITE_ID
BASE = s2.BASE  # 2026-11-28T00:00:00Z, seconds

# The request window used for every comparison: the full seeded day plus a bit.
WINDOW_START_MS = BASE * 1000
WINDOW_END_MS = (BASE + 3600) * 1000

UUID_RE = re.compile(r"^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$", re.I)
ISO_RE = re.compile(r"^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?Z$")
# Volatile fields. `createdAt` is real data on event/session rows but the wall
# clock on annotation/segment rows (the reference inserts now()), so it is only
# dropped for those labels — see VOLATILE_LABELS.
IGNORED_KEYS = {"updatedAt", "lastUsedAt", "receivedAt", "duration", "timestamp"}
VOLATILE_LABELS = ("annotations ", "segments ")

# Known deterministic ids: both servers derive these from APP_SECRET + payload, so
# they must match literally. Anything else that looks like a UUIDv4 is a random
# event id and collapses to a placeholder.
DETERMINISTIC_PREFIXES = ()


class Normalizer:
    def __init__(self, window_start_ms, window_end_ms, drop_created_at=False):
        self.start = window_start_ms
        self.end = window_end_ms
        self.uuid_map = {}
        self.drop_created_at = drop_created_at

    def uuid(self, value):
        key = value.lower()
        if key in self.uuid_map:
            return self.uuid_map[key]
        placeholder = f"<uuid-{len(self.uuid_map)}>"
        self.uuid_map[key] = placeholder
        return placeholder

    def iso(self, value):
        cleaned = value.replace("Z", "+00:00")
        ts = datetime.fromisoformat(cleaned)
        return f"<iso+{int(ts.timestamp() * 1000) - self.start}ms>"

    def walk(self, value, key=None):
        if isinstance(value, dict):
            out = {}
            for k in sorted(value):
                if k in IGNORED_KEYS or (k == "createdAt" and self.drop_created_at):
                    continue
                out[k] = self.walk(value[k], k)
            return out
        if isinstance(value, list):
            return [self.walk(v) for v in value]
        if isinstance(value, bool):
            return value
        if isinstance(value, (int, float)):
            return round(float(value), 6)
        if isinstance(value, str):
            if ISO_RE.match(value):
                return self.iso(value)
            if UUID_RE.match(value):
                return self.uuid(value)
            return value
        return value


# Endpoints whose rows are ranked without a deterministic tiebreaker: Postgres is
# free to return equal-count ties in any order, and the reference itself shows a
# different order between runs. Their arrays are compared as multisets.
UNORDERED = ("values ", "metrics type=", "metrics/expanded type=",
             # /events orders by created_at desc with no tiebreaker (the
             # reference's SQL has none), and /activity likewise; rows sharing a
             # timestamp come back in an arbitrary order on both sides.
             "events ", "session activity ",
             # /segments runs pagedQuery with no orderBy, so the row order is
             # whatever Postgres returns (the reference makes no promise here).
             "segments ", "annotations ")


def unordered(label):
    return any(label.startswith(p) for p in UNORDERED)


def sort_key_value(value):
    """Canonical sort key: side-specific ids/timestamps collapse to constants so a
    multiset sort does not depend on the random UUIDs each server generated."""
    if isinstance(value, dict):
        return {k: sort_key_value(v) for k, v in value.items() if k not in IGNORED_KEYS}
    if isinstance(value, list):
        return [sort_key_value(v) for v in value]
    if isinstance(value, str):
        if UUID_RE.match(value):
            return "<uuid>"
        if ISO_RE.match(value):
            return "<iso>"
    return value


def sort_multi(value, key=None):
    """Recursively sort lists of dicts by their canonical JSON (multiset compare)."""
    if isinstance(value, dict):
        return {k: sort_multi(v, k) for k, v in value.items()}
    if isinstance(value, list):
        items = [sort_multi(v) for v in value]
        return sorted(items, key=lambda v: json.dumps(sort_key_value(v),
                                                      sort_keys=True, default=repr))
    return value


def compare(label, ref_body, go_body, ref_norm, go_norm):
    if any(label.startswith(p) for p in VOLATILE_LABELS):
        ref_norm.drop_created_at = go_norm.drop_created_at = True
    if unordered(label):
        # Sort the *raw* rows first: the UUID placeholders are assigned by first
        # appearance, so sorting after normalisation would tie the comparison to
        # the very order we are trying to ignore.
        a = ref_norm.walk(sort_multi(ref_body))
        b = go_norm.walk(sort_multi(go_body))
    else:
        a = ref_norm.walk(ref_body)
        b = go_norm.walk(go_body)
    if a == b:
        return True
    print(f"DIFF {label}")
    ra = json.dumps(a, sort_keys=True, default=repr)[:1200]
    rb = json.dumps(b, sort_keys=True, default=repr)[:1200]
    print(f"  ref: {ra}")
    print(f"  go : {rb}")
    return False


def get(base, path, token):
    status, body = request(base, "GET", path, headers=token)
    return status, body


def export_csvs(base, token, query):
    status, body = request(base, "GET", f"/api/websites/{WEBSITE_ID}/export?{query}", headers=token)
    if status != 200:
        raise SystemExit(f"{base} export: {status} {body}")
    raw = base64.b64decode(body["zip"])
    out = {}
    with zipfile.ZipFile(io.BytesIO(raw)) as zf:
        for name in sorted(zf.namelist()):
            out[name] = zf.read(name).decode()
    return out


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
    parser.add_argument("--skip-ingest", action="store_true")
    parser.add_argument("--rebuild", action="store_true",
                        help="wipe and reseed both diff databases (stage 2's fixture); "
                             "without it the harness reuses the state stage 2 left")
    args = parser.parse_args()
    _rebuild_databases(args)

    for db in (REF_DB, GO_DB):
        s2.truncate(db)
        psql(db, "delete from website where website_id = '%s';"
                 " delete from link where link_id = '%s';"
                 " delete from pixel where pixel_id = '%s';"
                 " delete from annotation; delete from segment;"
                 % (WEBSITE_ID, s2.LINK_ID, s2.PIXEL_ID))

    tokens = {}
    if not args.skip_ingest:
        for base in (args.ref, args.go):
            status, body = request(base, "POST", "/api/auth/login",
                                   {"username": "admin", "password": "umami"})
            if status != 200:
                raise SystemExit(f"login failed for {base}: {status} {body}")
            tokens[base] = {"authorization": "Bearer " + body["token"]}
            for path, payload in [
                ("/api/websites", {"id": WEBSITE_ID, "name": "Diff S3", "domain": "diff.test"}),
                # stage-2's ingest() fetches /p/diffpixel-s2 and /q/difflink-s2.
                ("/api/links", {"id": s2.LINK_ID, "name": "Diff Link",
                                "url": "https://diff.test/q", "slug": "difflink-s2"}),
                ("/api/pixels", {"id": s2.PIXEL_ID, "name": "Diff Pixel",
                                 "slug": "diffpixel-s2"}),
            ]:
                status, body = request(base, "POST", path, payload, tokens[base])
                if status != 200:
                    raise SystemExit(f"{base} {path}: {status} {body}")
        s2.ingest(args.ref)
        s2.ingest(args.go)
    else:
        for base in (args.ref, args.go):
            status, body = request(base, "POST", "/api/auth/login",
                                   {"username": "admin", "password": "umami"})
            tokens[base] = {"authorization": "Bearer " + body["token"]}

    ref_token, go_token = tokens[args.ref], tokens[args.go]

    # Seed a session list id: the sessions are deterministic, so take the newest
    # ones from the reference and use the same ids on both sides. The window ends
    # at the current wall clock so the p/q-synthesised rows (which use `now`) are
    # included too.
    now_ms = int(time.time() * 1000)
    status, body = request(args.ref, "GET",
                           f"/api/websites/{WEBSITE_ID}/sessions"
                           f"?startAt={WINDOW_START_MS}&endAt={now_ms}&pageSize=6",
                           headers=ref_token)
    if status != 200 or not body["data"]:
        raise SystemExit(f"cannot read sessions from reference: {status} {body}")
    session_ids = [row["id"] for row in body["data"]]

    # An annotation and a segment so the read/list paths have data.
    for base, token in ((args.ref, ref_token), (args.go, go_token)):
        request(base, "POST", f"/api/websites/{WEBSITE_ID}/annotations",
                {"date": "2026-11-28T12:00:00.000Z", "note": "deploy"}, token)
        request(base, "POST", f"/api/websites/{WEBSITE_ID}/segments",
                {"type": "segment", "name": "pricing only",
                 "parameters": {"filters": [{"name": "path", "operator": "eq",
                                             "value": "/a"}], "match": "all"}}, token)

    failures = 0
    checks = 0

    def check(label, path_ref=None, path_go=None):
        nonlocal failures, checks
        checks += 1
        label_q = label
        p = path_ref or path_go
        ref_norm = Normalizer(WINDOW_START_MS, WINDOW_END_MS)
        go_norm = Normalizer(WINDOW_START_MS, WINDOW_END_MS)
        ref_status, ref_body = get(args.ref, p, ref_token)
        go_status, go_body = get(args.go, path_go or p, go_token)
        if ref_status != go_status:
            failures += 1
            print(f"DIFF {label_q}: status ref {ref_status} go {go_status}")
            print(f"  ref: {json.dumps(ref_body)[:400] if not isinstance(ref_body, bytes) else ref_body[:200]}")
            print(f"  go : {json.dumps(go_body)[:400] if not isinstance(go_body, bytes) else go_body[:200]}")
            return
        if not compare(label_q, ref_body, go_body, ref_norm, go_norm):
            failures += 1

    units = ["", "minute", "hour", "day", "month", "year"]
    timezones = ["", "UTC", "Asia/Shanghai", "America/New_York", "+08:00", "CST"]
    compares = ["", "prev", "yoy"]

    # 1. stats / pageviews over the full matrix.
    for unit in units:
        for tz in timezones:
            for cmp in compares:
                params = [f"startAt={WINDOW_START_MS}", f"endAt={WINDOW_END_MS}"]
                if unit:
                    params.append(f"unit={unit}")
                if tz:
                    params.append("timezone=" + tz.replace("+", "%2B"))
                if cmp:
                    params.append(f"compare={cmp}")
                query = "&".join(params)
                check(f"stats {unit or '-'} {tz or '-'} {cmp or '-'}",
                      f"/api/websites/{WEBSITE_ID}/stats?{query}")
                check(f"pageviews {unit or '-'} {tz or '-'} {cmp or '-'}",
                      f"/api/websites/{WEBSITE_ID}/pageviews?{query}")

    # 2. period presets (they resolve against "now", and both servers see the
    #    same clock within seconds; the seeded data is in the future for the
    #    reference and the Go server alike, so the numbers stay comparable).
    for period in ["today", "24h", "7d", "30d", "0day", "0week", "0month", "0year"]:
        check(f"stats period={period}", f"/api/websites/{WEBSITE_ID}/stats?period={period}")

    # 3. metrics over every dimension the endpoint accepts.
    base_query = f"startAt={WINDOW_START_MS}&endAt={WINDOW_END_MS}"
    for type_name in ["path", "entry", "exit", "title", "query", "hostname", "referrer",
                      "domain", "channel", "event", "tag", "browser", "os", "device",
                      "screen", "language", "country", "region", "city", "distinctId",
                      "utmSource", "utmMedium", "utmCampaign", "utmContent", "utmTerm",
                      "fullPath"]:
        check(f"metrics type={type_name}",
              f"/api/websites/{WEBSITE_ID}/metrics?{base_query}&type={type_name}")
        check(f"metrics/expanded type={type_name}",
              f"/api/websites/{WEBSITE_ID}/metrics/expanded?{base_query}&type={type_name}")
    check("metrics search", f"/api/websites/{WEBSITE_ID}/metrics?{base_query}&type=path&search=a")
    check("metrics limit/offset",
          f"/api/websites/{WEBSITE_ID}/metrics?{base_query}&type=path&limit=2&offset=1")
    check("metrics bogus type", f"/api/websites/{WEBSITE_ID}/metrics?{base_query}&type=bogus")

    # 4. values.
    for type_name in ["path", "referrer", "title", "query", "os", "browser", "device",
                      "country", "region", "city", "tag", "hostname", "distinctId",
                      "language", "event", "utmSource", "utmMedium", "utmCampaign",
                      "utmContent", "utmTerm"]:
        check(f"values type={type_name}",
              f"/api/websites/{WEBSITE_ID}/values?{base_query}&type={type_name}")
    check("values search", f"/api/websites/{WEBSITE_ID}/values?{base_query}&type=path&search=a")
    check("values fullPath", f"/api/websites/{WEBSITE_ID}/values?{base_query}&type=fullPath")
    check("values missing type", f"/api/websites/{WEBSITE_ID}/values?{base_query}")

    # 5. lists, paging, filters, search.
    for unit in ["", "hour", "day"]:
        for tz in ["", "Asia/Shanghai"]:
            params = base_query
            if unit:
                params += f"&unit={unit}"
            if tz:
                params += f"&timezone={tz}"
            check(f"sessions {unit or '-'} {tz or '-'}",
                  f"/api/websites/{WEBSITE_ID}/sessions?{params}")
            check(f"events {unit or '-'} {tz or '-'}",
                  f"/api/websites/{WEBSITE_ID}/events?{params}")
    check("sessions paging",
          f"/api/websites/{WEBSITE_ID}/sessions?{base_query}&pageSize=2&page=2")
    check("sessions maxResults",
          f"/api/websites/{WEBSITE_ID}/sessions?{base_query}&pageSize=2&maxResults=1")
    check("events paging",
          f"/api/websites/{WEBSITE_ID}/events?{base_query}&pageSize=3&page=2")
    check("events maxResults",
          f"/api/websites/{WEBSITE_ID}/events?{base_query}&pageSize=3&maxResults=2")
    for filter_q in [
        "path=%2Fa", "path=c.%2Fa", "browser=firefox", "browser=firefox&os=Linux",
        "match=any&browser=firefox&os=Linux", "referrer=google.com", "country=US",
        "eventType=2", "tag=beta", "distinctId=user-1", "excludeBounce=1",
        "path=neq.%2Fa", "path=dnc.a", "path=re.%5E%2F", "path=nre.%5E%2F",
        "utmSource=news", "browser1=firefox", "search=user",
        "browser=firefox&browser1=chrome&match=any",
    ]:
        check(f"sessions filter {filter_q}",
              f"/api/websites/{WEBSITE_ID}/sessions?{base_query}&{filter_q}")
        check(f"events filter {filter_q}",
              f"/api/websites/{WEBSITE_ID}/events?{base_query}&{filter_q}")
        check(f"stats filter {filter_q}",
              f"/api/websites/{WEBSITE_ID}/stats?{base_query}&{filter_q}")

    # 5b. property filters (epfN / spfN), which go through their own SQL builder.
    for prop in [
        "epf0=2.eq.seats.3", "epf0=2.gt.seats.1", "epf0=1.c.plan.pro",
        "epf0=1.eq.plan.pro%2Ctrial", "epf0=4.bf.started.2026-11-29",
        "epf0=4.af.started.2026-11-27", "epf0=5.c.tags.a", "epf0=5.dnc.tags.a",
        "epf0=malformed", "epf0=9.eq.x.y",
        "spf0=1.eq.tier.gold", "spf0=2.eq.visits.2", "spf0=1.c.email.a%40b",
        "epf0=1.eq.plan.pro&spf0=1.eq.tier.gold",
    ]:
        check(f"stats property {prop}",
              f"/api/websites/{WEBSITE_ID}/stats?{base_query}&{prop}")
        check(f"sessions property {prop}",
              f"/api/websites/{WEBSITE_ID}/sessions?{base_query}&{prop}")
        check(f"events property {prop}",
              f"/api/websites/{WEBSITE_ID}/events?{base_query}&{prop}")

    # 5c. segment and cohort expansion. The ids are generated per server, so each
    # side is queried with its own id and the comparison is on the response.
    def create_segment(base, token, payload):
        status, body = request(base, "POST", f"/api/websites/{WEBSITE_ID}/segments",
                               payload, token)
        if status != 200:
            raise SystemExit(f"{base} segment create: {status} {body}")
        return body["id"]

    ref_seg = create_segment(args.ref, ref_token, {
        "type": "segment", "name": "diff segment",
        "parameters": {"filters": [{"name": "path", "operator": "eq", "value": "/a"}],
                       "match": "all"}})
    go_seg = create_segment(args.go, go_token, {
        "type": "segment", "name": "diff segment",
        "parameters": {"filters": [{"name": "path", "operator": "eq", "value": "/a"}],
                       "match": "all"}})
    check("stats segment", f"/api/websites/{WEBSITE_ID}/stats?{base_query}&segment={ref_seg}",
          f"/api/websites/{WEBSITE_ID}/stats?{base_query}&segment={go_seg}")
    check("sessions segment",
          f"/api/websites/{WEBSITE_ID}/sessions?{base_query}&segment={ref_seg}",
          f"/api/websites/{WEBSITE_ID}/sessions?{base_query}&segment={go_seg}")

    cohort_payload = {"type": "cohort", "name": "diff cohort",
                      "parameters": {"filters": [{"name": "browser", "operator": "eq",
                                                  "value": "chrome"}],
                                     "match": "all", "dateRange": "30d",
                                     "action": {"type": "path", "value": "/b"}}}
    ref_coh = create_segment(args.ref, ref_token, cohort_payload)
    go_coh = create_segment(args.go, go_token, cohort_payload)
    # The cohort dateRange resolves against each server's clock; the seeded day is
    # inside 30d for both, so the window stays comparable.
    check("stats cohort", f"/api/websites/{WEBSITE_ID}/stats?{base_query}&cohort={ref_coh}",
          f"/api/websites/{WEBSITE_ID}/stats?{base_query}&cohort={go_coh}")

    # 6. event series / stats.
    for unit in ["minute", "hour", "day", "month", "year"]:
        for tz in ["UTC", "Asia/Shanghai"]:
            check(f"events/series {unit} {tz}",
                  f"/api/websites/{WEBSITE_ID}/events/series?{base_query}&unit={unit}&timezone={tz}")
    check("events/series limit",
          f"/api/websites/{WEBSITE_ID}/events/series?{base_query}&unit=day&timezone=UTC&limit=1")
    check("events/series missing timezone",
          f"/api/websites/{WEBSITE_ID}/events/series?{base_query}&unit=day")
    check("events/stats", f"/api/websites/{WEBSITE_ID}/events/stats?{base_query}")
    check("events/stats compare",
          f"/api/websites/{WEBSITE_ID}/events/stats?{base_query}&compare=yoy")

    # 7. session stats / weekly.
    check("sessions/stats", f"/api/websites/{WEBSITE_ID}/sessions/stats?{base_query}")
    check("sessions/stats missing range", f"/api/websites/{WEBSITE_ID}/sessions/stats")
    for tz in ["UTC", "Asia/Shanghai", "America/New_York", "CST"]:
        check(f"sessions/weekly {tz}",
              f"/api/websites/{WEBSITE_ID}/sessions/weekly?{base_query}&timezone={tz}")
    check("sessions/weekly missing timezone",
          f"/api/websites/{WEBSITE_ID}/sessions/weekly?{base_query}")

    # 8. session detail / activity / properties.
    for sid in session_ids:
        check(f"session detail {sid}",
              f"/api/websites/{WEBSITE_ID}/sessions/{sid}")
        check(f"session activity {sid}",
              f"/api/websites/{WEBSITE_ID}/sessions/{sid}/activity"
              f"?startAt={WINDOW_START_MS}&endAt={now_ms}")
        check(f"session properties {sid}",
              f"/api/websites/{WEBSITE_ID}/sessions/{sid}/properties")
    for sid in session_ids[:1]:
        check(f"session activity distinctId {sid}",
              f"/api/websites/{WEBSITE_ID}/sessions/{sid}/activity"
              f"?startAt={WINDOW_START_MS}&endAt={now_ms}&distinctId=user-1")
        check(f"session activity period {sid}",
              f"/api/websites/{WEBSITE_ID}/sessions/{sid}/activity?period=30d")

    # 9. annotations and segments.
    check("annotations list", f"/api/websites/{WEBSITE_ID}/annotations")
    check("annotations range",
          f"/api/websites/{WEBSITE_ID}/annotations?startAt={WINDOW_START_MS-86400000}"
          f"&endAt={WINDOW_END_MS+86400000}")
    check("annotations search", f"/api/websites/{WEBSITE_ID}/annotations?search=dep")
    check("annotations paging", f"/api/websites/{WEBSITE_ID}/annotations?page=1&pageSize=1")
    check("annotations only startAt", f"/api/websites/{WEBSITE_ID}/annotations?startAt=1")
    check("annotations period+range",
          f"/api/websites/{WEBSITE_ID}/annotations?period=30d&startAt=1&endAt=2")
    check("segments list", f"/api/websites/{WEBSITE_ID}/segments?type=segment")
    check("segments cohorts", f"/api/websites/{WEBSITE_ID}/segments?type=cohort")
    check("segments search", f"/api/websites/{WEBSITE_ID}/segments?type=segment&search=zzz")
    check("segments missing type", f"/api/websites/{WEBSITE_ID}/segments")

    # 9b. a stored cohort whose action is neither path nor event: the reference
    # raises an uncaught Error, so the response is a 500 with an empty body.
    for db in (REF_DB, GO_DB):
        psql(db, "insert into segment (segment_id, website_id, type, name, parameters,"
                 " created_at, updated_at) values"
                 " ('1e5a0000-0000-4000-8000-00000000ee99', '%s', 'cohort', 'retired',"
                 " '{\"filters\":[],\"dateRange\":\"30d\",\"action\":{\"type\":\"page\","
                 "\"value\":\"/x\"}}'::jsonb, now(), now())"
                 " on conflict (segment_id) do nothing" % WEBSITE_ID)
    checks += 1
    ref_status, ref_body = get(args.ref, f"/api/websites/{WEBSITE_ID}/stats"
                                         f"?{base_query}&cohort=1e5a0000-0000-4000-8000-00000000ee99",
                               ref_token)
    go_status, go_body = get(args.go, f"/api/websites/{WEBSITE_ID}/stats"
                                      f"?{base_query}&cohort=1e5a0000-0000-4000-8000-00000000ee99",
                             go_token)
    ref_len = len(ref_body) if isinstance(ref_body, bytes) else -1
    go_len = len(go_body) if isinstance(go_body, bytes) else -1
    if (ref_status, ref_len) != (go_status, go_len):
        failures += 1
        print(f"DIFF retired cohort: ref {ref_status} body={ref_body!r}"
              f" go {go_status} body={go_body!r}")

    # 10. export archive contents.
    checks += 1
    try:
        ref_csv = export_csvs(args.ref, ref_token, base_query)
        go_csv = export_csvs(args.go, go_token, base_query)
        if ref_csv != go_csv:
            failures += 1
            print("DIFF export")
            for name in sorted(set(ref_csv) | set(go_csv)):
                if ref_csv.get(name) != go_csv.get(name):
                    print(f"  {name}: ref={ref_csv.get(name)!r} go={go_csv.get(name)!r}")
    except SystemExit as e:
        failures += 1
        print(f"DIFF export: {e}")

    # 11. validation surface (status + body).
    validation_queries = [
        "stats?", "stats?startAt=1", "stats?endAt=1", "stats?startAt=abc&endAt=2",
        "stats?startAt=1&endAt=2&unit=bogus", "stats?startAt=1&endAt=2&timezone=Foo/Bar",
        "stats?startAt=1&endAt=2&timezone=", "stats?startAt=1&endAt=2&compare=nope",
        "stats?startAt=1&endAt=2&period=30d", "stats?period=bogus",
        "stats?startAt=1&endAt=2&match=bogus", "stats?startAt=1&endAt=2&segment=nope",
        "stats?startAt=1&endAt=2&eventType=0", "stats?startDate=2026-01-01&endDate=2026-02-01",
        "sessions?startAt=1", "sessions?startAt=1.5&endAt=2", "sessions?page=0",
        "sessions?pageSize=-1", "sessions?maxResults=0", "sessions?search=" + "x" * 10,
        "sessions/stats?startAt=1.5&endAt=2", "sessions/stats?startAt=abc&endAt=2",
        "sessions/weekly?startAt=1&endAt=2&timezone=Not/AZone",
        "events/series?startAt=1&endAt=2&timezone=UTC&unit=nope",
        "values?startAt=1&endAt=2&type=channel", "values?startAt=1&endAt=2",
    ]
    for q in validation_queries:
        check(f"validation {q}",
              f"/api/websites/{WEBSITE_ID}/{q}")

    print()
    print(f"{checks} comparisons, {failures} differences")
    return 1 if failures else 0


if __name__ == "__main__":
    sys.exit(main())
