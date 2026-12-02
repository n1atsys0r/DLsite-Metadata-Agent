# Decoupling the API from local file handling

The service answers questions about a work and about the genre catalogue. It never
writes files **except** the genre table cache inside `DLMA_CONFIG_DIR`, which is a
rebuildable copy of public data (see [genre-table.md](genre-table.md)). It never
writes into a work directory. This document
describes how the existing Python tooling (or a replacement script) consumes it to
do the local work, and what was deliberately left out.

Nothing here is implemented in this repository yet. The point is that the contract
already supports it, so the consumer can be written later without changing the
API.

## What moved where

| Job | Before | Now |
| --- | --- | --- |
| Fetching metadata from DLsite | `dlma.scraper.dlsite` (HTML regex + BeautifulSoup) | `GET /v1/works/{id}` |
| Writing `metadata.json` | `dlma.pipeline.scrape_pipeline` → `fs.save_metadata` | consumer |
| Writing `album.nfo` | `dlma.metadata.nfo` | consumer (module unchanged, still usable) |
| Renaming the work directory | `dlma.fs.rename_work_dir` | consumer (module unchanged, still usable) |
| Downloading `cover.jpg` | `dlma.scraper.dlsite.download_cover` | consumer, using `work.cover.url` |
| Transcoding / tagging | `dlma.audio.*` | unchanged, out of scope |
| Genre code → ja/zh/en names | not done before (only the fetched page's language) | `GET /v1/genres`, or `work.tag_codes` joined locally |

The three local Python modules (`metadata/nfo.py`, `fs.py`, `audio/`) do not depend
on the scraper. A consumer script can import them as-is.

## Shaping the response (the consumer's job)

The API returns one shape: `work`, the source-agnostic model. It does **not**
ship a projection onto `metadata.json`, because that file is a local artefact
owned by the consumer — its key set, its null cases and its choice between the
short blurb and the long body are file-format decisions, not catalogue facts.

So the "write metadata.json" step is a small, explicit mapping in the consumer:

```python
import json, urllib.request

resp = json.load(urllib.request.urlopen("http://127.0.0.1:8787/v1/works/RJ01203791"))
work = resp["work"]

metadata = {
    "subtitle":      work["source_id"],
    "title":         work["title"],
    "authors":       work["creators"]["maker"],
    "narrators":     work["creators"]["voice"],
    "publishedYear": work["released_at"][:4],
    "publishedDate": work["released_at"],
    "description":   work["summary"],
    "genres":        work["tags"],
    "series":        work["series"] or None,
    "explicit":      work["adult"],
}

with open("metadata.json", "w", encoding="utf-8") as f:
    json.dump({"metadata": metadata}, f, indent=2, ensure_ascii=False)
```

`fs.load_metadata` reads that back without modification, so `transcode` and the
existing tests keep working.

### Field correspondence

| `metadata.json` key | `work` | Note |
| --- | --- | --- |
| `subtitle` | `source_id` | the identifier, as the old code stored it |
| `title` | `title` | |
| `authors` | `creators.maker` | circle only, matching the old behaviour |
| `narrators` | `creators.voice` | |
| `publishedYear` | first 4 chars of `released_at` | |
| `publishedDate` | `released_at` | |
| `description` | `summary` | **not** `work.description` — see below |
| `genres` | `tags` | |
| `series` | `series`, or `null` | |
| `explicit` | `adult` | |

`description` maps to `summary` on purpose. The old scraper sourced it from
`og:description`, which is DLsite's short blurb. Writing the long body there would
change what existing NFO files and M4B comment tags contain. A consumer that wants
the long body can read `work.description` (or `work.sections`) explicitly.

Two invariants the consumer should preserve, because the Python reader relies on
them: list fields are always arrays (`[]`, never `null`), and `series` is the only
nullable field.

## A consumer script, sketched

This is the shape a `tools/apply_metadata.py` would take. It is not shipped,
because the right structure depends on the directory layout in use.

```python
"""Fetch metadata for a work directory from dlma-api and apply it locally."""
import json, sys, urllib.error, urllib.request
from pathlib import Path

API = "http://127.0.0.1:8787"
RJ = "RJ01203791"                     # or parse from the directory name

def fetch(rj: str, *, description: str = "summary") -> dict:
    url = f"{API}/v1/works/{rj}?description={description}"
    try:
        with urllib.request.urlopen(url, timeout=30) as r:
            return json.load(r)
    except urllib.error.HTTPError as e:
        body = json.load(e)
        raise SystemExit(f"{e.code} {body['error']['code']}: {body['error']['message']}")

def to_metadata(work: dict) -> dict:
    return {
        "subtitle":      work["source_id"],
        "title":         work["title"],
        "authors":       work["creators"]["maker"],
        "narrators":     work["creators"]["voice"],
        "publishedYear": work["released_at"][:4],
        "publishedDate": work["released_at"],
        "description":   work["summary"],
        "genres":        work["tags"],
        "series":        work["series"] or None,
        "explicit":      work["adult"],
    }

def apply(work_dir: Path, response: dict) -> None:
    work = response["work"]

    # 1. metadata.json — the consumer owns this shape
    (work_dir / "metadata.json").write_text(
        json.dumps({"metadata": to_metadata(work)}, indent=2, ensure_ascii=False),
        encoding="utf-8",
    )

    # 2. cover — the API gives an absolute URL; downloading is the caller's job
    cover = work.get("cover")
    if cover and not (work_dir / "cover.jpg").exists():
        with urllib.request.urlopen(cover["url"], timeout=60) as r:
            data = r.read()
        if data.startswith(b"\xff\xd8\xff") and data.endswith(b"\xff\xd9"):
            (work_dir / "cover.jpg").write_bytes(data)

    # 3. album.nfo / directory rename — reuse the existing modules
    # from dlma.metadata.nfo import write_nfo
    # from dlma.fs import rename_work_dir
    # from dlma.models import WorkMetadata
    # meta = WorkMetadata.from_flat_dict(to_metadata(work))
    # write_nfo(work_dir, meta)
    # rename_work_dir(work_dir, meta)
```

Design notes for whoever writes it:

- **Do not retry `work_not_found`.** A 404 means the identifier is wrong; retrying
  will not help. Retry `502`/`504`/`503` with backoff instead.
- **Send `description=summary` unless the long body is wanted.** It halves the
  upstream cost and the long body is rarely written into tags.
- **Use `refresh=1` only for intentional re-scrapes.** The default 6-hour cache
  makes a bulk run over an existing library cheap.
- **Batch carefully.** `/v1/works?ids=` accepts 20 at a time, but the service
  serialises upstream calls to respect DLsite's 2 req/s. A 1000-work backfill takes
  minutes, not seconds — that is intended.
- **Trust `work.kind`** rather than re-deriving from `work_type`: it is the stable
  abstraction across sites.
- **Join `work.tag_codes` against `/v1/genres` to translate tags.** `work.tags` only
  carries the language of the page that was fetched. Fetch the genre table once, key
  it by `code`, and localise every tag. Cache it: it changes a few times a year, and
  the response carries an `ETag` so a conditional request is free.
- **Expect a `tag_codes` entry that the genre table does not know.** The list pages
  do not cover every historical tag code; fall back to `work.tags` for those.

## What the API deliberately does not do

- **It does not download or cache cover images.** It returns absolute URLs.
  Downloading is a file operation, and a service that writes files needs a place to
  write them — scope that does not belong here.
- **It does not write `album.nfo`.** NFO is a Kodi/Audiobookshelf-specific format
  and belongs with the file layout, not the catalogue.
- **It does not sanitise filenames.** The rules (NFC normalisation, byte-length
  truncation, character substitution) are filesystem concerns. `dlma.fs` already
  implements them well.
- **It does not transcode or tag.**
- **It does not remember what was already applied.** No state, no database. A
  consumer that needs idempotence compares the object it would write with the
  existing `metadata.json`.

## Migrating incrementally

The two systems can run side by side indefinitely:

1. Keep `dlma scrape` working as today.
2. Add the consumer script behind a flag (`--from-api`).
3. Compare the `metadata.json` produced by both paths for a sample of works. They
   should differ only where the API recovers fields the old scraper missed (for
   example, authors on comic works, which the old regex never extracted).
4. Flip the default once the comparison is clean.

The old scraper can be retired without touching the audio, tagging or filesystem
modules.
