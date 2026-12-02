# Architecture

## The problem this solves

The original tool does three unrelated jobs in one process:

1. fetch metadata for a work from DLsite,
2. write it into the work's directory (`metadata.json`, `album.nfo`) and rename
   the directory,
3. transcode audio and embed tags.

Only (1) needs the network, changes frequently, and is worth sharing. (2) and (3)
are local file operations that depend on the consumer's directory layout. Coupling
them means every metadata change forces a release of the file tooling, and the
file tooling cannot run without hitting DLsite.

This service is (1) alone, behind HTTP. Consumers decide what to do with the
result.

## Shape

```
            ┌──────────────┐
  HTTP  ──▶ │  httpapi     │  routing, envelopes, middleware
            └──────┬───────┘
                   │ core.Resolver
            ┌──────▼───────┐
            │  service     │  cache policy, request coalescing
            └──────┬───────┘
                   │ core.Provider
            ┌──────▼───────┐
            │  providers   │  dlsite today; one package per site
            └──────┬───────┘
                   │ httpx.Client
            ┌──────▼───────┐
            │  httpx       │  rate budget, retries, timeouts
            └──────────────┘
```

A second, independent path serves the genre table. It has its own layers because
its lifecycle is different — it is scraped rarely, persisted, and must never
overwrite good data with a bad parse:

```
            ┌──────────────┐
  HTTP  ──▶ │  httpapi     │  GET /v1/genres
            └──────┬───────┘
                   │ genre.Refresher (immutable snapshot)
            ┌──────▼───────┐
            │  genre       │  table, parser, guards, persistence, refresh policy
            └──────┬───────┘
                   │ httpx.Client (shared rate budget)
```

`core` sits underneath all of them and holds the `Work` model, the `Provider`
interface, the registry, and the error types. It imports nothing but the standard
library, so a new provider can be added without touching the HTTP layer, and the
HTTP layer never learns a site's name.

## Decisions and why

### The source's JSON endpoint is the primary source, the page is an enrichment

`/{floor}/api/=/product.json?workno={ID}` returns a complete catalogue record
(title, maker, creators with roles, genres, series, release date, age category,
language editions, cover and sample images, pricing, rating) in about 8 KB
compressed. Parsing it is a `json.Unmarshal` call with no DOM assumptions, no
localised labels, and no regex.

The rendered page is still needed for one thing: the long-form body text, which
the JSON only provides as a short `intro_s` blurb. So the page is fetched **only**
when `description=full`, and its failure degrades rather than fails.

This is why the service was written fresh rather than ported: the old scraper's
job was to reconstruct structured data from HTML. That work is now unnecessary for
everything except body text.

### One request for a summary, two for the full body

`description=summary` and `description=none` never fetch the page. Callers that
only need titles and tags — the common case — pay one upstream request instead of
two. This is both faster and gentler on the source.

### The output model is source-agnostic

`core.Work` does not mirror any vendor's schema. It has `creators` grouped by
role, a `kind` enum, absolute URLs, and an `extra` map for whatever the caller may
need to build a follow-up request. DLsite's 255-field payload is mapped into it;
the raw payload is never the contract.

Adding a second site means implementing three methods and writing a mapping
function. Nothing else changes.

### No file-format projection in the response

The service answers questions about a work; it does not produce
`metadata.json`. That object is a local artefact whose key set, null cases and
choice of short blurb over long body are decisions of whoever owns the file, and
an earlier `legacy.metadata` block (a projection of `work` onto the old Python
shape) was removed for that reason: it hard-coded one consumer's format into the
contract and had to be kept byte-compatible forever. The mapping is now an
explicit few lines in the consumer, documented in
[decoupling.md](decoupling.md).

### The rate budget is process-wide

DLsite publishes two limits (2 requests/second, 120/minute). Both are enforced by
a single `httpx.Limiter` shared by every handler, because the limits apply to the
crawler as a whole. Two gates are needed: a token bucket tuned to the per-second
figure can exceed the per-minute one during a burst.

Retry policy follows the source's published terms: retry 5xx/429 with a 30-second
backoff, never retry 4xx. A retry that would not fit in the caller's remaining
deadline is skipped instead of sleeping into a timeout.

### Caching is about protecting the source, not about speed

The scarce resource is the upstream rate budget. So the cache does three things
beyond storing values:

- concurrent misses for the same key **coalesce** into one upstream call,
- **not-found is never cached**, so newly published works appear immediately,
- `raw=1` **bypasses** the cache in both directions, so the debugging path cannot
  fill memory with 66 KB payloads.

### The genre table is guarded, not just parsed

