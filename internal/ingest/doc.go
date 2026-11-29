// Package ingest implements the collection write path: /api/send, /api/batch,
// /api/p/{slug}, /api/q/{slug} and the shared session/visit derivation.
//
// Everything here is a direct port of:
//
//	src/app/api/send/route.ts, send/request-schema.ts, send/contract.ts
//	src/app/api/batch/route.ts
//	src/app/(collect)/p/[slug]/route.ts, (collect)/q/[slug]/route.ts
//	src/lib/collection-session.ts, src/lib/crypto.ts, src/lib/data.ts,
//	src/lib/detect.ts, src/lib/ip.ts, src/lib/url.ts
//	src/queries/sql/{events,sessions}/*.ts
//
// Parity rules worth remembering:
//   - the zod schema runs before anything else, and its 400 body is the
//     treeified error (`{errors:[],properties:{...}}`) with the exact zod
//     messages, so validation messages are never invented here;
//   - `payload.timestamp` is unix seconds and switches the request to
//     "historical" mode, which disables the 30-minute visit rotation;
//   - the cache token (`x-umami-cache`) is a plain HS256 JWT with `type:cache`;
//     it is trusted for the session but never for the website lookup;
//   - an identified visitor keeps their anonymous session only when the
//     IP/UA fingerprint still matches and no other identity claimed it
//     (tryClaimAnonymousSession, a per-session advisory lock).
package ingest
