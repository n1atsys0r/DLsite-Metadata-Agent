package dlsite

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// productRecord is the subset of one element of
// /{floor}/api/=/product.json?workno={ID} that the service consumes.
//
// Only fields the service actually maps are declared: the real payload carries
// ~200 keys, and decoding all of them would tie the service to an unstable
// internal schema it has no use for.
type productRecord struct {
	Workno         string `json:"workno"`
	WorkName       string `json:"work_name"`
	WorkNameMasked string `json:"work_name_masked"`
	ProductName    string `json:"product_name"`
	ProductID      string `json:"product_id"`

	SiteID          string `json:"site_id"`
	WorkType        string `json:"work_type"`
	WorkTypeString  string `json:"work_type_string"`
	FileTypeString  string `json:"file_type_string"`
	AgeCategory     int    `json:"age_category"`
	AgeCategoryName string `json:"age_category_string"`

	RegistDate string `json:"regist_date"`
	UpdateDate string `json:"update_date"`

	MakerID   string `json:"maker_id"`
	MakerName string `json:"maker_name"`
	CircleID  string `json:"circle_id"`
	BrandID   string `json:"brand_id"`
	LabelID   string `json:"label_id"`
	LabelName string `json:"label_name"`

	SeriesID   string `json:"series_id"`
	SeriesName string `json:"series_name"`
	TitleName  string `json:"title_name"`
	TitleID    string `json:"title_id"`

	IntroS string `json:"intro_s"`
	Intro  string `json:"intro"`

	Genres    []genreRecord      `json:"genres"`
	Creaters  json.RawMessage    `json:"creaters"`
	Authors   []authorRecord     `json:"authors"`
	AuthorOne []authorRecord     `json:"author"`
	Editions  []editionRecord    `json:"language_editions"`
	TransInfo *translationRecord `json:"translation_info"`

	ImageMain    *workFileRecord  `json:"image_main"`
	ImageSamples []workFileRecord `json:"image_samples"`

	Price         *int `json:"price"`
	OfficialPrice *int `json:"official_price"`
	OnSale        *int `json:"on_sale"`
	// PageNumber arrives as a *string* for comics ("195") and is absent
	// elsewhere, so it is decoded leniently.
	PageNumber FlexInt `json:"page_number"`

	// RateAverageStar arrives as an *int* rating×10 (50 → 5.0). It is decoded
	// leniently because some works carry it as a string.
	RateAverageStar FlexInt        `json:"rate_average_star"`
	RateCountDetail map[string]int `json:"rate_count_detail"`

	ProductDir string `json:"product_dir"`

	// raw is the untouched upstream JSON element, used only for ?raw=1.
	raw json.RawMessage
}

// genreRecord is one entry of the record's genres array.
//
// The array carries the same genre in three forms: ID is the numeric id, SearchVal
// is the zero-padded three-digit code the site uses in URLs and in the genre list
// pages, and Name is the label in the record's own language. SearchVal is the join
// key: the genre table keys on it, because "1" and "001" are the same genre and
// only one of them appears in a URL.
type genreRecord struct {
	ID        FlexInt `json:"id"`
	SearchVal string  `json:"search_val"`
	Name      string  `json:"name"`
	NameBase  string  `json:"name_base"`
}

type authorRecord struct {
	AuthorName     string `json:"author_name"`
	AuthorRoleName string `json:"author_role_name"`
}

type editionRecord struct {
	Workno string `json:"workno"`
	Label  string `json:"label"`
	Lang   string `json:"lang"`
}

type translationRecord struct {
	IsChild        bool   `json:"is_child"`
	IsParent       bool   `json:"is_parent"`
	IsOriginal     bool   `json:"is_original"`
	OriginalWorkno string `json:"original_workno"`
	ParentWorkno   string `json:"parent_workno"`
	Lang           string `json:"lang"`
}

// FlexInt decodes a JSON number or numeric string into an int.
//
// DLsite is not consistent about types: the same conceptual field can be 195 in
// one record and "195" in another, and page_number is only ever present for
// comics. Decoding strictly would fail whole responses over a field that is not
// even required.
type FlexInt struct {
	Value int
	Valid bool
}

// UnmarshalJSON implements json.Unmarshaler. Anything unparsable leaves Valid
// false rather than failing the enclosing struct.
func (f *FlexInt) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	text := string(trimmed)
	if text[0] == '"' {
		unquoted, err := strconv.Unquote(text)
		if err != nil {
			return nil
		}
		text = strings.TrimSpace(unquoted)
	}
	if text == "" {
		return nil
	}
	n, err := strconv.ParseFloat(text, 64)
	if err != nil {
		return nil
	}
	f.Value = int(n)
	f.Valid = true
	return nil
}

// Ptr returns the value as a pointer, or nil when it was absent.
func (f FlexInt) Ptr() *int {
	if !f.Valid {
		return nil
	}
	v := f.Value
	return &v
}

type workFileRecord struct {
	URL      string `json:"url"`
	Width    string `json:"width"`
	Height   string `json:"height"`
	FileName string `json:"file_name"`
}

// creatorRecord is one credited person from the `creaters` object.
type creatorRecord struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// decodeProduct parses the product.json body and returns the single record.
//
// The endpoint always answers 200. A missing work is signalled by an empty JSON
// array, so that is mapped to core.NotFound by the caller rather than being
// treated as a decode failure.
//
// The raw element is kept alongside the decoded struct so ?raw=1 can hand back
// exactly what the source sent, rather than a re-encoding of the subset this
// service happens to decode.
func decodeProduct(body []byte) (*productRecord, error) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("empty response body")
	}

	var elements []json.RawMessage
	if err := json.Unmarshal(trimmed, &elements); err != nil {
		// Report a short prefix: DLsite serves an HTML error page when a
		// Cloudflare challenge fires, and seeing the first bytes makes that
		// obvious in the logs.
		prefix := trimmed
		if len(prefix) > 120 {
			prefix = prefix[:120]
		}
		return nil, fmt.Errorf("decode product.json: %w (body starts with %q)", err, prefix)
	}
	if len(elements) == 0 {
		return nil, nil
	}
	if len(elements) > 1 {
		return nil, fmt.Errorf("expected a single record for a workno query, got %d", len(elements))
	}

	var record productRecord
	if err := json.Unmarshal(elements[0], &record); err != nil {
		return nil, fmt.Errorf("decode product record: %w", err)
	}
	record.raw = elements[0]
	return &record, nil
}

// creators parses the `creaters` field, which is polymorphic:
//
//	audio/voice works → {"voice_by":[…],"illust_by":[…]}
//	comic/soft works  → [] (empty array)
//
// A malformed value is not fatal: the caller still has maker_name and author.
func (p *productRecord) creators() map[string][]string {
	out := map[string][]string{}
	if len(p.Creaters) == 0 {
		return out
	}
	var grouped map[string][]creatorRecord
	if err := json.Unmarshal(p.Creaters, &grouped); err == nil {
		for role, people := range grouped {
			for _, person := range people {
				if person.Name != "" {
					out[role] = append(out[role], person.Name)
				}
			}
		}
		return out
	}
	var flat []creatorRecord
	if err := json.Unmarshal(p.Creaters, &flat); err == nil {
		for _, person := range flat {
			if person.Name != "" {
				out["other"] = append(out["other"], person.Name)
			}
		}
	}
	return out
}
