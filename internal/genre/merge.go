package genre

import (
	"sort"
	"strings"
)

// index maps codes to positions in Table.Items.
func (t *Table) index() map[string]int {
	m := make(map[string]int, len(t.Items))
	for i := range t.Items {
		m[t.Items[i].Code] = i
	}
	return m
}

// ensure returns a pointer to the entry for code, appending one if needed.
func (t *Table) ensure(code string, idx map[string]int) *Entry {
	if i, ok := idx[code]; ok {
		return &t.Items[i]
	}
	t.Items = append(t.Items, Entry{
		Code:       code,
		Names:      Names{},
		Categories: Categories{},
		Floors:     Floors{},
	})
	idx[code] = len(t.Items) - 1
	return &t.Items[len(t.Items)-1]
}

// mergeLocale folds one locale's crawl into dst.
//
// Semantics, which the whole anti-pollution design rests on:
//
//   - every code the crawl returned gets this locale's name, category and floors;
//   - a code that carried this locale before and is absent now loses *only* this
//     locale — its other languages, and the entry itself, survive;
//   - an entry left with no locale at all is marked retired rather than deleted,
//     because old works still reference its code;
//   - prev is used only for bookkeeping (first-seen) and to know which codes to
//     retire, never as a source of names;
//   - the page's popular-genre sidebar is a *last-resort addition only*: it may
//     introduce a code the category lists omit, but it may never rename one,
//     because its labels are not localised consistently.
func mergeLocale(dst *Table, loc Locale, lr LocaleResult, prev *Table) {
	idx := dst.index()
	crawled := make(map[string]bool)

	// Group by code first: a code may appear on several floors, and its name must
	// agree across them.
	names := make(map[string]string)
	categories := make(map[string]string)
	floors := make(map[string][]string)
	winner := make(map[string]string)
	for _, e := range lr.Entries() {
		if existing, ok := names[e.Code]; ok && existing != e.Name {
			// Two floors disagree about a name. Prefer the tab floor, and among
			// tab floors prefer the one earliest in the canonical floor order.
			// The tie-break has to be deterministic: "whichever page was crawled
			// last" would make the result depend on floor ordering.
			if floorRank(e.Floor) >= floorRank(winner[e.Code]) {
				continue
			}
		}
		names[e.Code] = e.Name
		categories[e.Code] = e.Category
		winner[e.Code] = e.Floor
		floors[e.Code] = append(floors[e.Code], e.Floor)
	}

	for code, name := range names {
		e := dst.ensure(code, idx)
		crawled[code] = true

		e.Names[loc] = name
		e.Categories[loc] = categories[code]
		e.Floors[loc] = append([]string(nil), floors[code]...)

		if e.Retired {
			// It came back: un-retire rather than leave a tombstone that hides a
			// live code from the default response.
			e.Retired = false
			e.RetiredAt = ""
		}
		if e.FirstSeen == "" {
			e.FirstSeen = prevFirstSeen(prev, code)
			if e.FirstSeen == "" {
				e.FirstSeen = dst.GeneratedAt
			}
		}
	}

	// The sidebar is weaker evidence: add codes it alone lists, but never let it
	// overwrite a name the category lists already provided, and never let its
	// absence remove anything.
	for _, e := range lr.SidebarEntries() {
		if crawled[e.Code] {
			continue
		}
		entry := dst.ensure(e.Code, idx)
		if _, already := entry.Names[loc]; already {
			// A previous refresh learned this code's name for this locale from a
			// category list. Keep it: the sidebar label is not authoritative.
			//
			// The code still counts as seen: the page does list it, so the
			// removal pass below must not treat it as gone.
			crawled[e.Code] = true
			continue
		}
		entry.Names[loc] = e.Name
		// The sidebar has no category heading of its own, so the code inherits the
		// category another locale already assigned to it. Falling back to a
		// literal placeholder would be worse than useless: the category is
		// per-locale data, and a made-up one would be indistinguishable from a
		// real heading in the API.
		entry.Categories[loc] = inheritedCategory(entry, loc)
		entry.Floors[loc] = []string{e.Floor}
		crawled[e.Code] = true
		if entry.Retired {
			entry.Retired = false
			entry.RetiredAt = ""
		}
		if entry.FirstSeen == "" {
			entry.FirstSeen = firstNonEmptyStr(prevFirstSeen(prev, e.Code), dst.GeneratedAt)
		}
	}

	// Clear this locale from codes the page no longer lists.
	for i := range dst.Items {
		e := &dst.Items[i]
		if crawled[e.Code] {
			continue
		}
		if _, had := e.Names[loc]; !had {
			continue
		}
		delete(e.Names, loc)
		delete(e.Categories, loc)
		delete(e.Floors, loc)
	}

	recompute(dst)
}

// recompute refreshes the derived fields and retires entries no locale describes
// any more.
//
// Retirement rather than deletion is the whole point: a code that vanished from
// the catalogue is still referenced by works already on disk, and a code that
// comes back must be restored rather than re-added (so its history survives).
//
// An entry can only lose every locale when the crawl was authoritative for all of
// them — the first run, a full resync, or a single-locale run where that locale
// was the last one still listing the code. Clearing one locale leaves the others,
// so an ordinary weekly refresh can never retire a code that another language
// still lists.
func recompute(t *Table) {
	for i := range t.Items {
		e := &t.Items[i]
		if len(e.Names) == 0 {
			if !e.Retired {
				e.Retired = true
				e.RetiredAt = firstNonEmptyStr(t.CheckedAt, t.GeneratedAt)
			}
			e.Groups = []Group{}
			continue
		}
		e.Groups = DeriveGroups(e.Floors)
	}
}

func firstNonEmptyStr(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// inheritedCategory finds a category for loc from the entry's other locales, which
// is the only honest answer when a code was discovered through the sidebar.
func inheritedCategory(e *Entry, loc Locale) string {
	for _, other := range Locales {
		if other == loc {
			continue
		}
		if c := strings.TrimSpace(e.Categories[other]); c != "" {
			return c
		}
	}
	return ""
}

func prevFirstSeen(prev *Table, code string) string {
	if prev == nil {
		return ""
	}
	if e, ok := prev.ByCode(code); ok {
		return e.FirstSeen
	}
	return ""
}

// localeView renders the comparable facts about one locale, so two tables can be
// compared without caring about the other languages.
func localeView(t *Table, loc Locale) map[string]string {
	out := make(map[string]string, len(t.Items))
	for _, e := range t.Items {
		name := strings.TrimSpace(e.Names[loc])
		if name == "" {
			continue
		}
		fl := append([]string(nil), e.Floors[loc]...)
		sort.Strings(fl)
		out[e.Code] = name + "\x00" + e.Categories[loc] + "\x00" + strings.Join(fl, ",")
	}
	return out
}

// sameLocale reports whether two tables agree on one locale. This is the cheap
// comparison that decides whether the other languages need fetching at all.
func sameLocale(a, b *Table, loc Locale) bool {
	if a == nil || b == nil {
		return a == b
	}
	av, bv := localeView(a, loc), localeView(b, loc)
	if len(av) != len(bv) {
		return false
	}
	for code, v := range av {
		if bv[code] != v {
			return false
		}
	}
	return true
}

// floorRank orders floors by their canonical position. A lower rank wins a name
// conflict, so the tab floors (which come first) take precedence over sub-floors
// and the tie-break is stable across runs.
func floorRank(floor string) int {
	for i, f := range DefaultFloors {
		if f == floor {
			return i
		}
	}
	return len(DefaultFloors)
}
