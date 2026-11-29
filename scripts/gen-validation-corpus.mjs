#!/usr/bin/env node
// Records the reference server's exact validation responses for the /api/send
// probe matrix, so internal/ingest/schema_test.go can pin the zod error trees
// without a second stack running.
//
//   node scripts/gen-validation-corpus.mjs [--ref http://127.0.0.1:3111]
//
// The corpus is committed; regenerate it only when the reference version
// changes.
import { writeFileSync, mkdirSync } from 'node:fs';
import { dirname, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const here = dirname(fileURLToPath(import.meta.url));
const refArg = process.argv.indexOf('--ref');
const REF = refArg > 0 ? process.argv[refArg + 1] : 'http://127.0.0.1:3111';
const WID = '1e5a0000-0000-4000-8000-00000000ee10';
const LINK = '1e5a0000-0000-4000-8000-00000000ee11';
const UA = 'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0.0.0 Safari/537.36';

const ev = (payload) => ({ type: 'event', payload });
const cases = [
  ['formula name', ev({ website: WID, name: '=cmd()' })],
  ['formula tag', ev({ website: WID, tag: '+t' })],
  ['no source', ev({ url: '/' })],
  ['two sources', ev({ website: WID, link: LINK })],
  ['bad website uuid', ev({ website: 'nope' })],
  ['website null', ev({ website: null })],
  ['website number', ev({ website: 123 })],
  ['hostname invalid', ev({ website: WID, hostname: 'not a host' })],
  ['url invalid', ev({ website: WID, url: 'http://[bad' })],
  ['referrer invalid', ev({ website: WID, referrer: 'http://[bad' })],
  ['url number', ev({ website: WID, url: 123 })],
  ['title null', ev({ website: WID, title: null })],
  ['name number', ev({ website: WID, name: 5 })],
  ['data string', ev({ website: WID, name: 'x', data: 's' })],
  ['data array', ev({ website: WID, name: 'x', data: [1] })],
  ['data null', ev({ website: WID, name: 'x', data: null })],
  ['data number out of range', ev({ website: WID, name: 'x', data: { n: 1e15 } })],
  ['revenue out of range', ev({ website: WID, name: 'x', data: { revenue: 1e14, currency: 'USD' } })],
  ['revenue string out of range', ev({ website: WID, name: 'x', data: { revenue: '1e14', currency: 'USD' } })],
  ['timestamp negative', ev({ website: WID, timestamp: -1 })],
  ['timestamp float', ev({ website: WID, timestamp: 1.5 })],
  ['timestamp too big', ev({ website: WID, timestamp: 2147483648 })],
  ['timestamp nan', ev({ website: WID, timestamp: 'abc' })],
  ['salt too long', ev({ website: WID, salt: 'x'.repeat(101) })],
  ['salt number', ev({ website: WID, salt: 5 })],
  ['id number', ev({ website: WID, id: 5 })],
  ['payload null', { type: 'event', payload: null }],
  ['payload array', { type: 'event', payload: [] }],
  ['payload missing', { type: 'event' }],
  ['type bogus', { type: 'bogus', payload: {} }],
  ['type null', { type: null, payload: {} }],
  ['lcp negative', { type: 'performance', payload: { website: WID, lcp: -1 } }],
  ['lcp too big', { type: 'performance', payload: { website: WID, lcp: 60001 } }],
  ['cls too big', { type: 'performance', payload: { website: WID, cls: 100.5 } }],
  ['lcp string', { type: 'performance', payload: { website: WID, lcp: 'x' } }],
  ['lcp null', { type: 'performance', payload: { website: WID, lcp: null } }],
  ['error version 2', { type: 'error', payload: { version: 2 } }],
  ['error empty', { type: 'error', payload: {} }],
  ['error name empty', { type: 'error', payload: { version: 1, website: WID, eventId: '11111111-1111-4111-8111-111111111111', timestamp: 1e12, name: '', message: 'm', url: 'u' } }],
  ['error tags array', { type: 'error', payload: { version: 1, website: WID, eventId: '11111111-1111-4111-8111-111111111111', timestamp: 1e12, name: 'E', message: 'm', url: 'u', tags: [] } }],
  ['error fingerprint too long', { type: 'error', payload: { version: 1, website: WID, eventId: '11111111-1111-4111-8111-111111111111', timestamp: 1e12, name: 'E', message: 'm', url: 'u', fingerprint: ['a', 'b', 'c', 'd', 'e', 'f'] } }],
  ['error handled string', { type: 'error', payload: { version: 1, website: WID, eventId: '11111111-1111-4111-8111-111111111111', timestamp: 1e12, name: 'E', message: 'm', url: 'u', handled: 'yes' } }],
  ['error eventId invalid', { type: 'error', payload: { version: 1, website: WID, eventId: 'x', timestamp: 1e12, name: 'E', message: 'm', url: 'u' } }],
  ['error timestamp float', { type: 'error', payload: { version: 1, website: WID, eventId: '11111111-1111-4111-8111-111111111111', timestamp: 1e12 + 0.5, name: 'E', message: 'm', url: 'u' } }],
  ['root string', 'not-an-object'],
  ['root array', [1, 2]],
  ['root number', 5],
  ['root null', null],
];

const out = [];
for (const [name, body] of cases) {
  const response = await fetch(`${REF}/api/send`, {
    method: 'POST',
    headers: { 'content-type': 'application/json', 'user-agent': UA },
    body: JSON.stringify(body),
  });
  const text = await response.text();
  let error = null;
  try {
    error = JSON.parse(text).error ?? null;
  } catch {
    error = { nonJson: text };
  }
  out.push({ name, body, status: response.status, error });
}

const target = resolve(here, '../internal/ingest/testdata/validation_corpus.json');
mkdirSync(dirname(target), { recursive: true });
writeFileSync(target, JSON.stringify(out, null, 1) + '\n');
console.log(`wrote ${out.length} cases to ${target}`);
