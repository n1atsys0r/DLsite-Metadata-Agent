# DLsite provider notes

This file records what was verified against the live site and why the provider is
built the way it is. It is the reference for the day something breaks.

Verified on 2026-11-28 against `www.dlsite.com`.

## Endpoints

### Catalogue record (primary source)

```
GET https://www.dlsite.com/{floor}/api/=/product.json?workno={ID}
```

Returns a JSON **array with one element**. Observed size: 19–130 KB uncompressed,
about 8 KB gzip.

| Property | Observation |
| --- | --- |
| Parameter name | `workno`. `product_id=` returns **50 unrelated records**; `workno=A,B` returns `[]`. Getting this wrong silently produces garbage. |
| Floor prefix | Irrelevant. `BJ…` and `VJ…` resolve correctly under `/maniax/`. The real floor is in the response's `site_id`. |
| Unknown ID | `200` with `[]`. There is no status code to key on. |
| Lower-case ID | `[]`. The identifier must be upper-cased first. |
| Headers | No User-Agent validation observed. `cache-control: max-age=60`, behind Cloudflare. |

### Rendered page (body text only)

```
GET https://www.dlsite.com/{site_id}/work/=/product_id/{ID}.html?locale=ja_JP
```

| Property | Observation |
| --- | --- |
| `locale=ja_JP` | Pins the Japanese edition. Without it, some works serve a machine-translated page whose field labels are localised. |
| Floor | Must match `site_id` from the record. `/maniax/` for a `books` work 301-redirects. |
| Redirects | A translated child work 302-redirects to its parent (`RJ01723457` → `RJ01722730?translation=…`). The requested ID is kept as `source_id` regardless. |
| Body markup | `section.c-productContent` → `h3.headline__title` (optional heading) and `div.c-productContent__text` (body). |
| Sections | Variable: 1 for comics, 4–6 for audio, up to 24 for games. Image-only sections have no `__text`. |

### Not used

`/{floor}/product/info/ajax?product_id={ID}` returns live sales and rating counts
(downloads, review count, points). It is deliberately out of scope: those fields
change constantly and are not metadata. `product.json` already carries a rating
histogram and prices.

## Field mapping

| `core.Work` | Source | Notes |
| --- | --- | --- |
| `title` | `work_name` → `work_name_masked` → `product_name` | First non-empty wins |
| `kind` | `site_id`, then `work_type`, then `work_type_string` | `books`→comic, `pro`→game, `SOU`→audio, `MNG`→comic, `ADV`/`SLN`/`RPG`→game |
| `creators.maker` | `maker_name` | Circle for doujin, publisher for comics, brand for games |
| `creators.voice` | `creaters.voice_by[].name` | |
| `creators.illustration` | `creaters.illust_by[].name` | |
| `creators.scenario` | `creaters.scenario_by[].name` | |
| `creators.author` | `creaters.created_by[]`, plus `author[]`/`authors[]` | Comics keep authors in the `author` array, not in `creaters` |
| `released_at` | `regist_date` | `"2024-06-13 00:00:00"` → `"2024-06-13"` |
| `series` | `series_name` | |
| `adult` | `age_category_string == "adult"` (or `age_category == 3`) | |
| `summary` | `intro_s` | Short blurb, 25–210 characters |
| `description` | page sections | Long body; falls back to `summary` |
| `tags` | `genres[].name` | Source order kept |
| `tag_codes` | `genres[].search_val`, else `id` | Index-aligned with `tags`; the join key for `/v1/genres` |
| `work_type` | `work_type` + `work_type_string` | |
| `file_type` | `file_type_string` | |
| `translations` | `language_editions[]` | Language codes mapped to BCP 47 |
| `cover` | `image_main.url` + `width`/`height` | Protocol-relative URL upgraded to `https:` |
| `samples` | `image_samples[]` | |
| `stats.rating_avg_2dp` | `rate_average_star / 10` | Field is rating × 10, not a 2-dp average |
| `stats.rating_histogram` | `rate_count_detail` | |
| `stats.price_*` | `price`, `official_price` | |
| `extra.page_number` | `page_number` | Comics only |
| `extra.original_work_id` | `translation_info.original_workno` | Translated editions only |

