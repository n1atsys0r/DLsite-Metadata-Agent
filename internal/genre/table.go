// Package genre maintains the DLsite genre table: a small, slowly changing
// catalogue of tag codes with their names in three languages.
//
// The table is scraped from the human-facing /{floor}/genre/list pages, which is
// not an API and may be redesigned at any time. Everything in this package is
// therefore built around one rule: a refresh that does not look like the
// previous one must not overwrite good data. Parsing is guarded, changes are
// thresholded, and suspicious results are written to a side file instead of the
// live table.
//
// The package knows nothing about HTTP; internal/httpapi only reads the
// immutable snapshot this package publishes.
package genre

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// SchemaVersion is bumped whenever the on-disk shape changes in a way that an
// older binary could not read back correctly. A file carrying an unknown version
// is never loaded and never overwritten.
const SchemaVersion = 1

// Locale is one of the three languages the table carries. DLsite publishes far
// more, but these are the ones the tooling needs, and each extra locale is
// another set of upstream requests.
type Locale string

const (
	LocaleJA Locale = "ja"
	LocaleZH Locale = "zh"
	LocaleEN Locale = "en"
)

// Locales lists the supported languages in canonical order. Ordering matters:
// JSON output and digests depend on it.
var Locales = []Locale{LocaleJA, LocaleZH, LocaleEN}

// LocaleQuery maps a locale to the value of DLsite's ?locale= parameter. An empty
// value means "no parameter", which is how the Japanese edition is served.
var LocaleQuery = map[Locale]string{
	LocaleJA: "",
	LocaleZH: "zh_CN",
	LocaleEN: "en_US",
}

// LocaleHTMLLang maps a locale to the <html lang> prefix it must produce. The
// scraper uses this to detect a silently mislocalised response, which would
// otherwise be stored as wrong-language names.
var LocaleHTMLLang = map[Locale]string{
	LocaleJA: "ja",
	LocaleZH: "zh",
	LocaleEN: "en",
}

// ParseLocale accepts the canonical codes plus the locale strings DLsite itself
// uses in URLs and query parameters.
func ParseLocale(raw string) (Locale, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "ja", "ja_jp", "ja-jp", "jp":
		return LocaleJA, nil
	case "zh", "zh_cn", "zh-cn", "cn", "zh_hans":
		return LocaleZH, nil
	case "en", "en_us", "en-us":
		return LocaleEN, nil
	default:
		return "", fmt.Errorf("unknown locale %q (want ja, zh or en)", raw)
	}
}

// Group is the top-level audience tab the genre list is organised by. It is the
// dimension that stays stable across languages, unlike the category headings,
// which DLsite translates and even re-splits per locale.
type Group string

const (
	GroupAllAges Group = "all_ages"
	GroupAdult   Group = "adult"
	GroupOtome   Group = "otome"
	GroupBL      Group = "bl"
)

// Groups lists the four tabs in the order the site renders them.
var Groups = []Group{GroupAllAges, GroupAdult, GroupOtome, GroupBL}

// GroupFloors maps a group to the floors that belong to it. The first entry is
// the tab floor and is the only one that is required to be fetched; the rest are
// sub-floors that occasionally carry a genre the tab floor omits (491 "女性向け"
// is listed under /soft but not under /home).
var GroupFloors = map[Group][]string{
	GroupAllAges: {"home", "soft", "app"},
	GroupAdult:   {"maniax", "books", "pro", "appx"},
	GroupOtome:   {"girls", "girls-pro", "girls-drama"},
	GroupBL:      {"bl", "bl-pro", "bl-drama"},
}

// TabFloor is the floor that owns a group's required page.
var TabFloor = map[Group]string{
	GroupAllAges: "home",
	GroupAdult:   "maniax",
	GroupOtome:   "girls",
	GroupBL:      "bl",
}

// DefaultFloors is every floor that publishes a genre list, in canonical order.
// Sub-floor order is the order they appear under their tab, so a JSON diff reads
// naturally.
var DefaultFloors = []string{
	"home", "soft", "app",
	"maniax", "books", "pro", "appx",
	"girls", "girls-pro", "girls-drama",
	"bl", "bl-pro", "bl-drama",
}

