// Package core holds the source-agnostic metadata model shared by every
// provider, plus the provider registry that routes an ID to the site that can
// serve it.
//
// Nothing in this package knows about DLsite. A provider converts its own
// upstream payload into a Work; the HTTP layer only ever serialises Work.
package core

// SchemaVersion is bumped whenever the wire shape of a response changes in a
// way that could break existing consumers.
const SchemaVersion = 1

// Kind is the coarse classification a caller can switch on without parsing
// vendor-specific work type strings.
type Kind string

const (
	KindAudio Kind = "audio"
	KindComic Kind = "comic"
	KindGame  Kind = "game"
	KindMusic Kind = "music"
	KindOther Kind = "other"
)

// Work is the normalised representation of a single catalogue entry.
//
// Fields are pointers or slices only where "absent" is meaningfully different
// from "empty"; consumers can therefore distinguish "this site has no rating"
// from "rating is zero".
type Work struct {
	Source   string `json:"source"`
	SourceID string `json:"source_id"`
	Kind     Kind   `json:"kind"`

	Title      string   `json:"title"`
	Creators   Creators `json:"creators"`
	ReleasedAt string   `json:"released_at,omitempty"`
	Series     string   `json:"series,omitempty"`
	Adult      bool     `json:"adult"`

	// Summary is the site's own one-line blurb (DLsite: intro_s).
	Summary string `json:"summary,omitempty"`
	// Description is the long-form body. It may come from a richer source than
	// Summary; DescriptionSource records which one produced it.
	Description       string    `json:"description,omitempty"`
	DescriptionSource string    `json:"description_source,omitempty"`
	Sections          []Section `json:"sections,omitempty"`

	// Tags are the catalogue's genre labels, in source order and in the source's
	// own language.
	Tags []string `json:"tags,omitempty"`
	// TagCodes are the same genres as stable codes, index-aligned with Tags. They
	// are the join key for the genre table, which carries the names in other
	// languages; the two slices always have the same length.
	TagCodes     []string      `json:"tag_codes,omitempty"`
	WorkType     LabelledCode  `json:"work_type"`
	FileType     string        `json:"file_type,omitempty"`
	Translations []Translation `json:"translations,omitempty"`

	URLs    URLs    `json:"urls"`
	Cover   *Cover  `json:"cover,omitempty"`
	Samples []Cover `json:"samples,omitempty"`
	Stats   Stats   `json:"stats"`

	// Extra carries provider-specific identifiers a caller may need to build
	// follow-up requests (maker id, series id, page counts, …). Always present
	// (possibly empty) so the response shape stays stable.
	Extra map[string]any `json:"extra"`

	// Raw is the upstream payload this Work was derived from. It is kept out of
	// the default response because it is an internal, unstable schema; callers
	// opt in with ?raw=1 when debugging a mapping.
	Raw []byte `json:"-"`
}

// Creators groups every credited party. Roles are stable names so callers can
// render them without a vendor lookup table.
type Creators struct {
	Maker        []string `json:"maker,omitempty"`
	Voice        []string `json:"voice,omitempty"`
	Author       []string `json:"author,omitempty"`
	Illustration []string `json:"illustration,omitempty"`
	Scenario     []string `json:"scenario,omitempty"`
	Music        []string `json:"music,omitempty"`
	Other        []string `json:"other,omitempty"`
}

// Empty reports whether no role has any credited name.
func (c Creators) Empty() bool {
	return len(c.Maker) == 0 && len(c.Voice) == 0 && len(c.Author) == 0 &&
		len(c.Illustration) == 0 && len(c.Scenario) == 0 &&
		len(c.Music) == 0 && len(c.Other) == 0
}

// Section is one titled block of the long description.
type Section struct {
	Title string `json:"title,omitempty"`
	Text  string `json:"text"`
}

// Translation links a work to its language editions. IsSelf marks the edition
// the request was made for.
type Translation struct {
	ID       string `json:"id"`
	Language string `json:"language"`
	Label    string `json:"label"`
	IsSelf   bool   `json:"is_self"`
}

// LabelledCode keeps the vendor's opaque code next to its human label, so a
// caller can switch on the stable code and still print something readable.
type LabelledCode struct {
	Code  string `json:"code,omitempty"`
	Label string `json:"label,omitempty"`
}

// URLs are absolute, ready to hand to an HTTP client.
type URLs struct {
	Page string `json:"page,omitempty"`
}

// Cover describes a remote image. URLs are absolute; the service never proxies
// or stores image bytes.
type Cover struct {
	URL    string `json:"url"`
	Width  int    `json:"width,omitempty"`
	Height int    `json:"height,omitempty"`
}

// Stats holds figures that change over time (aligned with the upstream cache
// window, usually 60s). They are informational, not transactional.
type Stats struct {
	RatingAvg2DP    *float64       `json:"rating_avg_2dp,omitempty"`
	RatingHistogram map[string]int `json:"rating_histogram,omitempty"`
	PriceOfficial   *int           `json:"price_official,omitempty"`
	PriceCurrent    *int           `json:"price_current,omitempty"`
}
