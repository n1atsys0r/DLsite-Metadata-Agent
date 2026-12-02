package dlsite

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/rosystain/dlma-api/internal/core"
)

// loadRecord decodes a testdata product.json fixture.
func loadRecord(t *testing.T, name string) *productRecord {
	t.Helper()
	body := readFixture(t, name)
	rec, err := decodeProduct(body)
	if err != nil {
		t.Fatalf("decodeProduct(%s): %v", name, err)
	}
	if rec == nil {
		t.Fatalf("decodeProduct(%s) returned no record", name)
	}
	return rec
}

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	path := filepath.Join("..", "..", "..", "testdata", name)
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read fixture %s: %v", path, err)
	}
	return body
}

func TestDecodeProductAudio(t *testing.T) {
	rec := loadRecord(t, "product_rj_audio.json")

	if rec.Workno != "RJ01203791" {
		t.Errorf("workno = %q", rec.Workno)
	}
	if rec.SiteID != "maniax" {
		t.Errorf("site_id = %q", rec.SiteID)
	}
	if rec.WorkType != "SOU" {
		t.Errorf("work_type = %q", rec.WorkType)
	}
	if len(rec.Genres) != 2 {
		t.Errorf("genres = %d, want 2", len(rec.Genres))
	}
	if len(rec.Editions) != 2 {
		t.Errorf("language_editions = %d, want 2", len(rec.Editions))
	}
}

func TestDecodeProductEmptyReturnsNil(t *testing.T) {
	body := readFixture(t, "product_empty.json")
	rec, err := decodeProduct(body)
	if err != nil {
		t.Fatalf("decodeProduct([]) error: %v", err)
	}
	if rec != nil {
		t.Fatalf("decodeProduct([]) = %+v, want nil", rec)
	}
}

func TestDecodeProductRejectsNonJSON(t *testing.T) {
	// Cloudflare challenge pages come back as HTML with a 200 status.
	_, err := decodeProduct([]byte("<!DOCTYPE html><html><body>blocked</body></html>"))
	if err == nil {
		t.Fatal("expected an error decoding an HTML body")
	}
}

func TestCreatersShapeTolerance(t *testing.T) {
	audio := loadRecord(t, "product_rj_audio.json")
	grouped := audio.creators()
	if got := grouped["voice_by"]; len(got) != 1 || got[0] != "サンプル声優A" {
		t.Errorf("voice_by = %v", got)
	}

	// Comics carry an empty JSON array instead of an object; decoding must not
	// fail and must simply yield no roles.
	comic := loadRecord(t, "product_bj_comic.json")
	if flat := comic.creators(); len(flat) != 0 {
		t.Errorf("comic creators = %v, want empty", flat)
	}
}

