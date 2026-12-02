# API contract

The service exposes a work resource (single and batch), the genre table, and a
liveness probe. Everything is JSON, UTF-8, and non-ASCII characters are never escaped.

Base URL in development: `http://127.0.0.1:8787`.

## Authentication

The default bind is every interface (`0.0.0.0:8787`), so the token is the actual
boundary between the process and the network. Set `AUTH_TOKEN` to require a shared
bearer credential on every endpoint:

```sh
AUTH_TOKEN="$(openssl rand -hex 32)" ./bin/dlma-api
curl -s -H "Authorization: Bearer …" 'http://127.0.0.1:8787/v1/works/RJ01203791'
```

- Without `AUTH_TOKEN` the service still starts, and logs a warning saying anyone
  who can reach the port can use it. That is a legitimate local setup, not an
  error.
- `GET /healthz` is exempt, so a platform probe that cannot carry a header works.
- A missing, malformed or wrong token all return the same `401` with
  `WWW-Authenticate: Bearer realm="dlma-api"`; the response never distinguishes
  "no token" from "wrong token". Comparison is constant-time and the token is
  never logged.
- It is one shared secret, not a user system: no accounts, no per-caller quota, no
  revocation list. Rotating it means restarting the process.

CORS is closed by default: with no `DLMA_ALLOWED_ORIGINS` the
`Access-Control-Allow-Origin` header is never sent, so a page on another origin
cannot read responses. This is not about secrecy — it stops a random web page you
visit from quietly spending the upstream budget. List the origins that should be
allowed:

```sh
DLMA_ALLOWED_ORIGINS='https://app.example,http://localhost:3000' ./bin/dlma-api
```

A wildcard must be written explicitly as `DLMA_ALLOWED_ORIGINS='*'` and cannot be
mixed with specific origins.

## `GET /v1/works/{id}`

Resolves one identifier.

### Identifier forms

All of these are accepted for the path segment:

| Input | Result |
| --- | --- |
| `RJ01203791` | canonical |
| `rj01203791` | case-insensitive |
| `RJ01203791.html` | file/URL suffix tolerated |
| `https://www.dlsite.com/maniax/work/=/product_id/RJ01203791.html?locale=ja_JP` | URL is parsed |

Prefixes currently understood: `RJ` (doujin), `BJ` (adult comics), `VJ`
(bishoujo games), `RE` (software), each followed by 6–10 digits.

A **bare number** is rejected with `400 invalid_id`. With more sources planned it
would be ambiguous, and guessing is worse than an explicit error.

### Query parameters

| Parameter | Values | Default | Effect |
| --- | --- | --- | --- |
| `description` | `full`, `summary`, `none` | `DLMA_DESCRIPTION` | `full` fetches the rendered page for the long body; `summary` uses only the short blurb; `none` omits both |
| `raw` | `1`/`true`/`0`/`false` | off | Embeds the untouched upstream JSON in `raw` |
| `refresh` | `1`/`true` | off | Bypasses and replaces the cache entry |

Unparsable values (`refresh=maybe`) return `400 bad_request` rather than falling
back silently.

### Response

```jsonc
{
  "schema_version": 1,
  "fetch": {
    "source": "dlsite",
    "source_id": "RJ01203791",
    "fetched_at": "2026-11-28T12:12:05Z",
    "cached": false,
    "sources": ["product.json", "html"]   // which upstream endpoints contributed
  },
  "work": {
    "source": "dlsite",
    "source_id": "RJ01203791",
    "kind": "audio",                       // audio | comic | game | music | other
    "title": "…",
    "creators": {
      "maker": ["…"],                      // circle / publisher / brand
      "voice": ["…"],
      "author": ["…"],                     // comics: the credited author
      "illustration": ["…"],
      "scenario": ["…"],
      "music": ["…"],
      "other": ["…"]
    },
    "released_at": "2024-06-13",
    "series": "…",
    "adult": true,
    "summary": "…",                        // short blurb from the catalogue record
    "description": "…",                    // long body, possibly multi-paragraph
    "description_source": "html",          // html | summary | (absent)
    "sections": [                          // titled blocks of the long body
      { "title": "☆設定", "text": "…" }
    ],
    "tags": ["…"],                         // catalogue genre names, source order
    "tag_codes": ["057", "503"],           // same genres as codes, index-aligned
    "work_type": { "code": "SOU", "label": "ボイス・ASMR" },
    "file_type": "WAV",
    "translations": [
      { "id": "RJ01203791", "language": "ja", "label": "日本語", "is_self": true },
      { "id": "RJ01211923", "language": "zh-Hans", "label": "簡体中文", "is_self": false }
    ],
    "urls": { "page": "https://www.dlsite.com/maniax/work/=/product_id/RJ01203791.html" },
    "cover": { "url": "https://img.dlsite.jp/…_img_main.jpg", "width": 560, "height": 420 },
    "samples": [ { "url": "https://img.dlsite.jp/…_smp1.jpg", "width": 2000, "height": 1500 } ],
    "stats": {
      "rating_avg_2dp": 4.5,
      "rating_histogram": { "5": 805, "4": 113 },
      "price_official": 1540,
      "price_current": 154
    },
    "extra": {                             // provider-specific identifiers
      "site_id": "maniax",
      "maker_id": "RG59891",
      "series_id": "SRI0000040482",
      "page_number": 195,                  // comics only
      "is_translation": true,              // translated editions only
      "original_work_id": "RJ01677732",
      "warnings": ["description_unavailable"]
    }
  },
}
```

