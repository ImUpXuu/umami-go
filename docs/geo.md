# GeoLite2

The reference resolves a visitor's country/region/city from CDN headers first
(`cf-ipcountry`, `x-vercel-ip-*`, CloudFront, EdgeOne, and `x-umami-client-*` in
cloud mode) and otherwise from a local MaxMind database. Go implements the same
order in `internal/ingest/geo.go`; the database reader is
`internal/ingest/mmdb.go` (pure Go, `oschwald/maxminddb-golang`).

## Where the database lives

Not in the repository. This machine keeps it at:

```
~/workspace/tools/geo/GeoLite2-City.mmdb      # 50 MB, home volume (persists)
```

and the server reads it from `GEOLITE_DB_PATH`. In the container it is mounted
read-only at `/geo` by `deploy/docker-compose.yml`.

Refresh (the redist mirror used by the reference's `build-geo.js`):

```bash
cd ~/workspace/tools/geo
curl -sSL -o GeoLite2-City.tar.gz \
  https://raw.githubusercontent.com/GitSquared/node-geolite2-redist/master/redist/GeoLite2-City.tar.gz
tar xzf GeoLite2-City.tar.gz --strip-components=1 --wildcards '*/GeoLite2-City.mmdb'
rm -f GeoLite2-City.tar.gz
```

## Behaviour

| Situation | Behaviour |
|---|---|
| Provider header present (not `SKIP_LOCATION_HEADERS`) | header wins; region gets the `US-CA` shape |
| Public IP, database configured, record found | country = `country.iso_code` (falling back to `registered_country`), region = `subdivisions[0].iso_code` prefixed with the country, city = `city.names.en` |
| Public IP, database configured, no record | no location, request succeeds |
| Public IP, **no** database | the reference throws; Go reproduces the 500 |
| Private / loopback / invalid IP | never looked up (no database required) |

Verified against the reference on the same database: `8.8.8.8 → US`,
`81.2.69.142 → GB / GB-ENG / Chester`, `223.5.5.5 → CN / CN-ZJ / Hangzhou`,
`10.0.0.1 → none`; `/api/record` and the error path produce the same rows on
both sides.