func TestBuildWorkAudio(t *testing.T) {
	rec := loadRecord(t, "product_rj_audio.json")
	work := buildWork(rec, nil, "RJ01203791", DescriptionSummary)

	if work.Source != SourceName {
		t.Errorf("source = %q", work.Source)
	}
	if work.SourceID != "RJ01203791" {
		t.Errorf("source_id = %q", work.SourceID)
	}
	if work.Kind != core.KindAudio {
		t.Errorf("kind = %q, want audio", work.Kind)
	}
	if work.Title != "サンプル音声作品 第一巻" {
		t.Errorf("title = %q", work.Title)
	}
	if work.ReleasedAt != "2024-06-13" {
		t.Errorf("released_at = %q, want 2024-06-13", work.ReleasedAt)
	}
	if !work.Adult {
		t.Error("adult should be true for age_category adult")
	}
	if work.Series != "サンプルシリーズ" {
		t.Errorf("series = %q", work.Series)
	}
	if work.WorkType.Code != "SOU" || work.WorkType.Label != "ボイス・ASMR" {
		t.Errorf("work_type = %+v", work.WorkType)
	}

	wantMakers := []string{"サンプルサークル"}
	if !equalStrings(work.Creators.Maker, wantMakers) {
		t.Errorf("maker = %v, want %v", work.Creators.Maker, wantMakers)
	}
	if !equalStrings(work.Creators.Voice, []string{"サンプル声優A"}) {
		t.Errorf("voice = %v", work.Creators.Voice)
	}
	if !equalStrings(work.Creators.Illustration, []string{"サンプル絵師B"}) {
		t.Errorf("illustration = %v", work.Creators.Illustration)
	}

	if !equalStrings(work.Tags, []string{"ささやき", "安眠"}) {
		t.Errorf("tags = %v", work.Tags)
	}

	// Cover URLs arrive protocol-relative and must be made absolute.
	if work.Cover == nil {
		t.Fatal("cover is nil")
	}
	if want := "https://img.dlsite.jp/modpub/images2/work/doujin/RJ01204000/RJ01203791_img_main.jpg"; work.Cover.URL != want {
		t.Errorf("cover URL = %q, want %q", work.Cover.URL, want)
	}
	if work.Cover.Width != 560 || work.Cover.Height != 420 {
		t.Errorf("cover size = %dx%d", work.Cover.Width, work.Cover.Height)
	}
	if len(work.Samples) != 1 || work.Samples[0].Width != 2000 {
		t.Errorf("samples = %+v", work.Samples)
	}

	if work.Stats.RatingAvg2DP == nil || *work.Stats.RatingAvg2DP != 4.5 {
		t.Errorf("rating avg = %v, want 4.5", work.Stats.RatingAvg2DP)
	}
	if work.Stats.PriceOfficial == nil || *work.Stats.PriceOfficial != 1540 {
		t.Errorf("official price = %v", work.Stats.PriceOfficial)
	}

	if work.Extra["page_number"] != nil {
		t.Errorf("page_number should be absent for audio, got %v", work.Extra["page_number"])
	}
	if work.Extra["site_id"] != "maniax" {
		t.Errorf("extra.site_id = %v", work.Extra["site_id"])
	}
}

func TestBuildWorkTranslations(t *testing.T) {
	rec := loadRecord(t, "product_rj_audio.json")
	work := buildWork(rec, nil, "RJ01203791", DescriptionSummary)

	if len(work.Translations) != 2 {
		t.Fatalf("translations = %d, want 2", len(work.Translations))
	}
	if !work.Translations[0].IsSelf {
		t.Error("the Japanese edition should be marked is_self")
	}
	if work.Translations[0].Language != "ja" {
		t.Errorf("language = %q, want ja", work.Translations[0].Language)
	}
	if work.Translations[1].Language != "zh-Hans" {
		t.Errorf("language = %q, want zh-Hans", work.Translations[1].Language)
	}
	if work.Translations[1].IsSelf {
		t.Error("the Chinese edition should not be marked is_self")
	}
}

func TestBuildWorkComicKeepsAuthorAndPublisher(t *testing.T) {
	rec := loadRecord(t, "product_bj_comic.json")
	work := buildWork(rec, nil, "BJ01008327", DescriptionSummary)

	if work.Kind != core.KindComic {
		t.Errorf("kind = %q, want comic", work.Kind)
	}
	// The maker is the publisher; the credited author lives in `authors`.
	if !equalStrings(work.Creators.Maker, []string{"サンプル出版社"}) {
		t.Errorf("maker = %v", work.Creators.Maker)
	}
	if !equalStrings(work.Creators.Author, []string{"サンプル著者"}) {
		t.Errorf("author = %v", work.Creators.Author)
	}
	if work.Extra["page_number"] != 195 {
		t.Errorf("page_number = %v, want 195", work.Extra["page_number"])
	}
	if work.Extra["label_name"] != "サンプルレーベル" {
		t.Errorf("label_name = %v", work.Extra["label_name"])
	}
	if work.Translations != nil {
		t.Errorf("translations = %v, want none", work.Translations)
	}
}

