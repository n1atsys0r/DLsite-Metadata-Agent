# dlma-api

A small HTTP service that turns a catalogue identifier (for example `RJ01203791`)
into structured JSON metadata.

It exists to separate **scraping** from **local file handling**: this service only
answers questions about a work. Writing `metadata.json`, generating `album.nfo`,
renaming directories, transcoding and tagging all stay in the existing Python
tooling, which can call this API instead of scraping DLsite itself.

## Run it

```sh
make build          # produces bin/dlma-api
./bin/dlma-api      # listens on 127.0.0.1:8787
```

```sh
curl -s 'http://127.0.0.1:8787/v1/works/RJ01203791' | jq .work.title
```

```sh
curl -s 'http://127.0.0.1:8787/v1/works?ids=RJ01203791,BJ01008327' | jq '.items[].work.kind'
```

## Endpoints

| Method | Path | Purpose |
| --- | --- | --- |
| GET | `/v1/works/{id}` | one work |
| GET | `/v1/works?ids=…` | batch, up to 20 identifiers |
| GET | `/v1/genres` | genre table with ja/zh/en names |
| GET | `/healthz` | liveness |

Query parameters: `description=full\|summary\|none`, `raw=1`, `refresh=1`.
See [docs/api.md](docs/api.md) for the full contract.

```sh
curl -s 'http://127.0.0.1:8787/v1/genres?locale=zh&group=adult' | jq '.items[0]'
```

## The genre table

Every tag code with its name in Japanese, Chinese and English, scraped from
DLsite's genre list pages, persisted under `DLMA_CONFIG_DIR`, and refreshed weekly.

It is a separate resource because it is small, shared by every work, and changes a
few times a year — so `work.tag_codes` is the join key rather than the answer:

```sh
curl -s 'http://127.0.0.1:8787/v1/works/RJ01203791?description=summary' | jq '.work.tag_codes'
./bin/dlma-api -genres-refresh   # crawl, guard, write
./bin/dlma-api -genres-check     # inspect what is live and what is pending
```

A refresh fetches only the Japanese pages first and stops there when nothing
changed; it fetches the other two languages only when it did. A page that looks
redesigned, or a change larger than the thresholds allow, is written to
`config/genres.candidate.json` and the live table is left untouched. See
[docs/genre-table.md](docs/genre-table.md) for the full design, the verified page
structure, and the recovery runbook.

## Configuration

Everything is an environment variable; `./bin/dlma-api -h` prints the list with
defaults. The important ones:

| Variable | Default | Meaning |
| --- | --- | --- |
| `DLMA_ADDR` | `0.0.0.0:8787` | listen address (host + port) |
| `DLMA_CACHE_TTL` | `6h` | how long a fetched work stays cached |
| `DLMA_UPSTREAM_RPS` | `2` | source requests per second |
| `DLMA_UPSTREAM_RPM` | `120` | source requests per minute |
| `DLMA_DESCRIPTION` | `full` | default body mode |
| `DLMA_CONFIG_DIR` | `./config` | directory the genre files live in (flat) |
| `DLMA_GENRE_REFRESH` | `168h` | genre re-check interval |
| `DLMA_GENRE_FULL_RESYNC` | `720h` | re-fetch every language after this |
| `DLMA_GENRE_AUTOREFRESH` | `true` | background refresher |
| `DLMA_GENRE_BASE_URL` | — | override the site (testing only) |

## Authentication and exposure

The default bind is `0.0.0.0:8787` — every interface — because a loopback default
would only protect the local case, which has no threat, while forcing every
container deployment to override it. The boundary that matters is the token.

| Variable | Default | Effect |
| --- | --- | --- |
| `AUTH_TOKEN` | — | require `Authorization: Bearer <token>` on every endpoint except `/healthz` |
| `DLMA_ALLOWED_ORIGINS` | — | CORS allow-list, comma separated; unset sends no CORS headers at all |
| `PORT` | — | port only; the bind address still comes from `DLMA_ADDR` |

```sh
AUTH_TOKEN="$(openssl rand -hex 32)" ./bin/dlma-api
```

Without a token the process still starts and logs a warning, because that is a
legitimate local setup. With a token, every request except `/healthz` needs it.

It is one shared secret, not a user system: no accounts, no per-caller quota, no
revocation list, and rotation is a restart. The missing piece for a genuinely
public deployment is per-caller rate limiting, so one caller cannot spend the whole
2 req/s upstream budget.

## Container

`.github/workflows/image.yml` builds and pushes a multi-arch image to GitHub
Container Registry on every push to `main` and every `v*` tag:

```
ghcr.io/<owner>/dlma-api:latest        # default branch only
ghcr.io/<owner>/dlma-api:sha-abc1234   # every build
ghcr.io/<owner>/dlma-api:1.2.3         # from a v1.2.3 tag
```

`linux/amd64` and `linux/arm64`, distroless, non-root, ~17 MB. The genre table is
the only writable path, so mount a volume at `/config`:

```sh
docker run -d --name dlma-api \
  -p 8787:8787 \
  -v dlma-config:/config \
  -e AUTH_TOKEN="$(openssl rand -hex 32)" \
  ghcr.io/<owner>/dlma-api:latest
```

A freshly published GHCR package is private by default: make it public in the
package settings, or `docker login ghcr.io` before pulling.

Two things the image deliberately does not do:

- **It has no `HEALTHCHECK`.** Distroless has no shell or `curl` to run one; point
  the platform's probe at `GET /healthz` instead. It answers in milliseconds even
  during the first genre crawl.
- **It is not horizontally scalable.** The cache, the request coalescing and the
  upstream rate limiter are all per-process, and the genre table is one file on one
  volume. Run exactly one instance; a second one would double the upstream request
  rate and break DLsite's published 2 req/s budget.

The first start on an empty volume fetches the genre table in the background
(~20 s, 13 requests). `/v1/works` is available immediately; `/v1/genres` returns
`503 genre_table_unavailable` until the crawl finishes, and `/healthz` reports
`genres.loaded: false` in the meantime.

## Layout

```
cmd/dlma-api/           process wiring, flags, graceful shutdown
internal/config/        environment → Config
internal/core/          source-agnostic Work model, provider registry, errors
internal/providers/     one package per site (currently dlsite)
internal/genre/         genre table: parsing, guards, persistence, refresh policy
internal/service/       cache-backed Resolver
internal/httpx/         rate-limited, retrying HTTP client
internal/httpapi/       routing, envelopes, middleware
internal/cache/         TTL + LRU + request coalescing
config/                 persisted genre table, flat (git-ignored, rebuildable)
testdata/               synthetic fixtures (no third-party content)
docs/                   API contract, architecture, provider notes, genre table
Dockerfile              two-stage build → distroless
.github/workflows/      CI: vet, tests, race tests, image
```

## Development

```sh
make check    # go vet + go test ./...
make test     # tests only
make build    # binary
```

The Makefile pins `GOMODCACHE`, `GOPATH` and `GOCACHE` into `./.gocache` so the
build never needs to write outside the repository. Tests are fully offline: every
provider and genre test runs against an `httptest` server built from `testdata/`.
The only target that touches the network is `./bin/dlma-api -genres-refresh`.

## Relationship to the Python tooling

The Python tool (`dlsite_metadata_agent/`) lives in a sibling directory and is not
part of this repository. It continues to work on its own. The service deliberately
returns no `metadata.json`-shaped block: shaping the data into a file format is the
consumer's decision. [docs/decoupling.md](docs/decoupling.md) documents the mapping
and sketches a consumer script.
