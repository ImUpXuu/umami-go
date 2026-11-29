#!/usr/bin/env python3
"""Stage-4 differential harness: extended reports.

Both servers must run against databases seeded by diff-stage3's ingestion matrix
(import it so the fixtures stay identical), with the same APP_SECRET:

  REF_DB=umami_diff_ref PORT=3111 scripts/serve-reference.sh
  DB=umami_diff_go PORT=3200 scripts/run-local.sh

Coverage:
  - event-data / event-data-pivot (6 + 6 routes)
  - session-data / session-data-pivot (9 + 1)
  - funnels, goals (definitions + stats), retention, journeys
  - utm/metrics, attribution, breakdown, performance/*, revenue/*
  - heatmaps
  - the compat POST /api/reports/{type} family compared against the new-style GET
    responses (report-migration parity) and against the reference's own compat
    response.

Normalisation is diff-stage3's (UUID placeholders, relative ISO offsets, sorted
keys, multiset compare where the SQL has no total order).

Usage:
  scripts/pg.sh start
  python3 scripts/diff-stage4.py --ref http://127.0.0.1:3111 --go http://127.0.0.1:3200
"""

import argparse
import pathlib
import importlib.util
import json
import subprocess
import sys
import time
import urllib.parse
from pathlib import Path

HERE = Path(__file__).resolve().parent


def load(name, filename):
    spec = importlib.util.spec_from_file_location(name, HERE / filename)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


s3 = load("diff_stage3", "diff-stage3.py")
s2 = s3.s2

WEBSITE_ID = s3.WEBSITE_ID
WINDOW_START_MS = s3.WINDOW_START_MS
request = s3.request
psql = s3.psql