## Traps

### Type inconsistency

The same field is not always the same JSON type:

- `page_number` is `"195"` (a **string**) for comics and absent elsewhere.
- `rate_average_star` is normally a number, but has been seen as a string.

Decoding these strictly fails the entire response over a field that is not even
required. `FlexInt` decodes number-or-numeric-string and leaves the field unset on
anything else. This was found by a live request to a comic work, which returned
`502 upstream_error` until fixed.

### `creaters` is polymorphic

```jsonc
// audio / voice works
"creaters": { "voice_by": [...], "illust_by": [...] }

// comics and software
"creaters": []
```

Decoding into a map fails on the array form. The provider tries an object first,
then a slice, and treats a malformed value as "no roles" rather than an error —
`maker_name` and `author` still carry what matters.

### Placeholder records

Some identifiers answer with a record that has no `workno` and no `work_name`,
only prices and a synthetic title. The provider treats that as not-found rather
than producing a work with an empty title.

### `intro` is always null

`intro`, `intro_masked`, `introductions` and `introductions_masked` were `null` in
every work sampled (audio, comic, game, all-ages, translated). The long body only
exists on the page. Do not expect a JSON field to appear here in future without
re-verifying.

### `genres[]` carries three forms of the same genre

```jsonc
{ "name": "ささやき", "id": 503, "search_val": "503", "name_base": "ささやき" }
```

`id` is a number and `search_val` is the zero-padded three-digit code the site uses
in URLs. They describe the same genre, but only `search_val` matches the genre list
pages (`/genre/001` versus `id: 1`), so `tag_codes` is built from `search_val` and
falls back to padding `id`.

`name` is localised by `?locale=`: `en_US` and `ko_KR` translate it, while
`zh_CN`, `zh_TW` and `zh-cn` do **not** (they return Japanese). Chinese names
therefore have to come from the Chinese genre list page, which is what
`internal/genre` does.

A genre whose name is blank is dropped by `tags` and `tag_codes` together, and a
genre with no usable code keeps an empty slot in `tag_codes`, so the two slices
never shift relative to each other.

### Percentage-encoded content

Titles and bodies contain full-width characters, `≪≫`, emoji and occasional
combining marks. The service normalises whitespace but never trims titles or
transliterates. Filename sanitisation is the consumer's job, not the API's.

## Site policy

`https://www.dlsite.com/robots.txt` and `/llms.txt` state:

- allow AI training and commercial use,
- **2 requests/second, 120 requests/minute**,
- retry a failed request after 30 seconds, at most twice,
- **do not retry** 400, 401, 403, 404,
- do not fetch `/*module`, `/*action`, `/*adultcheck/`, `/*/mypage`, `/*/cart` and
  a short list of others.

The provider's defaults follow these exactly. `product.json` is not on the
disallowed list.

## When something breaks

1. Fetch the record by hand and check it still has `workno` and `work_name`:
   ```sh
   curl -sS 'https://www.dlsite.com/maniax/api/=/product.json?workno=RJ01203791' | head -c 400
   ```
2. If the tags look right but `tag_codes` is empty, the record's `genres[]` lost its
   `search_val`/`id` fields. Check one record by hand:
   ```sh
   curl -sS 'https://www.dlsite.com/maniax/api/=/product.json?workno=RJ01203791' | jq '.[0].genres[0]'
   ```
3. If the record is fine but the body is missing, check the page markup: is
   `section.c-productContent` still there? `description_source` in the response
   will say `summary` with a `description_unavailable` warning when extraction
   returned nothing.
4. If a field moved, add it to `productRecord` in `product.go` and map it in
   `mapping.go`. Keep `testdata/product_*.json` in step with the real shape —
   including the type quirks above.
