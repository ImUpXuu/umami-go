#!/usr/bin/env bash
# Rebrand the user-visible "Umami" copy in the assembled Next.js bundle.
#
# The frontend SOURCE (~/workspace/builds/umami-ref) is read-only; only the
# assembled copy in build/web is rewritten. Every copy change is declared in the
# REPLACEMENTS table below; nothing is changed by ad-hoc sed calls.
#
#   scripts/brand-web-bundle.sh [DEST]          # rewrite DEST (default build/web)
#   scripts/brand-web-bundle.sh --check [DEST]  # list remaining "Umami";
#                                               # exit 1 if any is unclassified
#
# Scope: .js/.json/.html/.rsc/.meta under DEST. node_modules is never touched.
# The two openapi.json files (upstream API contract) and package.json (upstream
# package metadata) are reported by --check but never rewritten.
set -euo pipefail
cd "$(dirname "$0")/.."

# --- replacement table ------------------------------------------------------
# Format:  '<label>@@<literal in bundle>@@<replacement>'
# The literal is matched byte-exactly (quotes included), so each side stays a
# valid JS/JSON string. Replacements are idempotent: running twice is a no-op.
REPLACEMENTS=(
  'title suffix (root / main / website layouts)@@%s | Umami@@%s | umami-go'
  'website layout default@@Websites | Umami@@Websites | umami-go'
  'admin layout title@@%s | Admin | Umami@@%s | Admin | umami-go'
  'admin layout default@@Admin | Umami@@Admin | umami-go'
  'settings layout title@@%s | Settings | Umami@@%s | Settings | umami-go'
  'settings layout default@@Settings | Umami@@Settings | umami-go'
  'root default title@@default:"Umami"@@default:"umami-go"'
  'login / 2FA / sidebar / mobile-nav logo text@@children:"umami"@@children:"umami-go"'
  'share page white-label fallback@@||"umami"@@||"umami-go"'
  'en-US 2FA backup file title@@Umami - Two-factor authentication backup codes@@umami-go - Two-factor authentication backup codes'
  'en-US new-version toast@@A new version of Umami {version} is available!@@A new version of umami-go {version} is available!'
  'en-US 2FA required@@Two-factor authentication (2FA) is required to access Umami.@@Two-factor authentication (2FA) is required to access umami-go.'
  'en-US global 2FA description@@Users who have not yet configured 2FA will be prompted to do so before they can access Umami.@@Users who have not yet configured 2FA will be prompted to do so before they can access umami-go.'
  'en-US tracking setup description@@existing Umami tracking script@@existing umami-go tracking script'
  'zh-CN 2FA backup file title@@Umami - 双因素身份验证备份代码@@umami-go - 双因素身份验证备份代码'
  'zh-CN new-version toast@@Umami 新版本 {version} 已发布！@@umami-go 新版本 {version} 已发布！'
  'zh-CN 2FA required@@访问 Umami 需要双因素身份验证 (2FA)。@@访问 umami-go 需要双因素身份验证 (2FA)。'
  'zh-CN global 2FA description@@用户将收到提示，然后才能访问 Umami。@@用户将收到提示，然后才能访问 umami-go。'
  'zh-CN tracking setup description@@您现有的 Umami 跟踪脚本@@您现有的 umami-go 跟踪脚本'
)

# --- keep-list --------------------------------------------------------------
# Format:  '<group>@@<extended regex tested against the surrounding line>@@<reason>'
# Classifies every remaining "Umami" for --check. Any hit that matches no entry
# fails --check, so a new upstream string cannot silently go unrebranded.
KEEP=(
  'must-keep@@UmamiApiError@@exported error-class name used by the API client and MCP layer'
  'must-keep@@issuer:"Umami"@@TOTP issuer written into otpauth URIs; upstream totp tests assert issuer=Umami'
  'must-keep@@Umami (username|password)@@login request schema descriptions (API contract, also in openapi.json)'
  'must-keep@@UmamiClient options@@developer-facing exception text inside the bundled API client'
  'must-keep@@Umami is a privacy-focused@@MCP server instructions consumed by tool clients, not page copy'
  'must-keep@@Umami MCP@@OAuth WWW-Authenticate realm string, not page copy'
  'must-keep@@Umami (authorization has expired|authentication failed|is rate limiting|returned a server error|request failed|rejected the request|timed out|API\.|revenue events|\(find it with list_funnels\))@@MCP tool result/description strings (integration contract)'
  'must-keep@@calling Umami\.@@MCP tool unknown-error message (integration contract)'
  'must-keep@@Umami Software, Inc\.@@package author attribution (upstream package metadata)'
  'api-contract@@Umami (API|analytics|password|username|`?Standard)@@OpenAPI document title/description/schema text served at /openapi.json'
  'locales-out-of-scope@@Umami@@translation bundles other than en-US/zh-CN (left native-language)'
)