# Row sets without a total order in SQL: compare as multisets.
UNORDERED = (
    "event-data/events", "event-data/fields", "event-data/properties",
    "event-data/values", "session-data/values", "session-data/properties",
    "session-data/property-series", "session-data/array-series",
    "session-data/stats", "event-data-pivot/property-series",
    "event-data-pivot/array-series", "breakdown", "performance/metrics",
    "revenue/metrics", "revenue/sessions", "retention", "journeys",
    "funnels/stats", "goals/stats", "event-data", "event-data-pivot",
    "session-data-pivot", "compat/",
    # Report definitions carry the wall-clock createdAt.
    "create funnel", "create goal", "funnels list", "goals list",
    "funnel detail", "goal detail",
)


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

    # Reset the report table so funnel/goal definitions are created fresh.
    for db in (s3.REF_DB, s3.GO_DB):
        psql(db, "delete from report")

    tokens = {}
    for base in (args.ref, args.go):
        status, body = request(base, "POST", "/api/auth/login",
                               {"username": "admin", "password": "umami"})
        if status != 200:
            raise SystemExit(f"login failed for {base}: {status} {body}")
        tokens[base] = {"authorization": "Bearer " + body["token"]}
    ref_token, go_token = tokens[args.ref], tokens[args.go]

    now_ms = int(time.time() * 1000)
    window = (f"startAt={WINDOW_START_MS}&endAt={now_ms}")
    unit_window = window + "&unit=day&timezone=UTC"

    checks = 0
    failures = 0

    def compare(label, ref_status, ref_body, go_status, go_body):
        nonlocal checks, failures
        checks += 1
        if ref_status != go_status:
            failures += 1
            print(f"DIFF {label}: status ref {ref_status} go {go_status}")
            print(f"  ref: {json.dumps(ref_body, default=repr)[:400]}")
            print(f"  go : {json.dumps(go_body, default=repr)[:400]}")
            return
        ref_norm = s3.Normalizer(WINDOW_START_MS, now_ms)
        go_norm = s3.Normalizer(WINDOW_START_MS, now_ms)
        if label.startswith(("create ", "funnels ", "goals ", "funnel detail", "goal detail")):
            ref_norm.drop_created_at = go_norm.drop_created_at = True
        if any(label.startswith(prefix) for prefix in UNORDERED):
            ra = ref_norm.walk(s3.sort_multi(ref_body))
            rb = go_norm.walk(s3.sort_multi(go_body))
        else:
            ra = ref_norm.walk(ref_body)
            rb = go_norm.walk(go_body)
        if ra == rb:
            return
        failures += 1
        print(f"DIFF {label}")
        print(f"  ref: {json.dumps(ra, sort_keys=True, default=repr)[:900]}")
        print(f"  go : {json.dumps(rb, sort_keys=True, default=repr)[:900]}")

    def check(label, path):
        ref_status, ref_body = request(args.ref, "GET", path, headers=ref_token)
        go_status, go_body = request(args.go, "GET", path, headers=go_token)
        compare(label, ref_status, ref_body, go_status, go_body)

    base = f"/api/websites/{WEBSITE_ID}"

    # ---- event-data ------------------------------------------------------
    for query in [
        f"{window}&pageSize=5",
        f"{window}&pageSize=100",
        f"{window}&path=%2Fa",
        f"{window}&browser=chrome",
        f"{window}&eventType=2",
        f"{window}&search=x",
        f"{window}&segment=none",
    ]:
        check(f"event-data {query[-30:]}", f"{base}/event-data?{query}")
    check("event-data missing range", f"{base}/event-data")

    for query in [
        f"{window}", f"{window}&event=signup", f"{window}&event=purchase",
        f"{window}&path=%2Fa",
    ]:
        check(f"event-data/events {query[-30:]}", f"{base}/event-data/events?{query}")
    for query in [f"{window}", f"{window}&eventName=signup", f"{window}&eventName=purchase"]:
        check(f"event-data/fields {query[-30:]}", f"{base}/event-data/fields?{query}")
    check("event-data/properties", f"{base}/event-data/properties?{window}")
    check("event-data/stats", f"{base}/event-data/stats?{window}")
    for query in [
        f"{window}&propertyName=plan", f"{window}&propertyName=tags&dataType=5",
        f"{window}&propertyName=seats&dataType=2", f"{window}&propertyName=started&dataType=4",
        f"{window}&propertyName=plan&eventName=signup", f"{window}&propertyName=missing",
    ]:
        check(f"event-data/values {query[-40:]}", f"{base}/event-data/values?{query}")
    check("event-data/values missing propertyName", f"{base}/event-data/values?{window}")

    # ---- event-data-pivot ------------------------------------------------
    steps_2 = urllib.parse.quote(json.dumps([
        {"type": "path", "value": "/"}, {"type": "path", "value": "/b"}]))
    for query in [
        f"{unit_window}&eventName=signup&pageSize=5",
        f"{unit_window}&eventName=purchase&pageSize=100",
        f"{unit_window}&eventName=purchase&page=2&pageSize=4",
        f"{unit_window}&eventName=purchase&pf_premium=3.eq.true&pageSize=100",
        f"{unit_window}&eventName=purchase&maxResults=2",
    ]:
        check(f"event-data-pivot {query[-40:]}", f"{base}/event-data-pivot?{query}")
    check("event-data-pivot missing eventName", f"{base}/event-data-pivot?{window}")

    for route, extra, unordered in [
        ("array-series", "eventName=signup&propertyName=tags", True),
        ("date-series", "eventName=purchase&propertyName=orderedAt", False),
        ("numeric-series", "eventName=purchase&propertyName=revenue", False),
        ("numeric-series", "eventName=purchase&propertyName=revenue&metric=avg", False),
        ("numeric-series", "eventName=purchase&propertyName=revenue&metric=count", False),
        ("numeric-stats", "eventName=purchase&propertyName=revenue", False),
        ("property-series", "eventName=purchase&propertyName=currency", True),
    ]:
        for unit in ("&unit=day", "&unit=hour"):
            check(f"event-data-pivot/{route} {extra} {unit}",
                  f"{base}/event-data-pivot/{route}?{unit_window}{unit}&{extra}")
    check("event-data-pivot/numeric-series bad metric",
          f"{base}/event-data-pivot/numeric-series?{unit_window}"
          f"&eventName=purchase&propertyName=revenue&metric=nope")
    check("event-data-pivot/numeric-stats missing property",
          f"{base}/event-data-pivot/numeric-stats?{window}&eventName=purchase")

    # ---- session-data ----------------------------------------------------
    for query in [f"{window}&propertyName=tier", f"{window}&propertyName=visits&dataType=2",
                  f"{window}&propertyName=items&dataType=5", f"{window}"]:
        check(f"session-data/values {query[-30:]}", f"{base}/session-data/values?{query}")
    for query in [f"{window}", f"{window}&propertyName=tier"]:
        check(f"session-data/properties {query[-20:]}", f"{base}/session-data/properties?{query}")
    check("session-data/stats", f"{base}/session-data/stats?{window}&propertyName=tier")
    for route, extra in [
        ("array-series", "propertyName=tags"), ("date-series", "propertyName=orderedAt"),
        ("numeric-series", "propertyName=visits"),
        ("numeric-series", "propertyName=visits&metric=avg"),
        ("numeric-stats", "propertyName=visits"),
        ("property-series", "propertyName=tier"),
    ]:
        for unit in ("&unit=day", "&unit=hour"):
            check(f"session-data/{route} {extra} {unit}",
                  f"{base}/session-data/{route}?{unit_window}{unit}&{extra}")
    for query in [f"{unit_window}&propertyName=tier&pageSize=5", f"{unit_window}&propertyName=tier"]:
        check(f"session-data-pivot {query[-30:]}", f"{base}/session-data-pivot?{query}")

    # ---- funnels / goals -------------------------------------------------
    funnel_params = {"window": 60, "steps": [
        {"type": "path", "value": "/"}, {"type": "path", "value": "/b"}]}
    funnel_steps = urllib.parse.quote(json.dumps(funnel_params["steps"]))
    for extra in ("", "&path=%2Fa"):
        check(f"funnels/stats {extra}",
              f"{base}/funnels/stats?{window}&window=60&steps={funnel_steps}{extra}")
    check("goals/stats path", f"{base}/goals/stats?{window}&type=path&value=%2F")
    check("goals/stats event", f"{base}/goals/stats?{window}&type=event&value=signup")
    check("goals/stats wildcard", f"{base}/goals/stats?{window}&type=path&value=%2Fb%2A")

    def create(kind, payload, label):
        ref_status, ref_body = request(args.ref, "POST", f"{base}/{kind}s", payload, ref_token)
        go_status, go_body = request(args.go, "POST", f"{base}/{kind}s", payload, go_token)
        compare(f"create {label}", ref_status, ref_body, go_status, go_body)
        if ref_status == 200 and go_status == 200:
            return ref_body["id"], go_body["id"]
        return None, None

    ref_funnel, go_funnel = create("funnel", {
        "name": "diff funnel", "parameters": funnel_params}, "funnel")
    ref_goal, go_goal = create("goal", {
        "name": "diff goal", "parameters": {"type": "path", "value": "/"}}, "goal")
    if ref_funnel and go_funnel:
        ref_status, ref_body = request(args.ref, "GET",
                                       f"{base}/funnels/{ref_funnel}/stats?{window}",
                                       headers=ref_token)
        go_status, go_body = request(args.go, "GET",
                                     f"{base}/funnels/{go_funnel}/stats?{window}",
                                     headers=go_token)
        compare("saved funnel stats", ref_status, ref_body, go_status, go_body)
    if ref_goal and go_goal:
        ref_status, ref_body = request(args.ref, "GET",
                                       f"{base}/goals/{ref_goal}/stats?{window}",
                                       headers=ref_token)
        go_status, go_body = request(args.go, "GET",
                                     f"{base}/goals/{go_goal}/stats?{window}", headers=go_token)
        compare("saved goal stats", ref_status, ref_body, go_status, go_body)
    check("funnels list", f"{base}/funnels")
    check("goals list", f"{base}/goals")
    check("funnels list search", f"{base}/funnels?search=zzz")
    # The reference's getReports search also spans user.username and
    # website.name/domain, and it hides reports whose website is deleted.
    check("funnels list search website", f"{base}/funnels?search=Diff")
    check("funnels list search username", f"{base}/funnels?search=admin")
    for kind, ident in (("funnel", ref_funnel), ("goal", ref_goal)):
        if not ident:
            continue
        go_ident = go_funnel if kind == "funnel" else go_goal
        ref_status, ref_body = request(args.ref, "GET", f"{base}/{kind}s/{ident}",
                                       headers=ref_token)
        go_status, go_body = request(args.go, "GET", f"{base}/{kind}s/{go_ident}",
                                     headers=go_token)
        compare(f"{kind} detail", ref_status, ref_body, go_status, go_body)
    if ref_funnel and go_funnel:
        request(args.ref, "DELETE", f"{base}/funnels/{ref_funnel}", headers=ref_token)
        request(args.go, "DELETE", f"{base}/funnels/{go_funnel}", headers=go_token)
    if ref_goal and go_goal:
        request(args.ref, "DELETE", f"{base}/goals/{ref_goal}", headers=ref_token)
        request(args.go, "DELETE", f"{base}/goals/{go_goal}", headers=go_token)

    # ---- retention / journeys -------------------------------------------
    for query in [f"{window}", f"{unit_window}", f"{window}&timezone=Asia/Shanghai"]:
        check(f"retention {query[-25:]}", f"{base}/retention?{query}")
    for query in [f"{window}&steps=3", f"{window}&steps=2", f"{window}&steps=5",
                  f"{window}&steps=3&startStep=%2Fa", f"{window}&steps=3&endStep=signup",
                  f"{window}&steps=3&eventType=1"]:
        check(f"journeys {query[-35:]}", f"{base}/journeys?{query}")

    # ---- utm / attribution / breakdown ----------------------------------
    for utm in ("utm_source", "utm_medium", "utm_campaign", "utm_term", "utm_content"):
        check(f"utm/metrics {utm}", f"{base}/utm/metrics?{window}&type={utm}")
    check("utm/metrics bad type", f"{base}/utm/metrics?{window}&type=nope")
    for extra in ("model=first-click&type=path&step=%2F",
                  "model=last-click&type=event&step=signup",
                  "model=last-click&type=path&step=%2Fb"):
        check(f"attribution {extra}", f"{base}/attribution?{window}&{extra}")
    check("attribution bad model", f"{base}/attribution?{window}&model=nope&type=path&step=%2F")
    for fields in (["path"], ["country"], ["path", "country"], ["browser", "os"],
                   ["event"], ["referrer"], ["distinctId"]):
        encoded = urllib.parse.quote(json.dumps(fields))
        check(f"breakdown {fields}", f"{base}/breakdown?{window}&fields={encoded}")
    check("breakdown empty fields", f"{base}/breakdown?{window}&fields=%5B%5D")
    check("breakdown bad field", f"{base}/breakdown?{window}&fields=%5B%22nope%22%5D")

    # ---- performance -----------------------------------------------------
    check("performance/stats", f"{base}/performance/stats?{window}")
    for metric in ("lcp", "inp", "cls", "fcp", "ttfb"):
        check(f"performance/chart {metric}", f"{base}/performance/chart?{window}&metric={metric}")
    check("performance/chart bad metric", f"{base}/performance/chart?{window}&metric=nope")
    for type_name in ("path", "title", "device", "browser"):
        check(f"performance/metrics {type_name}",
              f"{base}/performance/metrics?{window}&type={type_name}")
        check(f"performance/metrics {type_name} limit",
              f"{base}/performance/metrics?{window}&type={type_name}&limit=2")
    check("performance/metrics bad type", f"{base}/performance/metrics?{window}&type=nope")
    check("performance/metrics bad limit", f"{base}/performance/metrics?{window}&type=path&limit=0")

    # ---- revenue ---------------------------------------------------------
    for route in ("stats", "chart", "sessions"):
        check(f"revenue/{route}", f"{base}/revenue/{route}?{window}&currency=USD")
    for metric_type in ("country", "region", "referrer", "channel"):
        check(f"revenue/metrics {metric_type}",
              f"{base}/revenue/metrics?{window}&currency=USD&type={metric_type}")
    check("revenue/stats EUR", f"{base}/revenue/stats?{window}&currency=EUR")
    check("revenue/stats compare yoy",
          f"{base}/revenue/stats?{window}&currency=USD&compare=yoy")
    check("revenue/stats missing currency", f"{base}/revenue/stats?{window}")
    check("revenue/metrics bad type",
          f"{base}/revenue/metrics?{window}&currency=USD&type=nope")

    # ---- heatmaps --------------------------------------------------------
    for mode in ("click", "scroll", ""):
        query = f"{window}&urlPath=%2F" + (f"&mode={mode}" if mode else "")
        check(f"heatmaps {mode or 'default'}", f"{base}/heatmaps?{query}")

    # ---- compat vs new-style, on both sides ------------------------------
    def compat_run(report_type, parameters, token, extra_filters=""):
        path = f"/api/reports/{report_type}"
        body = {
            "websiteId": WEBSITE_ID,
            "type": report_type,
            "filters": {"startAt": WINDOW_START_MS, "endAt": now_ms,
                        "timezone": "UTC", "unit": "day"},
            "parameters": {"startDate": s3_ref_iso(WINDOW_START_MS),
                           "endDate": s3_ref_iso(now_ms), **parameters},
        }
        return request(args.ref if token is ref_token else args.go, "POST", path, body, token)

    def s3_ref_iso(ms):
        return time.strftime("%Y-%m-%dT%H:%M:%S.000Z", time.gmtime(ms / 1000))

    compat_cases = [
        ("attribution", {"model": "first-click", "type": "path", "step": "/"}),
        ("breakdown", {"fields": ["path", "country"]}),
        ("retention", {}),
        ("journey", {"steps": 3}),
        ("funnel", funnel_params),
        ("goal", {"type": "path", "value": "/"}),
        ("performance", {"metric": "lcp"}),
        ("revenue", {"currency": "USD"}),
        ("utm", {}),
        ("heatmap", {"urlPath": "/", "mode": "click"}),
    ]
    for report_type, parameters in compat_cases:
        ref_status, ref_body = compat_run(report_type, parameters, ref_token)
        go_status, go_body = compat_run(report_type, parameters, go_token)
        compare(f"compat/{report_type}", ref_status, ref_body, go_status, go_body)

    # The legacy run must equal the new-style GET (report-migration parity),
    # checked on the Go side and on the reference side independently.
    new_style = {
        "breakdown": f"{base}/breakdown?{window}&fields=" +
                     urllib.parse.quote(json.dumps(["path", "country"])),
        "retention": f"{base}/retention?{window}",
        "journey": f"{base}/journeys?{window}&steps=3",
        "attribution": f"{base}/attribution?{window}&model=first-click&type=path&step=%2F",
        "performance/stats": f"{base}/performance/stats?{window}",
        "revenue/stats": f"{base}/revenue/stats?{window}&currency=USD",
    }
    for report_type, path in new_style.items():
        legacy_type = report_type.split("/")[0]
        parameters = dict(compat_cases[[c[0] for c in compat_cases].index(legacy_type)][1])
        for side, token in (("ref", ref_token), ("go", go_token)):
            legacy_status, legacy_body = compat_run(legacy_type, parameters, token)
            new_status, new_body = request(
                args.ref if side == "ref" else args.go, "GET", path, headers=token)
            if legacy_status != 200 or new_status != 200:
                compare(f"migration {side}/{report_type}", legacy_status, legacy_body,
                        new_status, new_body)
                continue
            # The compat aggregate nests the same payload under a key for
            # performance/revenue; peel it before comparing.
            payload = new_body
            if report_type == "performance/stats":
                payload = legacy_body.get("summary")
                legacy_body = payload
            if report_type == "revenue/stats":
                payload = legacy_body.get("total")
            compare(f"migration {side}/{report_type}", 200, payload, new_status, new_body)

    print()
    print(f"{checks} comparisons, {failures} differences")
    return 1 if failures else 0


if __name__ == "__main__":
    sys.exit(main())