func TestBuildWorkTranslatedChildDoesNotRewriteSourceID(t *testing.T) {
	rec := loadRecord(t, "product_translated_child.json")
	// The caller asked for the translation; the record points at the original.
	work := buildWork(rec, nil, "RJ01723457", DescriptionSummary)

	if work.SourceID != "RJ01723457" {
		t.Errorf("source_id = %q, want the requested id", work.SourceID)
	}
	if work.Extra["is_translation"] != true {
		t.Errorf("is_translation = %v", work.Extra["is_translation"])
	}
	if work.Extra["original_work_id"] != "RJ01677732" {
		t.Errorf("original_work_id = %v", work.Extra["original_work_id"])
	}
	if work.Extra["translation_language"] != "zh-Hant" {
		t.Errorf("translation_language = %v", work.Extra["translation_language"])
	}
	// The translation edition itself must be flagged as self.
	var selfCount int
	for _, tr := range work.Translations {
		if tr.IsSelf {
			selfCount++
			if tr.ID != "RJ01723457" {
				t.Errorf("is_self edition = %q, want the requested id", tr.ID)
			}
		}
	}
	if selfCount != 1 {
		t.Errorf("is_self editions = %d, want 1", selfCount)
	}
}

func TestDescriptionModes(t *testing.T) {
	rec := loadRecord(t, "product_rj_audio.json")
	page, err := parsePage(readFixture(t, "page_audio.html"))
	if err != nil {
		t.Fatalf("parsePage: %v", err)
	}

	t.Run("full prefers page sections", func(t *testing.T) {
		work := buildWork(rec, page, "RJ01203791", DescriptionFull)
		if work.DescriptionSource != "html" {
			t.Errorf("description_source = %q, want html", work.DescriptionSource)
		}
		if len(work.Sections) != 2 {
			t.Errorf("sections = %d, want 2 (the image-only section is skipped)", len(work.Sections))
		}
		if work.Description == "" {
			t.Error("description should be populated")
		}
	})

	t.Run("full falls back to summary when the page has no text", func(t *testing.T) {
		work := buildWork(rec, &pageContent{}, "RJ01203791", DescriptionFull)
		if work.DescriptionSource != "summary" {
			t.Errorf("description_source = %q, want summary", work.DescriptionSource)
		}
		if work.Description != work.Summary {
			t.Errorf("description = %q, want the summary", work.Description)
		}
		warnings, _ := work.Extra["warnings"].([]string)
		if !containsString(warnings, "description_unavailable") {
			t.Errorf("warnings = %v, want description_unavailable", warnings)
		}
	})

	t.Run("summary ignores the page", func(t *testing.T) {
		work := buildWork(rec, page, "RJ01203791", DescriptionSummary)
		if work.DescriptionSource != "summary" {
			t.Errorf("description_source = %q", work.DescriptionSource)
		}
		if len(work.Sections) != 0 {
			t.Errorf("sections = %d, want 0", len(work.Sections))
		}
	})

	t.Run("none omits everything", func(t *testing.T) {
		work := buildWork(rec, page, "RJ01203791", DescriptionNone)
		if work.Description != "" || len(work.Sections) != 0 || work.DescriptionSource != "" {
			t.Errorf("description should be empty: %q / %d / %q",
				work.Description, len(work.Sections), work.DescriptionSource)
		}
	})
}

func TestKindInference(t *testing.T) {
	tests := []struct {
		site, code, label string
		want              core.Kind
	}{
		{"maniax", "SOU", "ボイス・ASMR", core.KindAudio},
		{"maniax", "SOU", "音声", core.KindAudio},
		{"books", "MNG", "マンガ", core.KindComic},
		{"maniax", "MNG", "マンガ", core.KindComic},
		{"pro", "ADV", "アドベンチャー", core.KindGame},
		{"maniax", "ADV", "アドベンチャー", core.KindGame},
		{"pro", "SLN", "", core.KindGame},
		{"maniax", "ZZZ", "音楽素材", core.KindMusic},
		{"maniax", "ZZZ", "よくわからない形式", core.KindOther},
		// site_id beats an unknown code.
		{"books", "ZZZ", "", core.KindComic},
	}
	for _, tc := range tests {
		if got := kindFromWorkType(tc.site, tc.code, tc.label); got != tc.want {
			t.Errorf("kindFromWorkType(%q,%q,%q) = %q, want %q",
				tc.site, tc.code, tc.label, got, tc.want)
		}
	}
}

