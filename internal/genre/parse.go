package genre

import (
	"bytes"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/PuerkitoBio/goquery"
)

// pageEntry is one row of a parsed genre list page, before it is merged with the
// other floors and languages.
type pageEntry struct {
	Code     string
	Name     string
	Category string
	Floor    string
}

// parseResult is the outcome of parsing one page.
type parseResult struct {
	Entries []pageEntry
	// Sidebar holds codes that only the page's "popular genres" sidebar lists.
	// They are weaker evidence than the category lists — the sidebar is not
	// localised consistently, so its names cannot be trusted for every locale —
	// and are therefore kept separate for the merge layer to treat accordingly.
	Sidebar []pageEntry
	// Blocks is the number of category headings found. It is reported so callers
	// can log what the page looked like when something else went wrong.
	Blocks int
}

// ParseLimits bounds what a single page may contain. A page outside these bounds
// is rejected rather than stored: the table is only 380-odd codes, so a page
// with 12 entries means the markup moved, not that the catalogue shrank.
type ParseLimits struct {
	// MinItems is the smallest plausible page size.
	MinItems int
	// MaxItems is the largest plausible page size.
	MaxItems int
	// MinBlocks is the smallest plausible number of category headings. The
	// smallest real page (all-ages doujin) has six.
	MinBlocks int
}

// DefaultParseLimits are used when a caller passes a zero ParseLimits.
func DefaultParseLimits() ParseLimits {
	return ParseLimits{MinItems: 40, MaxItems: 600, MinBlocks: 4}
}

func (l ParseLimits) withDefaults() ParseLimits {
	d := DefaultParseLimits()
	if l.MinItems <= 0 {
		l.MinItems = d.MinItems
	}
	if l.MaxItems <= 0 {
		l.MaxItems = d.MaxItems
	}
	if l.MinBlocks <= 0 {
		l.MinBlocks = d.MinBlocks
	}
	return l
}

// ParseError reports a page that did not look the way the scraper requires. Every
// such error is fatal for that page: the caller keeps the previous data.
type ParseError struct {
	Floor  string
	Locale Locale
	Reason string
	Detail string
}

func (e *ParseError) Error() string {
	if e.Detail == "" {
		return fmt.Sprintf("genre list %s/%s: %s", e.Floor, e.Locale, e.Reason)
	}
	return fmt.Sprintf("genre list %s/%s: %s (%s)", e.Floor, e.Locale, e.Reason, e.Detail)
}

func parseErrorf(floor string, loc Locale, reason, format string, args ...any) *ParseError {
	return &ParseError{Floor: floor, Locale: loc, Reason: reason, Detail: fmt.Sprintf(format, args...)}
}

// The selectors below are the whole DOM contract. They are deliberately few: the
// page is a human-facing document that is redesigned occasionally, and every
// selector is a thing that can break.
const (
	selWrapper   = "div.versatility_linklist_wrapper"
	selBlockH2   = "h2.versatility_linklist_title"
	selBlockList = "ul.versatility_linklist"
	selCount     = "span.number"

	// The sidebar lists a handful of popular genres under #slide_keyword. It
	// occasionally carries a code the category lists omit (491 "女性向け" is only
	// there, on /soft), so it is worth reading — but its names are not localised
	// the same way and its counts use a different span, so it is read separately
	// and never allowed to overwrite a category-list name.
	selSidebar      = "#slide_keyword"
	selSidebarList  = "ul.list_content_text"
	selSidebarCount = "span"
)

// genreHrefRe matches the only link shape accepted as a genre. The floor is
// captured so a cross-floor link (which happens in the "other floors" sidebar)
// cannot be mistaken for an entry on the page being parsed.
var genreHrefRe = regexp.MustCompile(`/works/genre/=/(?:genre/)?(\d{3,4})/?$`)