The genre list is a human-facing page, not an API. When it is redesigned, a naive
scraper does not fail — it happily returns a smaller, differently-named catalogue
and overwrites the good one. Three independent defences sit between the page and
the file:

1. **Structural guards.** The container, the category blocks, the link shape, the
   floor in each link, the `<html lang>`, and per-page entry counts are all checked.
   A page that does not match is rejected outright.
2. **Change thresholds.** Even a well-formed page can be wrong (a partial render, a
   locale swap). A refresh that would add, remove or rename more than 20 codes, or
   lose more than 10% of the table, is written to `genres.candidate.json` and the
   live table is left alone.
3. **A digest that ignores timestamps.** "We looked and nothing changed" updates
   `checked_at` only, so an unchanged weekly refresh produces a byte-identical
   entry set and a stable ETag.

The same bias shows in the refresh cost: only the detection locale is fetched
first, and the other two are fetched only when that one changed. A weekly refresh
is 13 requests, not 39.

### Retirement instead of deletion

A genre code that disappears is marked `retired`, not removed. Works already on
disk still reference it, and a code that comes back must be restored rather than
re-added so its history survives. This is the same reasoning that keeps
the genre table a cached copy rather than a second source of truth: one owner of
the data, no drift.

### Errors are typed once

Providers translate their failures into `*core.APIError` values carrying a stable
`code` and an HTTP status. The HTTP layer maps that to a response and decides
whether to log (5xx) or not (4xx). An unexpected error becomes `internal_error`
with its cause withheld from the response and logged instead.

## The one exception to "the service never writes files"

`docs/decoupling.md` states that the service answers questions and never writes
files. The genre table is a deliberate, narrow exception:

- it writes **only** inside `DLMA_CONFIG_DIR` (default `./config`), never into a work
  directory and never user content;
- what it writes is a rebuildable cache of public catalogue data, not state that
  cannot be recreated;
- the exception exists because the anti-pollution comparison needs a persistent
  baseline, and only the process that can reach the source can maintain one.

Every write is atomic (temporary file, `fsync`, rename) and keeps one previous
generation, so a crash or a full disk leaves the old table readable.

## Adding a provider

1. Create `internal/providers/<site>/` with `Provider` implementing
   `Name() string`, `Supports(id string) bool`, `Fetch(ctx, id) (*core.Work, error)`.
2. Optionally implement `FetchWithOptions(ctx, id, core.FetchOptions)` and a
   `Name()`-returning constructor; `service.OptionProvider` detects it, so the
   description mode and `raw` work automatically.
3. Translate its errors into `core.NewNotFound` / `core.NewUpstream` /
   `core.NewUpstreamTimeout`. Never leak a raw error.
4. Register it in `cmd/dlma-api/main.go` — one line, after the existing ones.
5. Add `testdata` fixtures and a table test over the mapping. Never call the real
   site from a test.

Identifier routing is prefix-based and ordered: the first provider whose
`Supports` returns true wins. If two sites could share a prefix, the provider must
disambiguate in `Fetch`; the registry does not guess.

## Exposing the service

The bind default is every interface, so the token is what separates the process
from the network. `AUTH_TOKEN` enables a constant-time bearer check that exempts
`/healthz` so a platform probe still works; without it the process starts and warns
rather than silently serving anyone who can reach the port. A loopback default was
considered and rejected: it protects only the local case, which has no threat, and
breaks every container deployment that would have to override it anyway.

CORS is closed unless `DLMA_ALLOWED_ORIGINS` lists origins. That is not
confidentiality — the data is public catalogue metadata — it stops a page on
another origin from quietly spending the upstream budget.

A shared token is the right ceiling here: one deployment, one operator. It is
deliberately not a user system, and anything beyond it belongs in front of the
service (a reverse proxy, Cloudflare Access, a private network).

Still outstanding for a genuinely public deployment:

- per-caller rate limiting above the shared upstream budget, so one caller cannot
  starve the rest;
- a shared cache (Redis) if more than one instance runs, since the in-process cache
  and limiter are per-process and would otherwise multiply the upstream load —
  today the deployment must stay at a single replica.

## Testing strategy

Tests never touch the network. Provider behaviour is exercised against an
`httptest.Server` built from synthetic fixtures in `testdata/`; the HTTP contract
is exercised against a fake resolver. Cross-package tests wire a real provider
over a fake upstream into the real handler so the two halves cannot drift on the
wire format.

The cache and limiter have `-race` tests, and both have needed them: the race
detector caught a coalescing bug that handed waiters a zero value, and an unlocked
limiter that was being shared across goroutines.