func TestLanguageTag(t *testing.T) {
	tests := map[string]string{
		"JPN": "ja", "ENG": "en", "CHI_HANS": "zh-Hans", "CHI_HANT": "zh-Hant",
		"KO_KR": "ko", "SPA": "es", "": "",
	}
	for code, want := range tests {
		if got := languageTag(code); got != want {
			t.Errorf("languageTag(%q) = %q, want %q", code, got, want)
		}
	}
}

func TestNormaliseDate(t *testing.T) {
	tests := map[string]string{
		"2024-06-13 00:00:00": "2024-06-13",
		"2024-06-13T00:00:00": "2024-06-13",
		"2024-6-3 00:00:00":   "2024-06-03",
		"2024-06-13":          "2024-06-13",
		"":                    "",
		"not a date":          "",
		"0001-01-01 00:00:00": "",
	}
	for raw, want := range tests {
		if got := normaliseDate(raw); got != want {
			t.Errorf("normaliseDate(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestAbsoluteURL(t *testing.T) {
	tests := map[string]string{
		"//img.dlsite.jp/a.jpg":       "https://img.dlsite.jp/a.jpg",
		"https://img.dlsite.jp/a.jpg": "https://img.dlsite.jp/a.jpg",
		"":                            "",
		"  //img.dlsite.jp/a.jpg  ":   "https://img.dlsite.jp/a.jpg",
	}
	for raw, want := range tests {
		if got := absoluteURL(raw); got != want {
			t.Errorf("absoluteURL(%q) = %q, want %q", raw, got, want)
		}
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func containsString(list []string, want string) bool {
	for _, item := range list {
		if item == want {
			return true
		}
	}
	return false
}

func TestFlexIntAcceptsNumbersAndStrings(t *testing.T) {
	// DLsite mixes types for the same field: page_number is "195" (string) in
	// comic records and absent elsewhere; rate_average_star is 50 (number).
	tests := []struct {
		name    string
		input   string
		want    int
		wantSet bool
	}{
		{"number", `195`, 195, true},
		{"string", `"195"`, 195, true},
		{"string with space", `" 195 "`, 195, true},
		{"float", `4.5`, 4, true},
		{"null", `null`, 0, false},
		{"empty string", `""`, 0, false},
		{"blank string", `"   "`, 0, false},
		{"garbage", `"n/a"`, 0, false},
		{"boolean", `true`, 0, false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var flex FlexInt
			if err := flex.UnmarshalJSON([]byte(tc.input)); err != nil {
				t.Fatalf("UnmarshalJSON(%s): %v", tc.input, err)
			}
			if flex.Valid != tc.wantSet {
				t.Fatalf("Valid = %v, want %v", flex.Valid, tc.wantSet)
			}
			if flex.Value != tc.want {
				t.Errorf("Value = %d, want %d", flex.Value, tc.want)
			}
			if ptr := flex.Ptr(); (ptr != nil) != tc.wantSet {
				t.Errorf("Ptr() = %v, want set=%v", ptr, tc.wantSet)
			}
		})
	}
}

func TestDecodeProductToleratesStringPageNumber(t *testing.T) {
	body := []byte(`[{"workno":"BJ1","work_name":"x","page_number":"195","rate_average_star":"50"}]`)
	rec, err := decodeProduct(body)
	if err != nil {
		t.Fatalf("decodeProduct: %v", err)
	}
	if rec == nil {
		t.Fatal("no record decoded")
	}
	if pages := rec.PageNumber.Ptr(); pages == nil || *pages != 195 {
		t.Errorf("page_number = %v, want 195", pages)
	}
	if star := rec.RateAverageStar.Ptr(); star == nil || *star != 50 {
		t.Errorf("rate_average_star = %v, want 50", star)
	}
}

// tag_codes is the join key for the genre table, so it must be present, stable,
// and index-aligned with tags.
func TestTagCodesAlignWithTags(t *testing.T) {
	rec := loadRecord(t, "product_rj_audio.json")
	work := buildWork(rec, nil, "RJ01203791", DescriptionSummary)

	if len(work.TagCodes) != len(work.Tags) {
		t.Fatalf("tag_codes = %d, tags = %d; the slices must be index-aligned",
			len(work.TagCodes), len(work.Tags))
	}
	want := []string{"503", "504"}
	for i, code := range want {
		if work.TagCodes[i] != code {
			t.Errorf("tag_codes[%d] = %q, want %q", i, work.TagCodes[i], code)
		}
	}
	if work.Tags[0] != "ささやき" {
		t.Errorf("tags[0] = %q", work.Tags[0])
	}
}

func TestGenreCodePrefersSearchVal(t *testing.T) {
	cases := []struct {
		in   genreRecord
		want string
	}{
		{genreRecord{SearchVal: "057", ID: FlexInt{Value: 57, Valid: true}}, "057"},
		// A code that is already zero-padded must not be re-padded from the id.
		{genreRecord{SearchVal: "001", ID: FlexInt{Value: 1, Valid: true}}, "001"},
		// Without search_val the numeric id is padded, because the table keys on
		// three-digit codes.
		{genreRecord{ID: FlexInt{Value: 7, Valid: true}}, "007"},
		{genreRecord{ID: FlexInt{Value: 1000, Valid: true}}, "1000"},
		{genreRecord{}, ""},
	}
	for _, tc := range cases {
		if got := genreCode(tc.in); got != tc.want {
			t.Errorf("genreCode(%+v) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// A genre whose name is blank is dropped by both slices together, so alignment
// survives a malformed record.
func TestGenreCodesSkipNamelessGenres(t *testing.T) {
	rec := &productRecord{Genres: []genreRecord{
		{Name: "ささやき", SearchVal: "503"},
		{Name: "   ", SearchVal: "504"},
		{Name: "安眠", SearchVal: "505"},
	}}
	work := buildWork(rec, nil, "RJ01203791", DescriptionSummary)

	if len(work.Tags) != 2 || len(work.TagCodes) != 2 {
		t.Fatalf("tags = %v, tag_codes = %v", work.Tags, work.TagCodes)
	}
	if work.TagCodes[0] != "503" || work.TagCodes[1] != "505" {
		t.Errorf("tag_codes = %v", work.TagCodes)
	}
}

// A genre with a name but no usable code keeps its slot, so a consumer zipping
// the two slices never pairs a later code with an earlier tag.
func TestGenreCodesKeepAlignmentWhenCodeIsMissing(t *testing.T) {
	rec := &productRecord{Genres: []genreRecord{
		{Name: "ささやき", SearchVal: "503"},
		{Name: "コード不明"},
		{Name: "安眠", SearchVal: "505"},
	}}
	work := buildWork(rec, nil, "RJ01203791", DescriptionSummary)

	if len(work.TagCodes) != 3 {
		t.Fatalf("tag_codes = %v, want three slots", work.TagCodes)
	}
	if work.TagCodes[1] != "" {
		t.Errorf("tag_codes[1] = %q, want an empty gap", work.TagCodes[1])
	}
	if work.TagCodes[2] != "505" {
		t.Errorf("tag_codes[2] = %q", work.TagCodes[2])
	}
}

func TestTagCodesAbsentWhenNoGenres(t *testing.T) {
	rec := &productRecord{}
	work := buildWork(rec, nil, "RJ01203791", DescriptionSummary)
	if work.TagCodes != nil {
		t.Errorf("tag_codes = %v, want nil", work.TagCodes)
	}
}