EXCLUDE_RE='(^|/)(package\.json$|openapi\.json$)'

MODE=apply
DEST=build/web
if [ "${1:-}" = "--check" ]; then
  MODE=check
  DEST="${2:-build/web}"
elif [ -n "${1:-}" ]; then
  DEST="$1"
fi

if [ ! -d "$DEST" ]; then
  echo "brand-web-bundle: missing bundle dir $DEST" >&2
  exit 1
fi

python3 - "$MODE" "$DEST" "$EXCLUDE_RE" "${REPLACEMENTS[@]}" -- "${KEEP[@]}" <<'PY'
import os, re, sys

mode, dest, exclude_re = sys.argv[1], sys.argv[2], sys.argv[3]
entries = sys.argv[4:]
sep = entries.index('--')
repl, keep = [], []
for e in entries[:sep]:
    parts = e.split('@@')
    if len(parts) != 3:
        sys.exit(f'brand-web-bundle: malformed REPLACEMENTS entry: {e!r}')
    repl.append(tuple(parts))
for e in entries[sep+1:]:
    parts = e.split('@@')
    if len(parts) != 3:
        sys.exit(f'brand-web-bundle: malformed KEEP entry: {e!r}')
    keep.append(tuple(parts))

TEXT_EXT = ('.js', '.json', '.html', '.rsc', '.meta')
exclude = re.compile(exclude_re)

def files(include_excluded=False):
    for root, dirs, names in os.walk(dest):
        dirs[:] = [d for d in dirs if d != 'node_modules']
        for n in names:
            p = os.path.join(root, n)
            if not p.endswith(TEXT_EXT):
                continue
            rel = os.path.relpath(p, dest)
            if not include_excluded and exclude.search('/' + rel):
                continue
            yield p, rel

def read(p):
    try:
        with open(p, encoding='utf-8') as f:
            return f.read()
    except (UnicodeDecodeError, OSError):
        return None

def scan(needle):
    out = []
    for p, rel in files(include_excluded=True):
        text = read(p)
        if text is None:
            continue
        for m in re.finditer(needle, text):
            line = text.count('\n', 0, m.start()) + 1
            ctx = text[max(0, m.start()-80):m.end()+80]
            out.append((rel, line, m.group(0), ctx))
    return out

if mode == 'apply':
    changed = 0
    for label, old, new in repl:
        touched = 0
        for p, rel in list(files()):
            text = read(p)
            if text is None or old not in text:
                continue
            with open(p, 'w', encoding='utf-8') as f:
                f.write(text.replace(old, new))
            touched += 1
        changed += touched
        print(f'  {label}: {touched} file(s)' + ('' if touched else '  [literal not found]'))
    print(f'brand-web-bundle: rewrote {changed} file(s) under {dest}')
else:
    brand = scan('Umami')
    gone = []
    for lit in ('children:"umami"', '||"umami"', '| Umami"', 'default:"Umami"'):
        gone += [(rel, line, lit) for rel, line, _, _ in scan(re.escape(lit))]

    groups, unclassified = {}, []
    for rel, line, match, ctx in brand:
        if '/intl/messages/' in rel and not rel.endswith(('/en-US.json', '/zh-CN.json')):
            group, reason = 'locales-out-of-scope', 'translation bundles other than en-US/zh-CN'
        else:
            for g, pat, r in keep:
                if g == 'locales-out-of-scope':
                    continue
                if re.search(pat, ctx):
                    group, reason = g, r
                    break
            else:
                group = reason = None
        if group is None:
            unclassified.append((rel, line, match, ctx))
        else:
            groups.setdefault(group, {}).setdefault(reason, []).append((rel, line, match))

    print(f'brand-web-bundle --check: {dest} ({len(brand)} "Umami" occurrence(s))')
    for group in ('must-keep', 'third-party', 'comments', 'api-contract', 'locales-out-of-scope'):
        print(f'\n[{group}]')
        if group not in groups:
            print('  none')
            continue
        for reason, items in groups[group].items():
            print(f'  {reason}: {len(items)} occurrence(s)')
            for rel, line, match in items[:2]:
                print(f'    {rel}:{line}: {match}')
            if len(items) > 2:
                print(f'    ... {len(items)-2} more')
    if gone:
        print('\n[REPLACEMENT LEFTOVERS]')
        for rel, line, lit in gone:
            print(f'  {rel}:{line}: {lit}')
    if unclassified:
        print('\n[UNCLASSIFIED — add a REPLACEMENTS or KEEP entry]')
        for rel, line, match, ctx in unclassified:
            print(f'  {rel}:{line}: {match}  ...{ctx.strip()[:160]}...')
    if gone or unclassified:
        sys.exit(1)
    print('\nOK: every remaining "Umami" is accounted for.')
PY