var floorGroup = func() map[string]Group {
	m := make(map[string]Group, len(DefaultFloors))
	for _, g := range Groups {
		for _, f := range GroupFloors[g] {
			m[f] = g
		}
	}
	return m
}()

// GroupOfFloor returns the audience group a floor belongs to.
func GroupOfFloor(floor string) (Group, bool) {
	g, ok := floorGroup[floor]
	return g, ok
}

// ParseGroup accepts a group name.
func ParseGroup(raw string) (Group, error) {
	switch Group(strings.ToLower(strings.TrimSpace(raw))) {
	case GroupAllAges, "all", "allages":
		return GroupAllAges, nil
	case GroupAdult:
		return GroupAdult, nil
	case GroupOtome, "girls":
		return GroupOtome, nil
	case GroupBL:
		return GroupBL, nil
	default:
		return "", fmt.Errorf("unknown group %q (want all_ages, adult, otome or bl)", raw)
	}
}

// entryCodeRe bounds a genre code. Observed codes are zero-padded three digits;
// four are accepted so a future renumbering does not look like a redesign.
var entryCodeRe = regexp.MustCompile(`^\d{3,4}$`)

// countSuffixRe matches a trailing catalogue count, e.g. "ASMR (9,556)". The
// page's sidebar renders counts inside a differently-classed span; if the main
// list is ever parsed too loosely this suffix leaks into the name, so it is
// treated as a hard parse failure rather than silently stored.
var countSuffixRe = regexp.MustCompile(`\(\d[\d,]*\)$`)

// maxNameRunes bounds a name. Real names are short; a much longer one means the
// anchor text picked up surrounding markup.
const maxNameRunes = 120

// Names holds one display name per locale. A locale may be absent: DLsite does
// not list every code in every language (027/037/327 exist only in the Chinese
// and English lists, 304 only in the Japanese one).
type Names map[Locale]string

// Categories holds the category heading each locale groups the code under. It is
// per-locale because the heading tree itself differs: the Chinese and English
// pages split キャラクター/衣装 into two headings, so "the same" category has no
// single name.
type Categories map[Locale]string

// Floors records, per locale, which floors listed the code. A code can be
// reachable from one floor and not another, and the set is not the same in every
// language.
type Floors map[Locale][]string

// Entry is one genre code.
type Entry struct {
	Code       string     `json:"code"`
	Names      Names      `json:"names"`
	Categories Categories `json:"categories"`
	// Groups is derived from Floors and stored so consumers do not have to
	// reproduce the floor→group mapping.
	Groups []Group `json:"groups"`
	Floors Floors  `json:"floors"`

	// FirstSeen and RetiredAt are bookkeeping, not identity: they are excluded
	// from the digest so that re-seeing an unchanged entry does not look like a
	// change.
	FirstSeen string `json:"first_seen,omitempty"`
	Retired   bool   `json:"retired,omitempty"`
	RetiredAt string `json:"retired_at,omitempty"`
}

// Name returns the display name for loc, falling back to Japanese when the
// locale has no name for this code.
func (e Entry) Name(loc Locale) string {
	if n := strings.TrimSpace(e.Names[loc]); n != "" {
		return n
	}
	return strings.TrimSpace(e.Names[LocaleJA])
}

// Category is Name's counterpart for the category heading.
func (e Entry) Category(loc Locale) string {
	if c := strings.TrimSpace(e.Categories[loc]); c != "" {
		return c
	}
	return strings.TrimSpace(e.Categories[LocaleJA])
}

// HasGroup reports whether the code belongs to any of the given groups. An empty
// filter matches everything.
func (e Entry) HasGroup(want []Group) bool {
	if len(want) == 0 {
		return true
	}
	for _, g := range e.Groups {
		for _, w := range want {
			if g == w {
				return true
			}
		}
	}
	return false
}

// HasFloor reports whether any locale listed the code under one of floors.
func (e Entry) HasFloor(want []string) bool {
	if len(want) == 0 {
		return true
	}
	for _, listed := range e.Floors {
		for _, f := range listed {
			for _, w := range want {
				if f == w {
					return true
				}
			}
		}
	}
	return false
}

