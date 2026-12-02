# The genre table

DLsite's genre ("ジャンル") list, scraped once in a while, stored as a local JSON
file, and served with every genre's name in **Japanese, Chinese and English**.

This document records what was verified against the live site, why the scraper is
shaped the way it is, and what to do when it breaks.

Verified on 2026-11-28 against `www.dlsite.com`.

## Why it is a separate table

A work's `tags` carry only the label in the language of the page that was
fetched. To answer "what is this tag called in Chinese?" the service needs the
whole code→names mapping, which is small (385 codes), changes a few times a year,
and is identical for every work. Fetching it per work would be wasteful and
pointless.

So it lives in one file, and `work.tag_codes` gives the join key:

```
GET /v1/works/RJ01203791     → "tags": ["ささやき", …], "tag_codes": ["503", …]
GET /v1/genres?locale=zh     → { "code": "503", "name": "低语", … }
```

## What the source actually looks like

### URLs

```
https://www.dlsite.com/{floor}/genre/list                  Japanese (no parameter)
https://www.dlsite.com/{floor}/genre/list?locale=zh_CN     Chinese
https://www.dlsite.com/{floor}/genre/list?locale=en_US     English
```

`<html lang>` follows: `ja-JP`, `zh-CN`, `en-US`. The scraper checks it, because a
localised page that silently serves the wrong language would be stored as
wrong-language names.

### The four audience tabs

The page has four tabs. Their **floor names** are the reliable identifier:

| Group | Tab floor | Sub-floors |
| --- | --- | --- |
| `all_ages` | `home` | `soft`, `app` |
| `adult` | `maniax` | `books`, `pro`, `appx` |
| `otome` | `girls` | `girls-pro`, `girls-drama` |
| `bl` | `bl` | `bl-pro`, `bl-drama` |

Do not read the tab labels to derive the group. The Chinese page keeps the
**Japanese** tab labels (全年齢 / 成人向け（R18） / 乙女向け/TL / BL); only the
English page translates them (All Ages / Adult / Otome / TL / BL). The floor name
is stable across all three.

All 13 floors return 200 and are crawled.

### DOM contract

```
div.versatility_linklist_wrapper
  ├ h2.versatility_linklist_title      ← category heading, per locale
  └ ul.versatility_linklist            ← the genre list for that heading
       └ li > a[href="…/{floor}/works/genre/=/genre/{code}"]
                              └ name <span class="number">(1,471)</span>
```

That is the entire contract. `internal/genre/parse.go` is the only place that
knows it.

### Traps

**The page lists codes twice.** The category lists above, and a "popular genres"
sidebar under `#slide_keyword`. The sidebar's counts use a bare `<span>`, not
`span.number`, so parsing it as if it were a category list leaks `(9,556)` into
names. The parser reads them separately.

**The sidebar is the only source for some codes.** `491` "女性向け" appears in
`/soft`'s sidebar and nowhere else, in any language. It is therefore carried as
*weak* evidence: it may introduce a code, but it may never rename one, because the
sidebar is not localised the same way (its Chinese labels stay Japanese).

**Code sets differ per language.** Across the 13 floors the union is 385 codes,
but not the same 385:

| Code | ja | zh | en | Note |
| --- | --- | --- | --- | --- |
| `304` おやじ | ✓ | — | — | Japanese list only |
| `027` Teens love | — | ✓ | ✓ | Chinese/English lists only |
| `037` BL/男同性恋 | — | ✓ | ✓ | Chinese/English lists only |
| `327` 女性向漫画 | — | ✓ | ✓ | Chinese/English lists only |

This is why `names`, `categories` and `floors` are all **per-locale maps with
nullable entries** rather than parallel arrays.

**The category tree itself differs.** Japanese has six headings on `home` and
seven elsewhere; Chinese and English have seven and eight, because they split
`キャラクター/衣装` into two headings (角色 + 制服/衣着/职业). A category is
therefore stored per locale, never inferred from a Japanese name.

**Sub-floors are strict subsets of their tab floor — except the sidebar.** All nine
sub-floors were checked: none lists a code its tab floor's category lists omit.
`491` is the one exception, and it comes from the sidebar.

**Not every tag on a work is in the list.** Codes `140 207 120 121 134 114` show up
on works but are absent from every genre list page, though their search pages
still exist. The table is therefore **not** a complete set of tag codes, and
consumers must tolerate a `tag_codes` entry that `/v1/genres` does not know.

**Code form.** URLs use zero-padded three digits (`/genre/001`). `product.json`
gives `id: 1` and `search_val: "001"`; the join key is `search_val`.