// ParseListPage extracts the genre entries from one rendered genre list page.
//
// The page contains the same codes twice: once in the category lists this
// function reads, and once in a "popular genres" sidebar whose counts use a
// different span class. Only the category lists are read; the sidebar is ignored
// so its different count markup can never leak into a name.
func ParseListPage(floor string, loc Locale, body []byte, limits ParseLimits) (*parseResult, error) {
	limits = limits.withDefaults()

	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return nil, parseErrorf(floor, loc, "unparsable HTML", "%v", err)
	}

	// A localised page that silently serves the wrong language would be stored as
	// wrong-language names. The <html lang> attribute is the cheapest signal.
	if lang, ok := doc.Find("html").First().Attr("lang"); ok {
		if want := LocaleHTMLLang[loc]; want != "" && !strings.HasPrefix(strings.ToLower(strings.TrimSpace(lang)), want) {
			return nil, parseErrorf(floor, loc, "page language mismatch", "html lang=%q, wanted prefix %q", lang, want)
		}
	}

	wrapper := doc.Find(selWrapper).First()
	if wrapper.Length() == 0 {
		return nil, parseErrorf(floor, loc, "genre list container not found", "selector %s", selWrapper)
	}

	res := &parseResult{}
	seen := map[string]string{} // code -> category, to detect duplicates

	blocks := wrapper.Find(selBlockH2)
	if blocks.Length() < limits.MinBlocks {
		return nil, parseErrorf(floor, loc, "too few category blocks", "found %d, need at least %d", blocks.Length(), limits.MinBlocks)
	}

	var firstErr error
	blocks.EachWithBreak(func(_ int, heading *goquery.Selection) bool {
		category := collapseSpace(heading.Text())
		if category == "" {
			firstErr = parseErrorf(floor, loc, "category heading is empty", "")
			return false
		}

		list := heading.Next()
		if list.Length() == 0 || !list.Is(selBlockList) {
			firstErr = parseErrorf(floor, loc, "category heading is not followed by a genre list", "category %q", category)
			return false
		}

		var blockErr error
		list.Find("a[href]").EachWithBreak(func(_ int, a *goquery.Selection) bool {
			href, _ := a.Attr("href")
			m := genreHrefRe.FindStringSubmatch(strings.TrimSpace(href))
			if m == nil {
				// Not a genre link at all. The list is supposed to contain only
				// genre links; anything else means the markup moved.
				blockErr = parseErrorf(floor, loc, "unexpected link inside a genre list", "category %q href %q", category, href)
				return false
			}
			if !strings.Contains(href, "/"+floor+"/") {
				blockErr = parseErrorf(floor, loc, "genre link points at another floor", "category %q href %q", category, href)
				return false
			}

			code := m[1]
			if !entryCodeRe.MatchString(code) {
				blockErr = parseErrorf(floor, loc, "genre code is not 3-4 digits", "%q", code)
				return false
			}

			name := entryName(a)
			if name == "" {
				blockErr = parseErrorf(floor, loc, "genre name is empty", "code %s", code)
				return false
			}
			if err := validateName(name); err != nil {
				blockErr = parseErrorf(floor, loc, "genre name rejected", "code %s: %v", code, err)
				return false
			}
			if prev, dup := seen[code]; dup && prev != category {
				blockErr = parseErrorf(floor, loc, "genre code appears under two categories", "code %s: %q and %q", code, prev, category)
				return false
			}
			seen[code] = category

			res.Entries = append(res.Entries, pageEntry{Code: code, Name: name, Category: category, Floor: floor})
			return true
		})
		if blockErr != nil {
			firstErr = blockErr
			return false
		}
		if n := list.Find("a[href]").Length(); n == 0 {
			firstErr = parseErrorf(floor, loc, "category block has no entries", "category %q", category)
			return false
		}
		res.Blocks++
		return true
	})
	if firstErr != nil {
		return nil, firstErr
	}

	if n := len(res.Entries); n < limits.MinItems || n > limits.MaxItems {
		return nil, parseErrorf(floor, loc, "page has an implausible number of genres",
			"found %d, want %d-%d", n, limits.MinItems, limits.MaxItems)
	}

	// The same code listed twice within one category is harmless duplication of
	// the same fact; collapse it so downstream counting is exact.
	res.Entries = dedupeEntries(res.Entries)
	res.Sidebar = parseSidebar(doc, floor, res.Entries)
	return res, nil
}

// parseSidebar reads the popular-genre sidebar, keeping only codes the category
// lists did not already provide.
//
// The sidebar is optional: a page without it, or with it restructured, simply
// contributes nothing. That is deliberate — it is a convenience list, not the
// catalogue, and a missing sidebar must never fail a refresh.
func parseSidebar(doc *goquery.Document, floor string, known []pageEntry) []pageEntry {
	heading := doc.Find(selSidebar).First()
	if heading.Length() == 0 {
		return nil
	}

	// The structure is:
	//
	//	<div id="slide_keyword" class="list_head"><h4>ジャンル</h4></div>
	//	<div class="list_content"><ul class="list_content_text">…</ul></div>
	//
	// so the list is inside the heading's *next sibling*, not a descendant of the
	// heading or of its parent. The parent also holds the works-by-format and
	// event lists, which is why searching it broadly would pick the wrong one.
	list := heading.NextAllFiltered("div.list_content").First().Find(selSidebarList).First()
	if list.Length() == 0 {
		// A redesign may nest them differently. Fall back to the first such list
		// in the heading's parent, which is still the genre list far more often
		// than not.
		list = heading.Parent().Find(selSidebarList).First()
	}
	if list.Length() == 0 {
		return nil
	}

	have := make(map[string]bool, len(known))
	for _, e := range known {
		have[e.Code] = true
	}

	var out []pageEntry
	list.Find("a[href]").Each(func(_ int, a *goquery.Selection) {
		href, _ := a.Attr("href")
		m := genreHrefRe.FindStringSubmatch(strings.TrimSpace(href))
		if m == nil || !strings.Contains(href, "/"+floor+"/") {
			return
		}
		code := m[1]
		if have[code] || !entryCodeRe.MatchString(code) {
			return
		}
		clone := a.Clone()
		clone.Find(selSidebarCount).Remove()
		name := collapseSpace(clone.Text())
		if name == "" || validateName(name) != nil {
			return
		}
		have[code] = true
		out = append(out, pageEntry{Code: code, Name: name, Category: "", Floor: floor})
	})
	return out
}

// entryName reads an anchor's label, dropping the catalogue count that follows it.
//
// The count lives in span.number; reading the anchor's raw text would produce
// "ASMR (9,556)". Cloning keeps the original document untouched.
func entryName(a *goquery.Selection) string {
	clone := a.Clone()
	clone.Find(selCount).Remove()
	return collapseSpace(clone.Text())
}

// collapseSpace turns runs of whitespace (including the newlines the page's
// indentation produces) into single spaces, and trims.
func collapseSpace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func dedupeEntries(in []pageEntry) []pageEntry {
	seen := make(map[string]bool, len(in))
	out := in[:0]
	for _, e := range in {
		if seen[e.Code] {
			continue
		}
		seen[e.Code] = true
		out = append(out, e)
	}
	return out
}

// sortEntries orders entries by numeric code, which is the canonical order of the
// table and of every JSON document this package writes.
func sortEntries(entries []pageEntry) {
	sort.SliceStable(entries, func(i, j int) bool {
		return compareCode(entries[i].Code, entries[j].Code) < 0
	})
}