// Clone deep-copies the entry so snapshots handed to readers cannot be mutated
// by a concurrent refresh.
func (e Entry) Clone() Entry {
	out := e
	out.Names = make(Names, len(e.Names))
	for k, v := range e.Names {
		out.Names[k] = v
	}
	out.Categories = make(Categories, len(e.Categories))
	for k, v := range e.Categories {
		out.Categories[k] = v
	}
	out.Groups = append([]Group(nil), e.Groups...)
	out.Floors = make(Floors, len(e.Floors))
	for k, v := range e.Floors {
		out.Floors[k] = append([]string(nil), v...)
	}
	return out
}

// Source records what the table was built from, so a stale file explains itself.
type Source struct {
	BaseURL string   `json:"base_url"`
	Floors  []string `json:"floors"`
	Locales []Locale `json:"locales"`
}

// Table is the whole genre table. It is treated as immutable once published:
// a refresh builds a new one and swaps a pointer.
type Table struct {
	SchemaVersion int    `json:"schema_version"`
	GeneratedAt   string `json:"generated_at"`
	// CheckedAt is when the upstream was last confirmed to be unchanged. It
	// advances on every successful refresh, including no-op ones, which is what
	// makes "we looked and nothing changed" distinguishable from "we never
	// looked".
	CheckedAt string `json:"checked_at"`
	// LastFullSyncAt is the last time every locale was fetched. It bounds how
	// long a zh/en-only rename can stay invisible to a ja-only refresh.
	LastFullSyncAt string  `json:"last_full_sync_at"`
	Digest         string  `json:"digest"`
	Source         Source  `json:"source"`
	Items          []Entry `json:"items"`
}

// NewTable returns an empty table with the current schema version.
func NewTable() *Table {
	return &Table{SchemaVersion: SchemaVersion, Items: []Entry{}}
}

// Clone deep-copies the table.
func (t *Table) Clone() *Table {
	if t == nil {
		return nil
	}
	out := *t
	out.Source.Floors = append([]string(nil), t.Source.Floors...)
	out.Source.Locales = append([]Locale(nil), t.Source.Locales...)
	out.Items = make([]Entry, len(t.Items))
	for i, e := range t.Items {
		out.Items[i] = e.Clone()
	}
	return &out
}

// Len is the number of codes, retired included.
func (t *Table) Len() int {
	if t == nil {
		return 0
	}
	return len(t.Items)
}

// ByCode looks a code up. Items are kept sorted, so this is a binary search.
func (t *Table) ByCode(code string) (Entry, bool) {
	if t == nil {
		return Entry{}, false
	}
	i := sort.Search(len(t.Items), func(i int) bool { return compareCode(t.Items[i].Code, code) >= 0 })
	if i < len(t.Items) && t.Items[i].Code == code {
		return t.Items[i], true
	}
	return Entry{}, false
}

// compareCode orders codes numerically, falling back to the string form so that
// malformed values still sort deterministically.
func compareCode(a, b string) int {
	ai, aerr := strconv.Atoi(a)
	bi, berr := strconv.Atoi(b)
	if aerr == nil && berr == nil {
		switch {
		case ai < bi:
			return -1
		case ai > bi:
			return 1
		default:
			return strings.Compare(a, b)
		}
	}
	return strings.Compare(a, b)
}

// Normalize puts the table into the canonical form the rest of the package
// assumes: items sorted by code, floors in canonical order, groups in canonical
// order. It is idempotent.
func (t *Table) Normalize() {
	if t.SchemaVersion == 0 {
		t.SchemaVersion = SchemaVersion
	}
	for i := range t.Items {
		e := &t.Items[i]
		if e.Groups == nil {
			e.Groups = []Group{}
		}
		e.Groups = normalizeGroups(e.Groups)
		if e.Floors == nil {
			e.Floors = Floors{}
		}
		for loc, listed := range e.Floors {
			e.Floors[loc] = normalizeFloors(listed)
			if len(e.Floors[loc]) == 0 {
				delete(e.Floors, loc)
			}
		}
	}
	sort.SliceStable(t.Items, func(i, j int) bool {
		return compareCode(t.Items[i].Code, t.Items[j].Code) < 0
	})
}

func normalizeGroups(in []Group) []Group {
	seen := make(map[Group]bool, len(in))
	out := make([]Group, 0, len(Groups))
	for _, g := range Groups {
		for _, have := range in {
			if have == g && !seen[g] {
				seen[g] = true
				out = append(out, g)
			}
		}
	}
	return out
}

