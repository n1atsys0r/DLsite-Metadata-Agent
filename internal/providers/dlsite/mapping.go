package dlsite

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/rosystain/dlma-api/internal/core"
)

// Description modes are defined in core so every provider and the HTTP layer
// agree on the same three values.
const (
	DescriptionFull    = core.DescriptionFull
	DescriptionSummary = core.DescriptionSummary
	DescriptionNone    = core.DescriptionNone
)

// buildWork converts one product.json record (plus, optionally, the parsed work
// page) into the source-agnostic model.
//
// requestedID is the identifier the caller asked for. It is kept as the work's
// source_id even when the page redirected to a parent work, matching the rule
// the Python scraper settled on: the stored product id is the one that was
// requested, not the one the Japanese edition happens to use.
func buildWork(rec *productRecord, page *pageContent, requestedID string, mode string) *core.Work {
	kind := kindFromWorkType(rec.SiteID, rec.WorkType, rec.WorkTypeString)

	work := &core.Work{
		Source:     SourceName,
		SourceID:   requestedID,
		Kind:       kind,
		Title:      firstNonEmpty(rec.WorkName, rec.WorkNameMasked, rec.ProductName),
		Creators:   buildCreators(rec),
		ReleasedAt: normaliseDate(rec.RegistDate),
		Series:     strings.TrimSpace(rec.SeriesName),
		Adult:      rec.AgeCategoryName == "adult" || rec.AgeCategory == 3,
		Summary:    strings.TrimSpace(rec.IntroS),
		Tags:       genreNames(rec.Genres),
		TagCodes:   genreCodes(rec.Genres),
		WorkType: core.LabelledCode{
			Code:  rec.WorkType,
			Label: rec.WorkTypeString,
		},
		FileType:     rec.FileTypeString,
		Translations: buildTranslations(rec, requestedID),
		URLs:         core.URLs{Page: pageURL(rec, requestedID)},
		Cover:        coverFromFile(rec.ImageMain),
		Samples:      samplesFromFiles(rec.ImageSamples),
		Stats:        buildStats(rec),
		Extra:        buildExtra(rec, page),
	}

	applyDescription(work, rec, page, mode)
	return work
}

// applyDescription chooses the long-form body according to mode.
//
//   - full: page sections when available, else the JSON summary.
//   - summary: JSON summary only.
//   - none: neither.
//
// When a page was fetched but yielded no text, the summary is used instead of
// leaving the field empty, and warnings records why.
func applyDescription(work *core.Work, rec *productRecord, page *pageContent, mode string) {
	if mode == DescriptionNone {
		work.DescriptionSource = ""
		recordWarning(work, "description_disabled")
		return
	}
	if mode == DescriptionSummary {
		work.Description = work.Summary
		if work.Description != "" {
			work.DescriptionSource = "summary"
		}
		return
	}

	if page != nil && len(page.Sections) > 0 {
		work.Sections = page.Sections
		work.Description = page.Plain
		work.DescriptionSource = "html"
		return
	}

	work.Description = work.Summary
	if work.Description != "" {
		work.DescriptionSource = "summary"
	}
	recordWarning(work, "description_unavailable")
}

func buildCreators(rec *productRecord) core.Creators {
	creators := core.Creators{}

	if maker := strings.TrimSpace(rec.MakerName); maker != "" {
		creators.Maker = []string{maker}
	}

	grouped := rec.creators()
	for role, names := range grouped {
		switch role {
		case "voice_by":
			creators.Voice = append(creators.Voice, names...)
		case "illust_by":
			creators.Illustration = append(creators.Illustration, names...)
		case "scenario_by":
			creators.Scenario = append(creators.Scenario, names...)
		case "music_by":
			creators.Music = append(creators.Music, names...)
		case "created_by", "author_by", "sakuga_by":
			creators.Author = append(creators.Author, names...)
		default:
			creators.Other = append(creators.Other, names...)
		}
	}

	// Comics and software carry their credited authors in `author`/`authors`
	// instead of `creaters`, and the maker is the publisher rather than the
	// author. Merge both so a caller never has to know which case they hit.
	for _, people := range [][]authorRecord{rec.AuthorOne, rec.Authors} {
		for _, person := range people {
			name := strings.TrimSpace(person.AuthorName)
			if name == "" {
				continue
			}
			creators.Author = appendUnique(creators.Author, name)
		}
	}

	return creators
}