Notes on specific fields:

- **`adult`** comes from the catalogue's age category, not from parsing an age
  label string.
- **`cover.url` and `samples[].url`** are always absolute. The source returns
  protocol-relative URLs (`//img.dlsite.jp/…`) which are upgraded to `https:`.
- **`stats`** are informational and move with the source's own cache window.
  `rating_avg_2dp` is normalised from the upstream "stars × 10" encoding.
- **`extra.warnings`** appears when a non-fatal degradation happened, for example
  the page fetch failed and the body fell back to the summary.
- **`extra`** is always present, possibly empty, so clients never need a null
  check.
- **`tag_codes`** is index-aligned with `tags` and is the join key for
  `/v1/genres`. A slot is an empty string when the source did not provide a code
  for that genre, so the two slices never shift relative to each other.
- **`sections`** is omitted when the body has no titled blocks.

### The response is not shaped for any one consumer

There is no `metadata.json`-shaped block. The service returns the catalogue data;
mapping it onto a file format (which keys, which null cases, short blurb vs long
body) belongs to the consumer that owns that file. `docs/decoupling.md` shows the
mapping for the Python tooling's `metadata.json`.

## `GET /v1/works?ids=…`

Resolves up to **20** identifiers. Both comma-separated and repeated `ids`
parameters work. Duplicates are collapsed.

```json
{
  "schema_version": 1,
  "items": [ /* full single-work responses, in request order */ ],
  "errors": {
    "bad-id": { "error": { "code": "invalid_id", "message": "…", "detail": { … } } }
  }
}
```

- Partial success returns `200`; each failure is keyed by the identifier as it was
  **requested**.
- If every identifier fails, the status mirrors the most relevant failure
  (`400` for malformed input, `404` when works are simply missing, `502` when the
  source is down).
- Ordering follows the request, with failures omitted from `items`.

## `GET /v1/genres`

The genre table: every tag code with its name in Japanese, Chinese and English.
It is scraped rarely and persisted locally, so this endpoint is served from memory
and never contacts the source.

```jsonc
{
  "schema_version": 1,
  "generated_at": "2026-11-28T15:56:03Z",
  "freshness": {
    "checked_at": "2026-11-28T15:56:30Z",
    "age_seconds": 27,
    "stale_after_seconds": 604800,
    "stale": false,
    "last_full_sync_at": "2026-11-28T15:56:03Z"
  },
  "source": { "base_url": "https://www.dlsite.com", "floors": ["home", …], "locales": ["ja","zh","en"] },
  "digest": "sha256:f2c3b0fd…",
  "count": 385,
  "items": [
    {
      "code": "001",
      "name": "学校/学园",                 // follows ?locale=, falls back to ja
      "category": "剧情/系统",
      "groups": ["all_ages", "adult", "otome", "bl"],
      "names":      { "ja": "学校/学園", "zh": "学校/学园", "en": "School / Academy" },
      "categories": { "ja": "シチュエーション/系統", "zh": "剧情/系统", "en": "Situations/Tastes" },
      "floors": { "ja": ["home", …], "zh": ["home", …], "en": ["home", …] }
    }
  ],
  "missing": ["999"],                     // only when ?code= was used
  "candidate": { … },                     // only when a refresh is quarantined
  "refresh": { … },                       // only for ?refresh=1
  "warnings": ["…"]
}
```

### Query parameters

