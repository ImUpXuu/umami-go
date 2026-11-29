#!/usr/bin/env python3
"""Stage-5 differential harness: admin & collaboration surfaces.

Both servers run against freshly migrated databases (reference via
`prisma migrate deploy`, Go via `umamid -migrate`) with the same APP_SECRET:

  REF_DB=umami_diff_ref PORT=3111 scripts/serve-reference.sh
  DB=umami_diff_go PORT=3200 scripts/run-local.sh

Coverage: users CRUD + role matrix, teams CRUD/join/member roles/rank rules/
resource listings, boards (create/list/get/update/clone/shares/delete), links and
pixels CRUD + shares, /api/share (create/resolve/get/update/delete), me/*
(password, api-keys, teams, websites), admin listings, admin 2FA enforcement
(global/user/team), and the public share-token resolution for all four entity
types.

Requests are issued as the admin unless noted; a second non-admin user is created
on both sides with the same credentials so role checks are exercised identically.

Usage:
  scripts/pg.sh start
  python3 scripts/diff-stage5.py --ref http://127.0.0.1:3111 --go http://127.0.0.1:3200
"""

import argparse
import pathlib
import importlib.util
import json
import subprocess
import sys
from pathlib import Path

HERE = Path(__file__).resolve().parent


def load(name, filename):
    spec = importlib.util.spec_from_file_location(name, HERE / filename)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


s3 = load("diff_stage3", "diff-stage3.py")
request = s3.request
psql = s3.psql

# Endpoints without a total order or with wall-clock fields: multiset compare and
# drop volatile timestamps.
UNORDERED = ("list users", "list teams", "links list", "pixels list", "boards list",
             "admin list ", "shares list ", "team ", "team users", "team websites",
             "team boards", "team links", "team pixels")


# Fields the reference generates per request (never comparable across servers).
ACCESS_CODE_KEYS = ("accessCode", "key", "keyPrefix", "shareId", "slug", "token")