func normalizeFloors(in []string) []string {
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, f := range DefaultFloors {
		for _, have := range in {
			if have == f && !seen[f] {
				seen[f] = true
				out = append(out, f)
			}
		}
	}
	// Unknown floors are dropped rather than kept: DefaultFloors is the contract.
	return out
}

// DeriveGroups computes the group list implied by the floors an entry was seen
// on. Groups are a function of floors, never an independent fact.
func DeriveGroups(fl Floors) []Group {
	seen := map[Group]bool{}
	for _, listed := range fl {
		for _, f := range listed {
			if g, ok := GroupOfFloor(f); ok {
				seen[g] = true
			}
		}
	}
	out := make([]Group, 0, len(Groups))
	for _, g := range Groups {
		if seen[g] {
			out = append(out, g)
		}
	}
	return out
}

// ── validation ──────────────────────────────────────────────────────────────

// Validate reports whether the table satisfies every invariant the rest of the
// package relies on. It is used both when loading a file (a file that fails is
// never overwritten) and when building a new table (a parse that fails never
// reaches disk).
func (t *Table) Validate() error {
	if t == nil {
		return fmt.Errorf("table is nil")
	}
	if t.SchemaVersion != SchemaVersion {
		return fmt.Errorf("schema version %d is not %d", t.SchemaVersion, SchemaVersion)
	}
	if len(t.Items) == 0 {
		return fmt.Errorf("table has no entries")
	}

	prev := ""
	for i := range t.Items {
		e := &t.Items[i]
		if err := validateEntry(e); err != nil {
			return fmt.Errorf("entry %d (%s): %w", i, e.Code, err)
		}
		if i > 0 && compareCode(prev, e.Code) >= 0 {
			return fmt.Errorf("entries are not in ascending code order at %q (previous %q)", e.Code, prev)
		}
		prev = e.Code
	}
	return nil
}

func validateEntry(e *Entry) error {
	if !entryCodeRe.MatchString(e.Code) {
		return fmt.Errorf("code %q is not 3-4 digits", e.Code)
	}

	locales := 0
	for _, loc := range Locales {
		name := strings.TrimSpace(e.Names[loc])
		listed := e.Floors[loc]
		switch {
		case name == "" && len(listed) == 0:
			continue
		case name == "" && len(listed) > 0:
			return fmt.Errorf("locale %s lists floors but has no name", loc)
		case name != "" && len(listed) == 0:
			return fmt.Errorf("locale %s has a name but no floors", loc)
		}
		locales++
		if err := validateName(name); err != nil {
			return fmt.Errorf("locale %s: %w", loc, err)
		}
		// A category may be empty. Some codes are only ever listed in a page's
		// "popular genres" sidebar, which has no category heading at all (491
		// "女性向け" is one, in every language). Inventing a heading would make the
		// API lie; an empty string tells the caller the catalogue does not say.
		for _, f := range listed {
			if _, ok := GroupOfFloor(f); !ok {
				return fmt.Errorf("locale %s: unknown floor %q", loc, f)
			}
		}
	}
	if locales == 0 {
		// A tombstone: the code existed, every locale has dropped it. It is kept
		// so a consumer holding an old tag can tell "retired" from "never existed".
		if !e.Retired {
			return fmt.Errorf("no locale carries a name")
		}
		if e.RetiredAt == "" {
			return fmt.Errorf("a retired entry with no names must carry retired_at")
		}
		if len(e.Groups) != 0 {
			return fmt.Errorf("a retired entry with no names must carry no groups")
		}
		return nil
	}

	want := DeriveGroups(e.Floors)
	if !sameGroups(want, e.Groups) {
		return fmt.Errorf("groups %v do not match floors (want %v)", e.Groups, want)
	}
	return nil
}

func validateName(name string) error {
	if strings.ContainsAny(name, "<>") {
		return fmt.Errorf("name %q contains markup", name)
	}
	if countSuffixRe.MatchString(name) {
		return fmt.Errorf("name %q carries a catalogue count", name)
	}
	if n := len([]rune(name)); n > maxNameRunes {
		return fmt.Errorf("name is %d runes, over the %d limit", n, maxNameRunes)
	}
	return nil
}