| Parameter | Values | Effect |
| --- | --- | --- |
| `locale` | `ja`, `zh`, `en` (also `zh_CN`, `en_US`) | fills the flattened `name`/`category` |
| `group` | `all_ages`, `adult`, `otome`, `bl` | filter; repeatable or comma-separated |
| `floor` | any of the 13 floor names | filter |
| `code` | 3–4 digits | look up specific codes; max 100 |
| `include_retired` | `1`/`true` | include codes the catalogue dropped |
| `refresh` | `1`/`true` | trigger a refresh |
| `wait` | `1`/`true` | with `refresh=1`, block until it finishes |

### Notes

- **Every item carries all three languages**, so one request can seed a complete
  local cache. `name`/`category` are a convenience projection.
- **A locale may be absent** for a code. `304 おやじ` is listed only in Japanese;
  `027`, `037` and `327` only in Chinese and English. `name` falls back to the
  Japanese value; `names.ja` may itself be absent for those codes.
- **`category` may be an empty string.** `491 女性向け` is listed only in a page's
  sidebar, which has no category heading in any language.
- **The table is not a complete tag dictionary.** Some codes on works
  (`140`, `207`, `120`, `121`, `134`, `114`) appear on no genre list page at all,
  so a `work.tag_codes` entry can be absent here.
- **`ETag`/`If-None-Match`** is supported; a matching conditional request returns
  `304` with no body.
- **Retired codes** are hidden unless `include_retired` is set. They are kept
  rather than deleted because works already on disk reference them.
- **A quarantined refresh** appears under `candidate` and leaves `items`
  untouched; see [genre-table.md](genre-table.md) for how to resolve it.

### Errors

| HTTP | `code` | When |
| --- | --- | --- |
| 400 | `bad_request` | an unparsable parameter |
| 404 | `genre_not_found` | a single `code` that the table does not contain |
| 503 | `genre_table_unavailable` | no table has been built yet; carries `Retry-After` |

## `GET /healthz`

```json
{
  "status": "ok",
  "version": "dev",
  "schema_version": 1,
  "genres": {
    "configured": true,
    "loaded": true,
    "count": 385,
    "generated_at": "2026-11-28T15:56:03Z",
    "checked_at": "2026-11-28T15:56:30Z",
    "stale": false,
    "digest": "sha256:f2c3b0fd…",
    "last_refresh": "unchanged",
    "candidate": false
  }
}
```

Never contacts the source. The `genres` block is what a monitor alerts on: `loaded:
false` means no table yet, `candidate: true` means a refresh needs review.

## Errors

Every failure uses one envelope:

```json
{
  "error": {
    "code": "work_not_found",
    "message": "no work matches this identifier at the source",
    "detail": { "source": "dlsite", "id": "RJ99999999" }
  }
}
```

| HTTP | `code` | When |
| --- | --- | --- |
| 400 | `invalid_id` | identifier cannot be routed |
| 400 | `bad_request` | malformed query parameter, or `ids` missing |
| 400 | `too_many_ids` | more than 20 identifiers in one batch |
| 401 | `unauthorized` | `AUTH_TOKEN` is set and the request carries no valid bearer token |
| 404 | `genre_not_found` | a single `code` the genre table does not contain |
| 503 | `genre_table_unavailable` | the genre table has not been built yet |
| 404 | `work_not_found` | the source was reached but has no such work |
| 502 | `upstream_error` | source unreachable, unparsable, or retries exhausted |
| 504 | `upstream_timeout` | source did not answer in time |
| 503 | `busy` | the rate budget could not be acquired |
| 500 | `internal_error` | anything unanticipated; the cause is logged, not returned |

`code` is the stable part of the contract — match on it, not on `message`.

## Behaviour worth knowing

- **Caching.** Entries live for `DLMA_CACHE_TTL` (default 6h) and the response
  reports `fetch.cached`. Concurrent requests for the same identifier share one
  upstream round trip.
- **Not-found is never cached**, so a newly published work appears immediately.
- **`raw=1` bypasses the cache** in both directions: it always re-fetches and
  never stores, so it cannot bloat the cache with 66 KB payloads.
- **Upstream rate.** Requests are throttled to `DLMA_UPSTREAM_RPS` (2/s) and
  `DLMA_UPSTREAM_RPM` (120/min) across the whole process, matching the source's
  published crawling terms.
- **Retries.** Only 5xx, 429 and transport errors are retried (2 attempts, 30 s
  backoff). 400/401/403/404 are returned immediately and never retried.
- **Degradation.** If the detail page fails, the work is still returned with
  `description_source: "summary"` and a warning — a page outage never turns a
  resolvable work into an error.