**`product.json` localisation is unreliable.** `locale=en_US` and `ko_KR`
translate genre names; `locale=zh_CN`, `zh_TW` and `zh-cn` do **not** (they return
Japanese). Chinese names can therefore only come from the Chinese list page.

## Storage

```
config/genres.json            the live table
config/genres.prev.json       the previous generation (one only)
config/genres.candidate.json  a quarantined refresh, awaiting review
config/genres.lock            cross-process refresh guard
```

The file is UTF-8, two-space indented, with items sorted by numeric code and
floors in canonical order, so a change produces a readable diff. It is the same
shape the API returns, so a local script can read it without the service running.

`config/` is in `.gitignore`: the table is a rebuildable cache, not source.

```jsonc
{
  "schema_version": 1,
  "generated_at": "2026-11-28T15:56:03Z",
  "checked_at":   "2026-11-28T15:56:30Z",   // last time the site was confirmed unchanged
  "last_full_sync_at": "2026-11-28T15:56:03Z",
  "digest": "sha256:f2c3b0fd…",
  "source": { "base_url": "…", "floors": ["home", …], "locales": ["ja","zh","en"] },
  "items": [
    {
      "code": "001",
      "names":      { "ja": "学校/学園", "zh": "学校/学园", "en": "School / Academy" },
      "categories": { "ja": "シチュエーション/系統", "zh": "剧情/系统", "en": "Situations/Tastes" },
      "groups": ["all_ages", "adult", "otome", "bl"],
      "floors": {
        "ja": ["home", "soft", "app", …],
        "zh": ["home", "soft", "app", …],
        "en": ["home", "soft", "app", …]
      },
      "first_seen": "2026-11-28T15:56:03Z"
    }
  ]
}
```

Notes:

- **`digest` excludes timestamps.** Re-checking an unchanged table must not look
  like a change, and the digest backs the HTTP `ETag`.
- **Retirement, not deletion.** A code that disappears from every locale is kept
  with `"retired": true` and a `retired_at`, because works already on disk still
  reference it. It is hidden from `/v1/genres` unless `include_retired=1`.
- **A category may be empty.** `491` has no category heading in any language
  because it only ever appears in a sidebar. Inventing one would make the API lie.
- **A retired entry may carry no names at all** — that is the tombstone case, and
  it is the only shape allowed to have zero locales.

## Refresh policy

The point of the whole design is that a refresh is **cheap when nothing changed**
and **refuses to write when the page looks wrong**.

```
1. fetch the detection locale (DLMA_GENRE_LOCALE_REFRESH, default ja) — 13 pages
2. diff it against the stored table, for that locale only
   └─ unchanged → update checked_at, write, stop.  No zh/en requests.
3. changed → fetch zh and en as well, merge, then apply the thresholds
4. thresholds exceeded → write the result to genres.candidate.json, leave the
   live table untouched
```

Measured on the live site:

| Run | Locales | Requests | Duration |
| --- | --- | --- | --- |
| First (no table) | ja, zh, en | 39 | ~22 s |
| Unchanged | ja | 13 | ~7 s |

`last_full_sync_at` bounds the one blind spot: a rename that only affects the
Chinese or English page is invisible to a Japanese-only diff. Once
`DLMA_GENRE_FULL_RESYNC` (default 30 days) has passed, a refresh fetches all three
languages regardless.

### Structural guards (a bad page never reaches disk)

Each of these fails the page, which fails the refresh, which leaves the file
untouched:

| Guard | Threshold |
| --- | --- |
| `div.versatility_linklist_wrapper` present | required |
| category blocks | ≥ 4 |
| entries per block | ≥ 1 |
| entries per page | ≥ `DLMA_GENRE_PAGE_MIN_ITEMS` (40), ≤ 600 |
| code form | 3–4 digits |
| link floor | must match the page's floor |
| `<html lang>` | must match the requested locale |
| name | non-empty, ≤ 120 runes, no markup, no trailing `(1,471)` |
| duplicate code in two categories | rejected |
| whole-table size | 100–1200 live codes (first run only) |
| whole-table size vs stored | ≥ 60% of the stored table (later runs) |

A required tab floor failing aborts the refresh. A sub-floor or a whole language
failing does not: the previous values for that language are kept and a warning is
reported.

### Change thresholds (a suspicious change is quarantined)

| Condition | Result |
| --- | --- |
| added + removed + renamed ≤ `DLMA_GENRE_MAX_ADDED` (20) and removals ≤ `DLMA_GENRE_MAX_REMOVED_PCT` (10%) | applied |
| either exceeded | quarantined to `genres.candidate.json` |

The first run has no baseline, so only the absolute bounds apply. Afterwards the
stored table's own size is the yardstick: the absolute 100-code floor would reject
a legitimately small deployment and accept a catastrophic shrink, so the relative
floor (`DLMA_GENRE_MAX_SHRINK_PCT`, default 40%) is what protects an established
table.