func buildTranslations(rec *productRecord, requestedID string) []core.Translation {
	out := make([]core.Translation, 0, len(rec.Editions))
	for _, edition := range rec.Editions {
		if edition.Workno == "" {
			continue
		}
		out = append(out, core.Translation{
			ID:       edition.Workno,
			Language: languageTag(edition.Lang),
			Label:    edition.Label,
			IsSelf:   edition.Workno == requestedID,
		})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func buildStats(rec *productRecord) core.Stats {
	stats := core.Stats{
		RatingHistogram: rec.RateCountDetail,
		PriceOfficial:   rec.OfficialPrice,
		PriceCurrent:    rec.Price,
	}
	if star := rec.RateAverageStar.Ptr(); star != nil {
		// The upstream field is the rating times ten (50 → 5.0), not a
		// two-decimal average. Only expose it normalised.
		avg := float64(*star) / 10
		stats.RatingAvg2DP = &avg
	}
	return stats
}

func buildExtra(rec *productRecord, page *pageContent) map[string]any {
	extra := map[string]any{}
	put := func(k, v string) {
		if v != "" {
			extra[k] = v
		}
	}

	put("site_id", rec.SiteID)
	put("maker_id", rec.MakerID)
	put("circle_id", rec.CircleID)
	put("brand_id", rec.BrandID)
	put("label_id", rec.LabelID)
	put("label_name", rec.LabelName)
	put("series_id", firstNonEmpty(rec.SeriesID, rec.TitleID))
	put("product_dir", rec.ProductDir)
	put("age_category", rec.AgeCategoryName)
	put("updated_at", normaliseDate(rec.UpdateDate))

	if pages := rec.PageNumber.Ptr(); pages != nil {
		extra["page_number"] = *pages
	}
	if rec.TransInfo != nil {
		if rec.TransInfo.IsChild {
			extra["is_translation"] = true
			put("original_work_id", rec.TransInfo.OriginalWorkno)
			put("parent_work_id", rec.TransInfo.ParentWorkno)
			put("translation_language", languageTag(rec.TransInfo.Lang))
		}
		if rec.TransInfo.IsParent {
			extra["is_translation_parent"] = true
		}
	}
	if page != nil && page.CanonicalWorkID != "" && page.CanonicalWorkID != rec.Workno {
		// The rendered page was a different edition than the requested one.
		put("description_work_id", page.CanonicalWorkID)
	}
	return extra
}

// recordWarning appends a non-fatal notice to extra.warnings.
func recordWarning(work *core.Work, code string) {
	if work.Extra == nil {
		work.Extra = map[string]any{}
	}
	existing, _ := work.Extra["warnings"].([]string)
	for _, w := range existing {
		if w == code {
			return
		}
	}
	work.Extra["warnings"] = append(existing, code)
}

// ── helpers ─────────────────────────────────────────────────────────────────

func genreNames(genres []genreRecord) []string {
	if len(genres) == 0 {
		return nil
	}
	out := make([]string, 0, len(genres))
	for _, g := range genres {
		if name := strings.TrimSpace(g.Name); name != "" {
			out = append(out, name)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// genreCodes returns the stable codes for the same genres, index-aligned with
// genreNames.
//
// The alignment is the point: a consumer zips tags with tag_codes to translate a
// work's labels without re-parsing anything. A genre whose code cannot be
// determined is skipped by both functions, so the two slices stay in step.
func genreCodes(genres []genreRecord) []string {
	if len(genres) == 0 {
		return nil
	}
	out := make([]string, 0, len(genres))
	for _, g := range genres {
		if strings.TrimSpace(g.Name) == "" {
			continue
		}
		code := genreCode(g)
		if code == "" {
			// Keep the slices aligned even when a code is missing: an empty slot
			// is a gap the caller can see, whereas dropping the entry would
			// silently shift every later code onto the wrong tag.
			out = append(out, "")
			continue
		}
		out = append(out, code)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// genreCode prefers search_val, which is already the zero-padded three-digit form
// the genre table uses, and falls back to the numeric id.
func genreCode(g genreRecord) string {
	if v := strings.TrimSpace(g.SearchVal); v != "" {
		return v
	}
	if g.ID.Valid && g.ID.Value > 0 {
		return fmt.Sprintf("%03d", g.ID.Value)
	}
	return ""
}

func coverFromFile(f *workFileRecord) *core.Cover {
	if f == nil || strings.TrimSpace(f.URL) == "" {
		return nil
	}
	return &core.Cover{
		URL:    absoluteURL(f.URL),
		Width:  atoiSafe(f.Width),
		Height: atoiSafe(f.Height),
	}
}

func samplesFromFiles(files []workFileRecord) []core.Cover {
	if len(files) == 0 {
		return nil
	}
	out := make([]core.Cover, 0, len(files))
	for _, f := range files {
		if strings.TrimSpace(f.URL) == "" {
			continue
		}
		out = append(out, core.Cover{
			URL:    absoluteURL(f.URL),
			Width:  atoiSafe(f.Width),
			Height: atoiSafe(f.Height),
		})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// absoluteURL upgrades the protocol-relative URLs DLsite returns
// ("//img.dlsite.jp/…") into something an HTTP client can use directly.
func absoluteURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if strings.HasPrefix(raw, "//") {
		return "https:" + raw
	}
	if u, err := url.Parse(raw); err == nil && !u.IsAbs() {
		return "https://" + strings.TrimPrefix(raw, "/")
	}
	return raw
}

// normaliseDate turns "2024-06-13 00:00:00" into "2024-06-13".
func normaliseDate(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if i := strings.IndexAny(raw, " T"); i > 0 {
		raw = raw[:i]
	}
	parts := strings.Split(raw, "-")
	if len(parts) != 3 {
		return ""
	}
	year, err1 := strconv.Atoi(parts[0])
	month, err2 := strconv.Atoi(parts[1])
	day, err3 := strconv.Atoi(parts[2])
	if err1 != nil || err2 != nil || err3 != nil {
		return ""
	}
	if year < 1970 || month < 1 || month > 12 || day < 1 || day > 31 {
		return ""
	}
	return strconv.Itoa(year) + "-" + pad2(month) + "-" + pad2(day)
}

func pad2(n int) string {
	if n < 10 {
		return "0" + strconv.Itoa(n)
	}
	return strconv.Itoa(n)
}

// languageTag converts DLsite's language codes to BCP 47 tags.
func languageTag(code string) string {
	switch strings.ToUpper(code) {
	case "JPN":
		return "ja"
	case "ENG":
		return "en"
	case "CHI_HANS":
		return "zh-Hans"
	case "CHI_HANT":
		return "zh-Hant"
	case "KO_KR", "KOR":
		return "ko"
	case "SPA":
		return "es"
	case "GER":
		return "de"
	case "FRE", "FRA":
		return "fr"
	case "ITA":
		return "it"
	case "POR":
		return "pt"
	case "RUS":
		return "ru"
	case "IND":
		return "id"
	case "VIE":
		return "vi"
	case "THA":
		return "th"
	case "TUR":
		return "tr"
	default:
		return strings.ToLower(code)
	}
}

func pageURL(rec *productRecord, id string) string {
	floor := rec.SiteID
	if floor == "" {
		floor = "maniax"
	}
	return "https://www.dlsite.com/" + floor + "/work/=/product_id/" + id + ".html"
}

func atoiSafe(s string) int {
	if s == "" {
		return 0
	}
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil {
		return 0
	}
	return n
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func appendUnique(list []string, value string) []string {
	for _, existing := range list {
		if existing == value {
			return list
		}
	}
	return append(list, value)
}