func sameGroups(a, b []Group) bool {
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

// ── digest ──────────────────────────────────────────────────────────────────

// canonicalEntry is the projection of an Entry that identity is computed from.
// Bookkeeping timestamps are deliberately excluded.
type canonicalEntry struct {
	Code       string     `json:"code"`
	Names      Names      `json:"names"`
	Categories Categories `json:"categories"`
	Groups     []Group    `json:"groups"`
	Floors     Floors     `json:"floors"`
	Retired    bool       `json:"retired"`
}

// ComputeDigest returns the identity hash of the table's content. Two tables with
// the same entries produce the same digest regardless of when they were built or
// what order the items happen to be in, which is what makes "nothing changed" a
// cheap comparison and what backs the ETag on the HTTP response.
//
// It sorts internally rather than trusting callers to have normalized first: a
// digest that silently depends on slice order is the kind of bug that only shows
// up as a spurious "changed" after a reordering refactor.
func (t *Table) ComputeDigest() string {
	if t == nil {
		return ""
	}
	canon := make([]canonicalEntry, 0, len(t.Items))
	for _, e := range t.Items {
		canon = append(canon, canonicalEntry{
			Code:       e.Code,
			Names:      e.Names,
			Categories: e.Categories,
			Groups:     e.Groups,
			Floors:     e.Floors,
			Retired:    e.Retired,
		})
	}
	sort.SliceStable(canon, func(i, j int) bool {
		return compareCode(canon[i].Code, canon[j].Code) < 0
	})
	// encoding/json sorts map keys, so this is byte-stable.
	blob, err := json.Marshal(canon)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(blob)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// Seal recomputes the stored digest. Call it after mutating Items and before
// saving.
func (t *Table) Seal() string {
	t.Digest = t.ComputeDigest()
	return t.Digest
}

// ── freshness ───────────────────────────────────────────────────────────────

// Age returns how long ago the upstream was last checked, given now.
func (t *Table) Age(now time.Time) time.Duration {
	if t == nil {
		return 0
	}
	checked, err := time.Parse(time.RFC3339, t.CheckedAt)
	if err != nil {
		return 0
	}
	return now.Sub(checked)
}

// Stale reports whether the table is older than ttl. A zero ttl means never
// stale.
func (t *Table) Stale(now time.Time, ttl time.Duration) bool {
	if t == nil {
		return true
	}
	if ttl <= 0 {
		return false
	}
	if _, err := time.Parse(time.RFC3339, t.CheckedAt); err != nil {
		return true
	}
	return t.Age(now) > ttl
}

// FullSyncDue reports whether every locale is due to be refetched, which bounds
// how long a translation-only change can go unnoticed by a single-locale refresh.
func (t *Table) FullSyncDue(now time.Time, interval time.Duration) bool {
	if t == nil || interval <= 0 {
		return false
	}
	at, err := time.Parse(time.RFC3339, t.LastFullSyncAt)
	if err != nil {
		return true
	}
	return now.Sub(at) > interval
}

// ── selection ───────────────────────────────────────────────────────────────

// Filter narrows a table for the HTTP layer. Zero values mean "no restriction".
type Filter struct {
	Codes          []string
	Groups         []Group
	Floors         []string
	IncludeRetired bool
}

// Select returns the entries matching f, in canonical order. A nil table selects
// nothing.
func (t *Table) Select(f Filter) []Entry {
	if t == nil {
		return nil
	}
	codes := make(map[string]bool, len(f.Codes))
	for _, c := range f.Codes {
		codes[strings.TrimSpace(c)] = true
	}
	out := make([]Entry, 0, len(t.Items))
	for _, e := range t.Items {
		if !f.IncludeRetired && e.Retired {
			continue
		}
		if len(codes) > 0 && !codes[e.Code] {
			continue
		}
		if !e.HasGroup(f.Groups) || !e.HasFloor(f.Floors) {
			continue
		}
		out = append(out, e)
	}
	return out
}

// LiveCount is the number of non-retired entries.
func (t *Table) LiveCount() int {
	if t == nil {
		return 0
	}
	n := 0
	for _, e := range t.Items {
		if !e.Retired {
			n++
		}
	}
	return n
}