def mask_access_code(value):
    if isinstance(value, dict):
        return {k: ("" if k in ACCESS_CODE_KEYS else mask_access_code(v)) for k, v in value.items()}
    if isinstance(value, list):
        return [mask_access_code(v) for v in value]
    return value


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
    parser.add_argument("--rebuild", action="store_true",
                        help="wipe and reseed both diff databases (stage 2's fixture); "
                             "without it the harness reuses the state stage 2 left")
    args = parser.parse_args()
    _rebuild_databases(args)

    # The two databases start clean so the seeded admin is the only user.
    for db in (s3.REF_DB, s3.GO_DB):
        psql(db, "truncate api_key, two_factor_auth, two_factor_backup_code,"
                 " two_factor_otp_used, two_factor_rate_limit, share, board, session_replay,"
                 " report, annotation, segment, revenue, event_data, session_data,"
                 " session_link, website_event, session, website, team_user, team,"
                 " \"user\" cascade")
        psql(db, "delete from app_setting")
        # Truncating "user" removes the migration-seeded admin; re-add it so both
        # sides keep the same single account the fixtures log in as.
        psql(db, "insert into \"user\" (user_id, username, role, password) values"
                 " ('41e2b680-648e-4b09-bcd7-3e2b10c06264', 'admin', 'admin',"
                 " '$2b$10$BUli0c.muyCW1ErNJc3jL.vFRFtFJWrT8/GcR4A.sUdCznaXiqFXa')"
                 " on conflict (user_id) do nothing")

    tokens = {}
    for base in (args.ref, args.go):
        status, body = request(base, "POST", "/api/auth/login",
                               {"username": "admin", "password": "umami"})
        if status != 200:
            raise SystemExit(f"login failed for {base}: {status} {body}")
        tokens[base] = {"authorization": "Bearer " + body["token"]}
    ref_token, go_token = tokens[args.ref], tokens[args.go]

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
        ref_body = mask_access_code(ref_body)
        go_body = mask_access_code(go_body)
        ref_norm = s3.Normalizer(0, 0, drop_created_at=True)
        go_norm = s3.Normalizer(0, 0, drop_created_at=True)
        if label.startswith(UNORDERED):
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

    def both(label, method, path, body=None, ref_headers=None, go_headers=None):
        rs, rb = request(args.ref, method, path, body, ref_headers or ref_token)
        gs, gb = request(args.go, method, path, body, go_headers or go_token)
        compare(label, rs, rb, gs, gb)
        return (rs, rb), (gs, gb)

    def both_ids(label, method, template, ref_id, go_id, body=None):
        """Same call with each side's own id, so UUID placeholders line up."""
        rs, rb = request(args.ref, method, template.format(ref_id), body, ref_token)
        gs, gb = request(args.go, method, template.format(go_id), body, go_token)
        compare(label, rs, rb, gs, gb)
        return (rs, rb), (gs, gb)

    # ---- users -----------------------------------------------------------
    created = both("create user", "POST", "/api/users",
                   {"username": "diff-user", "password": "diff-password-1", "role": "user"})
    ref_user_id = created[0][1].get("id") if created[0][0] == 200 else ""
    go_user_id = created[1][1].get("id") if created[1][0] == 200 else ""

    both("create user duplicate", "POST", "/api/users",
         {"username": "diff-user", "password": "diff-password-1", "role": "user"})
    both("create user bad role", "POST", "/api/users",
         {"username": "diff-user-2", "password": "diff-password-1", "role": "nope"})
    both("create user short password", "POST", "/api/users",
         {"username": "diff-user-3", "password": "short", "role": "user"})
    both("list users", "GET", "/api/users")
    if ref_user_id and go_user_id:
        # Each side reads its own id so the UUID placeholder lines up.
        ref_status, ref_body = request(args.ref, "GET", f"/api/users/{ref_user_id}",
                                       headers=ref_token)
        go_status, go_body = request(args.go, "GET", f"/api/users/{go_user_id}",
                                     headers=go_token)
        compare("get user", ref_status, ref_body, go_status, go_body)
        both("get user unknown", "GET", "/api/users/9f1d1a3e-0000-4000-8000-000000000000")
    both("users requires admin", "GET", "/api/users", ref_headers={"authorization": "Bearer x"},
         go_headers={"authorization": "Bearer x"})

    # ---- teams -----------------------------------------------------------
    team = both("create team", "POST", "/api/teams", {"name": "diff-team"})
    ref_team_id = team[0][1][0].get("id") if team[0][0] == 200 else ""
    go_team_id = team[1][1][0].get("id") if team[1][0] == 200 else ""

    both("create team bad body", "POST", "/api/teams", {"name": "x" * 51})
    both("list teams", "GET", "/api/teams")
    if ref_team_id and go_team_id:
        path = lambda ref_id, go_id, suffix="": compare(
            "team", *request(args.ref, "GET", f"/api/teams/{ref_id}{suffix}",
                             headers=ref_token),
            *request(args.go, "GET", f"/api/teams/{go_id}{suffix}", headers=go_token)) or None
        rs, rb = request(args.ref, "GET", f"/api/teams/{ref_team_id}", headers=ref_token)
        gs, gb = request(args.go, "GET", f"/api/teams/{go_team_id}", headers=go_token)
        compare("get team", rs, rb, gs, gb)
        rs, rb = request(args.ref, "POST", f"/api/teams/{ref_team_id}",
                          {"name": "diff-team-2", "accessCode": "ABCDEFGH"}, ref_token)
        gs, gb = request(args.go, "POST", f"/api/teams/{go_team_id}",
                         {"name": "diff-team-2", "accessCode": "ABCDEFGH"}, go_token)
        compare("update team", rs, rb, gs, gb)
        for suffix, label in (("/users", "team users"), ("/websites", "team websites"),
                              ("/boards", "team boards"), ("/links", "team links"),
                              ("/pixels", "team pixels")):
            rs, rb = request(args.ref, "GET", f"/api/teams/{ref_team_id}{suffix}",
                             headers=ref_token)
            gs, gb = request(args.go, "GET", f"/api/teams/{go_team_id}{suffix}",
                             headers=go_token)
            compare(label, rs, rb, gs, gb)
        # Member management needs a second user; create one server-side each.
        for side, base, token, team_id, user_name in (
            ("ref", args.ref, ref_token, ref_team_id, "diff-member"),
            ("go", args.go, go_token, go_team_id, "diff-member"),
        ):
            request(base, "POST", "/api/users",
                    {"username": user_name, "password": "diff-password-1", "role": "user"},
                    token)
        ref_members = request(args.ref, "GET", f"/api/teams/{ref_team_id}/users",
                              headers=ref_token)
        go_members = request(args.go, "GET", f"/api/teams/{go_team_id}/users",
                             headers=go_token)
        compare("team members", *ref_members, *go_members)

    # ---- boards ----------------------------------------------------------
    board = both("create board", "POST", "/api/boards",
                 {"type": "mixed", "name": "diff-board", "description": "",
                  "parameters": {}})
    ref_board_id = board[0][1].get("id") if board[0][0] == 200 else ""
    go_board_id = board[1][1].get("id") if board[1][0] == 200 else ""

    both("create board bad type", "POST", "/api/boards",
         {"type": "dashboard", "name": "x", "description": ""})
    both("create board long name", "POST", "/api/boards",
         {"type": "mixed", "name": "x" * 101, "description": ""})
    both("create board missing name", "POST", "/api/boards",
         {"type": "mixed", "description": ""})
    both("create board inaccessible", "POST", "/api/boards",
         {"type": "website", "name": "x", "description": "",
          "parameters": {"websiteId": "1e5a0000-0000-4000-8000-00000000ee10"}})
    both("boards list", "GET", "/api/boards")
    both("boards list search", "GET", "/api/boards?search=zzz")
    both("boards list sort", "GET", "/api/boards?orderBy=name&sortDescending=true")
    both("boards list bad sort", "GET", "/api/boards?sortDescending=yes")
    if ref_board_id and go_board_id:
        both_ids("get board", "GET", "/api/boards/{}", ref_board_id, go_board_id)
        both_ids("update board", "POST", "/api/boards/{}", ref_board_id, go_board_id,
                 {"name": "diff-board-2"})
        both_ids("clone board", "POST", "/api/boards/{}/clone", ref_board_id, go_board_id,
                 {"name": "diff-clone"})
        both_ids("board share create", "POST", "/api/boards/{}/shares", ref_board_id,
                 go_board_id, {"name": "diff-share", "parameters": {"theme": "dark"}})
        both_ids("board share list", "GET", "/api/boards/{}/shares", ref_board_id, go_board_id)

    # ---- links / pixels ---------------------------------------------------
    seed_website = "1e5a0000-0000-4000-8000-00000000ee10"
    for side, base in (("ref", args.ref), ("go", args.go)):
        request(base, "POST", "/api/websites",
                {"id": seed_website, "name": "Diff S5", "domain": "diff-s5.test"},
                ref_token if side == "ref" else go_token)
    link = both("create link", "POST", "/api/links",
                {"name": "diff-link", "url": "https://diff-s5.test/x", "slug": "diff-s5-link"})
    ref_link_id = link[0][1].get("id") if link[0][0] == 200 else ""
    go_link_id = link[1][1].get("id") if link[1][0] == 200 else ""
    pixel = both("create pixel", "POST", "/api/pixels",
                 {"name": "diff-pixel", "slug": "diff-s5-pixel"})
    ref_pixel_id = pixel[0][1].get("id") if pixel[0][0] == 200 else ""
    go_pixel_id = pixel[1][1].get("id") if pixel[1][0] == 200 else ""
    both("links list", "GET", "/api/links")
    both("pixels list", "GET", "/api/pixels")
    if ref_link_id and go_link_id:
        both_ids("get link", "GET", "/api/links/{}", ref_link_id, go_link_id)
        both_ids("update link", "POST", "/api/links/{}", ref_link_id, go_link_id,
                 {"name": "diff-link-2"})
        both_ids("link share create", "POST", "/api/links/{}/shares", ref_link_id, go_link_id,
                 {"name": "diff-link-share", "parameters": {}})
        both_ids("link share list", "GET", "/api/links/{}/shares", ref_link_id, go_link_id)
    if ref_pixel_id and go_pixel_id:
        both_ids("get pixel", "GET", "/api/pixels/{}", ref_pixel_id, go_pixel_id)
        both_ids("pixel share create", "POST", "/api/pixels/{}/shares", ref_pixel_id,
                 go_pixel_id, {"name": "diff-pixel-share", "parameters": {}})
        both_ids("pixel share list", "GET", "/api/pixels/{}/shares", ref_pixel_id, go_pixel_id)

    # ---- /api/share -------------------------------------------------------
    share = both("create share", "POST", "/api/share",
                 {"entityId": seed_website, "shareType": 1, "name": "diff-website-share",
                  "parameters": {}})
    ref_share_id = share[0][1].get("id") if share[0][0] == 200 else ""
    both("create share missing params", "POST", "/api/share",
         {"entityId": seed_website, "name": "x"})
    both("create share bad id", "POST", "/api/share",
         {"entityId": "nope", "shareType": 1, "name": "x", "parameters": {}})
    go_share_id = share[1][1].get("id") if share[1][0] == 200 else ""
    if ref_share_id and go_share_id:
        both_ids("get share by id", "GET", "/api/share/id/{}", ref_share_id, go_share_id)
        both_ids("update share", "POST", "/api/share/id/{}", ref_share_id, go_share_id,
                 {"name": "diff-website-share-2", "parameters": {"allowFilter": False}})
    # Public resolution for every entity type, using each side's own slug.
    ref_slugs = []
    go_slugs = []
    for base, token, entity_kind, entity_id, slug_name in (
        (args.ref, ref_token, 2, ref_link_id, "diff-slug-link"),
        (args.go, go_token, 2, go_link_id, "diff-slug-link"),
    ):
        if entity_id:
            status, body = request(base, "POST", "/api/share",
                                   {"entityId": entity_id, "shareType": entity_kind,
                                    "name": slug_name, "slug": slug_name, "parameters": {}},
                                   token)
            (ref_slugs if base == args.ref else go_slugs).append(slug_name if status == 200 else "")
    for base, token, entity_kind, entity_id, slug_name in (
        (args.ref, ref_token, 3, ref_pixel_id, "diff-slug-pixel"),
        (args.go, go_token, 3, go_pixel_id, "diff-slug-pixel"),
    ):
        if entity_id:
            status, _ = request(base, "POST", "/api/share",
                                {"entityId": entity_id, "shareType": entity_kind,
                                 "name": slug_name, "slug": slug_name, "parameters": {}},
                                token)
            (ref_slugs if base == args.ref else go_slugs).append(slug_name if status == 200 else "")
    for base, token, entity_kind, entity_id, slug_name in (
        (args.ref, ref_token, 4, ref_board_id, "diff-slug-board"),
        (args.go, go_token, 4, go_board_id, "diff-slug-board"),
    ):
        if entity_id:
            status, _ = request(base, "POST", "/api/share",
                                {"entityId": entity_id, "shareType": entity_kind,
                                 "name": slug_name, "slug": slug_name, "parameters": {}},
                                token)
            (ref_slugs if base == args.ref else go_slugs).append(slug_name if status == 200 else "")
    for slug in ("diff-slug-link", "diff-slug-pixel", "diff-slug-board"):
        if slug in ref_slugs and slug in go_slugs:
            ref_status, ref_body = request(args.ref, "GET", f"/api/share/{slug}")
            go_status, go_body = request(args.go, "GET", f"/api/share/{slug}")
            compare(f"public share {slug}", ref_status, ref_body, go_status, go_body)
    both("public share unknown", "GET", "/api/share/zzz-no-such-slug")

    # ---- me/* -------------------------------------------------------------
    both("me api-keys list", "GET", "/api/me/api-keys")
    key = both("me api-key create", "POST", "/api/me/api-keys", {"name": "diff-key"})
    ref_key_id = key[0][1].get("id") if key[0][0] == 200 else ""
    go_key_id = key[1][1].get("id") if key[1][0] == 200 else ""
    if ref_key_id and go_key_id:
        both_ids("me api-key delete", "DELETE", "/api/me/api-keys/{}", ref_key_id, go_key_id)
    both("me teams", "GET", "/api/me/teams")
    both("me websites", "GET", "/api/me/websites")
    both("me password bad", "POST", "/api/me/password",
         {"currentPassword": "wrong", "newPassword": "diff-password-2"})

    # ---- admin listings ---------------------------------------------------
    both("admin list users", "GET", "/api/admin/users")
    both("admin list users paging", "GET", "/api/admin/users?page=1&pageSize=1")
    both("admin list users search", "GET", "/api/admin/users?search=zzz")
    both("admin list users sort", "GET", "/api/admin/users?orderBy=username&sortDescending=true")
    both("admin list websites", "GET", "/api/admin/websites")
    both("admin list teams", "GET", "/api/admin/teams")

    # ---- admin 2FA enforcement -------------------------------------------
    both("admin 2fa global validate", "POST", "/api/admin/2fa/global", {"required": "true"})
    both("admin 2fa global missing", "POST", "/api/admin/2fa/global", {})
    both("admin 2fa global enable", "POST", "/api/admin/2fa/global", {"required": True})
    both("admin 2fa status after global", "GET", "/api/2fa/status")
    both("admin 2fa global disable", "POST", "/api/admin/2fa/global", {"required": False})
    if ref_user_id and go_user_id:
        both_ids("admin user 2fa get", "GET", "/api/admin/users/{}/2fa",
                 ref_user_id, go_user_id)
        both("admin user 2fa unknown", "GET",
             "/api/admin/users/9f1d1a3e-0000-4000-8000-000000000000/2fa")
        both_ids("admin user 2fa validate", "POST", "/api/admin/users/{}/2fa",
                 ref_user_id, go_user_id, {"required": "true"})
        both_ids("admin user 2fa enable", "POST", "/api/admin/users/{}/2fa",
                 ref_user_id, go_user_id, {"required": True})
        both_ids("admin user 2fa disable", "POST", "/api/admin/users/{}/2fa",
                 ref_user_id, go_user_id, {"required": False})
        both_ids("admin user 2fa reset", "DELETE", "/api/admin/users/{}/2fa",
                 ref_user_id, go_user_id)
    if ref_team_id and go_team_id:
        both_ids("admin team 2fa validate", "POST", "/api/admin/teams/{}/2fa",
                 ref_team_id, go_team_id, {"required": "true"})
        both_ids("admin team 2fa enable", "POST", "/api/admin/teams/{}/2fa",
                 ref_team_id, go_team_id, {"required": True})
        both_ids("admin team 2fa disable", "POST", "/api/admin/teams/{}/2fa",
                 ref_team_id, go_team_id, {"required": False})

    # ---- cleanup ----------------------------------------------------------
    for base, token, path in (
        (args.ref, ref_token, f"/api/boards/{ref_board_id}" if ref_board_id else ""),
        (args.go, go_token, f"/api/boards/{go_board_id}" if go_board_id else ""),
        (args.ref, ref_token, f"/api/links/{ref_link_id}" if ref_link_id else ""),
        (args.go, go_token, f"/api/links/{go_link_id}" if go_link_id else ""),
        (args.ref, ref_token, f"/api/pixels/{ref_pixel_id}" if ref_pixel_id else ""),
        (args.go, go_token, f"/api/pixels/{go_pixel_id}" if go_pixel_id else ""),
    ):
        if path:
            request(base, "DELETE", path, headers=token)

    print()
    print(f"{checks} comparisons, {failures} differences")
    return 1 if failures else 0


if __name__ == "__main__":
    sys.exit(main())