### When a refresh is quarantined

The live table is unchanged and `/v1/genres` reports the candidate:

```json
"candidate": {
  "count": 385,
  "reason": "61 changes (added 0, removed 0, renamed 61) exceed the limit of 20; …",
  "hint": "review it with `dlma-api -genres-check`, then apply with `dlma-api -genres-promote` …"
}
```

Decide with:

```sh
./bin/dlma-api -genres-check      # what is live, what is pending
diff <(jq -S .items config/genres.prev.json) <(jq -S .items config/genres.candidate.json)
```

Then either apply it:

```sh
./bin/dlma-api -genres-promote    # validates first; refuses a broken candidate
```

or reject it by deleting `config/genres.candidate.json`. Deleting is a complete
rejection: the next refresh starts from the live table again.

## Serving

```
GET /v1/genres?locale=zh&group=adult&floor=maniax&code=001,497
```

| Parameter | Meaning |
| --- | --- |
| `locale=ja\|zh\|en` | adds flattened `name`/`category`; also accepts `zh_CN`, `en_US` |
| `group=` | `all_ages`, `adult`, `otome`, `bl`; repeatable or comma-separated |
| `floor=` | any floor name |
| `code=` | 3–4 digit codes; repeatable or comma-separated, max 100 |
| `include_retired=` | include tombstones |
| `refresh=` | trigger a refresh |
| `wait=` | with `refresh=1`, block until it finishes |

Every item always carries all three languages, so one request seeds a complete
local cache. `ETag`/`If-None-Match` is supported: a consumer can skip rewriting its
copy entirely when the digest matches.

A single unknown `code` is a `404 genre_not_found`; several codes with some unknown
return `200` plus a `missing` list. With no table at all the endpoint returns
`503 genre_table_unavailable` with `Retry-After`.

`/healthz` reports the table's state (never touching the network):

```json
"genres": { "configured": true, "loaded": true, "count": 385, "stale": false,
            "candidate": false, "last_refresh": "unchanged" }
```

## Operating it

```sh
./bin/dlma-api -genres-refresh   # crawl, guard, write; exit 1 on failure/quarantine
./bin/dlma-api -genres-check     # inspect live + candidate
./bin/dlma-api -genres-promote   # apply a reviewed candidate
```

`DLMA_GENRE_BASE_URL` points the crawler at another host. It exists to run the
refresh path against a local server; there is no production reason to set it.

The server refreshes in the background on `DLMA_GENRE_REFRESH` (default weekly,
with jitter), and once at startup if the table is missing or stale. Set
`DLMA_GENRE_AUTOREFRESH=0` to drive it from cron instead.

A refresh shares the process-wide upstream rate budget (2 req/s, 120/min), so a
weekly refresh adds at most ~7 seconds of queueing to concurrent work requests.

## When something breaks

1. **`/v1/genres` returns 503 and the log says the container was not found.**
   The page was redesigned. Fetch it by hand:
   ```sh
   curl -sS 'https://www.dlsite.com/home/genre/list' | grep -c versatility_linklist
   ```
   If the class names changed, update `parse.go`'s selector constants and the
   fixtures in `testdata/genre_list_*.html`. The guards exist so this failure is
   loud and the stored table survives.

2. **The log says the table was quarantined.** Compare the candidate with the live
   table (above). A real catalogue edit of a few names is safe to promote; dozens of
   renames usually mean the markup moved.

3. **`names.zh` is missing for a code that has a Chinese name on the site.** The
   Chinese page probably did not list it during the last full sync. Force one:
   ```sh
   DLMA_GENRE_FULL_RESYNC=0 ./bin/dlma-api -genres-refresh
   ```

4. **A work's tag has no entry in the table.** Expected for the older codes listed
   above; the table is not a complete tag dictionary. The work still carries the
   label in `work.tags`.

5. **The log says the table "shrank".** A page rendered partially. Nothing was
   written. Re-run; if it repeats, the site is serving truncated pages and the
   guard is doing its job.

6. **The file will not load (`schema_version`).** A newer binary wrote it. Do not
   downgrade by hand: the older binary refuses to overwrite an unknown schema
   precisely so this cannot silently lose data.

## Site policy

`llms.txt` allows AI training and commercial use, and asks for 2 requests/second,
120/minute, a 30-second retry after a failure (at most twice), and no retries on
400/401/403/404. `/{floor}/genre/list` is not on the disallowed list. `robots.txt`
additionally carries `Crawl-delay: 10`, which contradicts the per-second figure;
this service follows `llms.txt`, like the rest of the provider, and crawls at most
13 pages per week.
