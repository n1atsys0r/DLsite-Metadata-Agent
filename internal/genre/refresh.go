package genre

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"
)

// RefreshOptions configures one refresh pass.
type RefreshOptions struct {
	// Locales is the full set of languages the table carries. The first one is
	// used for change detection; the rest are only fetched when something
	// changed.
	Locales []Locale
	// DetectLocale is the language compared first. Defaults to the first entry
	// of Locales.
	DetectLocale Locale
	// MaxAdded bounds how many codes may be added, removed or renamed in one
	// refresh before the result is quarantined. Zero uses the default.
	MaxAdded int
	// MaxRemovedPct bounds what fraction of the live table may disappear in one
	// refresh. Zero uses the default.
	MaxRemovedPct int
	// MaxShrinkPct bounds how much smaller the whole table may become relative to
	// the stored one. It catches a partial render that is structurally perfect:
	// every page parsed, every name valid, just fewer of them. Zero uses the
	// default.
	MaxShrinkPct int
	// FullResyncInterval forces every locale to be fetched when the last full
	// sync is older than this. Zero disables the check.
	FullResyncInterval time.Duration
	// MinCodes and MaxCodes bound the plausible size of the whole table when there
	// is no previous one. Zero uses the defaults, which are sized for the real
	// catalogue; tests that run against small fixtures lower MinCodes.
	MinCodes int
	MaxCodes int
	// Baseline is the size of the stored table, when there is one. It is set by the
	// refresher, not by the caller.
	Baseline int
	// DryRun parses and compares but never writes.
	DryRun bool
}

// Defaults for RefreshOptions.
const (
	DefaultMaxAdded      = 20
	DefaultMaxRemovedPct = 10
	DefaultMaxShrinkPct  = 40
	DefaultFullResync    = 720 * time.Hour

	// The absolute bounds apply only when there is nothing to compare against.
	// Once a table exists, its own size is the far better yardstick: the catalogue
	// grows slowly and a sudden drop is the signal worth acting on.
	minPlausibleCodeCount = 100
	maxPlausibleCodeCount = 1200
)

func (o RefreshOptions) withDefaults() RefreshOptions {
	if len(o.Locales) == 0 {
		o.Locales = []Locale{LocaleJA, LocaleZH, LocaleEN}
	}
	if o.DetectLocale == "" {
		o.DetectLocale = o.Locales[0]
	}
	if o.MaxAdded <= 0 {
		o.MaxAdded = DefaultMaxAdded
	}
	if o.MaxRemovedPct <= 0 {
		o.MaxRemovedPct = DefaultMaxRemovedPct
	}
	if o.MaxShrinkPct <= 0 {
		o.MaxShrinkPct = DefaultMaxShrinkPct
	}
	if o.MinCodes <= 0 {
		o.MinCodes = minPlausibleCodeCount
	}
	if o.MaxCodes <= 0 {
		o.MaxCodes = maxPlausibleCodeCount
	}
	return o
}

// Outcome is what a refresh did.
type Outcome string

const (
	// OutcomeCreated means there was no table and one was built.
	OutcomeCreated Outcome = "created"
	// OutcomeUnchanged means the detected locale matched the stored table, so no
	// other language was fetched.
	OutcomeUnchanged Outcome = "unchanged"
	// OutcomeUpdated means the table changed within the thresholds and was
	// written.
	OutcomeUpdated Outcome = "updated"
	// OutcomeQuarantined means the change was too large to trust. The live table
	// was not touched; the candidate was written beside it.
	OutcomeQuarantined Outcome = "quarantined"
	// OutcomeFailed means the refresh produced nothing usable.
	OutcomeFailed Outcome = "failed"
	// OutcomeSkipped means another refresh held the lock, or DryRun was set.
	OutcomeSkipped Outcome = "skipped"
)

// Result describes a refresh pass. It is returned rather than only logged so the
// CLI and the HTTP handler can both present it.
type Result struct {
	Outcome Outcome
	// Reason explains a quarantine or a failure in one sentence.
	Reason string
	// Table is the table that is live after the refresh (unchanged on
	// quarantine and failure).
	Table *Table
	// Candidate is the table that was quarantined, if any.
	Candidate *Table

	// Added lists codes the catalogue gained. Restored lists codes that had been
	// retired and are live again. Removed lists codes that are now retired: they
	// are kept in the file, never deleted, because old works still reference
	// them. Renamed lists codes whose name changed in any locale.
	Added    []string
	Removed  []string
	Renamed  []string
	Restored []string

	// LocalesFetched lists the languages actually requested upstream. It is the
	// evidence for "an unchanged refresh costs one language, not three".
	LocalesFetched []Locale
	// Warnings collects non-fatal problems: a sub-floor that failed, or a
	// language whose page failed and whose previous values were kept.
	Warnings []string
	// Duration is how long the pass took.
	Duration time.Duration
}

// Changed reports whether the live table's content differs from before.
func (r *Result) Changed() bool {
	switch r.Outcome {
	case OutcomeCreated, OutcomeUpdated, OutcomeQuarantined:
		return true
	}
	return false
}

// Summary renders a one-line account of the pass, for logs and the CLI.
func (r *Result) Summary() string {
	if r == nil {
		return "no refresh has run"
	}
	s := string(r.Outcome)
	if r.Reason != "" {
		s += ": " + r.Reason
	}
	return fmt.Sprintf("%s (added=%d removed=%d renamed=%d restored=%d locales=%v in %s)",
		s, len(r.Added), len(r.Removed), len(r.Renamed), len(r.Restored),
		r.LocalesFetched, r.Duration.Round(time.Millisecond))
}

// Refresher owns the refresh policy: when to fetch, what counts as a change, and
// when a change is too suspicious to keep.
//
// Only one refresh runs at a time; a concurrent caller gets OutcomeSkipped rather
// than a second crawl.
type Refresher struct {
	fetcher *Fetcher
	store   *Store
	logger  *slog.Logger
	now     func() time.Time

	mu     sync.Mutex
	table  *Table
	last   *Result
	loaded bool

	// publishedTable and publishedLast are what readers observe. They are written
	// while mu is held, but read without it: a refresh holds mu for the whole
	// crawl (tens of seconds on a cold start), and a health probe must not queue
	// behind it.
	publishedTable atomic.Pointer[Table]
	publishedLast  atomic.Pointer[Result]
}

// RefresherOptions configures a Refresher.
type RefresherOptions struct {
	Fetcher *Fetcher
	Store   *Store
	Logger  *slog.Logger
	// Now is injectable for tests.
	Now func() time.Time
}

// NewRefresher builds a Refresher.
func NewRefresher(opts RefresherOptions) *Refresher {
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	return &Refresher{
		fetcher: opts.Fetcher,
		store:   opts.Store,
		logger:  logger,
		now:     now,
	}
}

// Load reads the stored table once. A corrupt or unknown-schema file is reported
// but never repaired automatically: an operator decides.
func (r *Refresher) Load() (*Table, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.loadLocked()
}

func (r *Refresher) loadLocked() (*Table, error) {
	if r.loaded {
		return r.table, nil
	}
	t, err := r.store.Load()
	if err != nil {
		return nil, err
	}
	r.table = t
	r.loaded = true
	r.publishedTable.Store(t)
	return r.table, nil
}

// Table returns the current live table, or nil when none has been loaded.
//
// The returned pointer must be treated as read-only: a refresh publishes a new
// table instead of mutating this one.
func (r *Refresher) Table() *Table {
	return r.publishedTable.Load()
}

// publishLast records the result of a pass for readers. The caller holds mu.
func (r *Refresher) publishLast(res *Result) {
	r.last = res
	r.publishedLast.Store(res)
}

// LastResult returns the most recent refresh result, if any.
func (r *Refresher) LastResult() *Result {
	return r.publishedLast.Load()
}

// StorePath returns the path of the live table file, for log lines and error
// messages that need to point an operator at the right file.
func (r *Refresher) StorePath() string { return r.store.Path(FileName) }

// StoreDir returns the directory the table lives in.
func (r *Refresher) StoreDir() string { return r.store.Dir() }

// Candidate returns the quarantined table on disk, if any.
func (r *Refresher) Candidate() *Table {
	t, err := r.store.LoadCandidate()
	if err != nil {
		r.logger.Warn("genre candidate file is unreadable", "error", err)
		return nil
	}
	return t
}

// Refresh runs one pass.
//
// The algorithm is biased towards keeping the stored table:
//
//  1. Fetch only the detection locale and diff it against what is stored.
//  2. If nothing changed, record that we looked and stop. No other language is
//     fetched, which is what keeps a weekly refresh at 13 requests, not 39.
//  3. If something changed, fetch the other locales too, merge, and check the
//     size of the change against the thresholds.
//  4. Anything that does not look like a normal catalogue edit — a markup change,
//     a truncated page, a wholesale rename — is written to the candidate file and
//     the live table is left alone.
func (r *Refresher) Refresh(ctx context.Context, opts RefreshOptions) *Result {
	opts = opts.withDefaults()

	r.mu.Lock()
	defer r.mu.Unlock()

	start := r.now()
	res := &Result{Outcome: OutcomeFailed}

	prev, err := r.loadLocked()
	if err != nil {
		// A file we cannot read is not a file we may overwrite.
		res.Reason = fmt.Sprintf("stored table is unusable: %v", err)
		res.Warnings = append(res.Warnings, res.Reason)
		r.publishLast(res)
		return res
	}

	// Cross-process guard: a CLI run and the background refresher must not race
	// on the same directory.
	lock, lockErr := r.store.AcquireLock()
	if lockErr != nil {
		if errors.Is(lockErr, ErrLocked) {
			res.Outcome = OutcomeSkipped
			res.Reason = "another refresh is in progress"
			res.Table = prev
			r.publishLast(res)
			return res
		}
		res.Reason = fmt.Sprintf("cannot take the refresh lock: %v", lockErr)
		res.Warnings = append(res.Warnings, res.Reason)
		res.Table = prev
		r.publishLast(res)
		return res
	}
	defer lock.Release()

	// ── step 1: the detection locale ────────────────────────────────────────
	detect := opts.DetectLocale
	first := r.fetcher.FetchLocale(ctx, detect)
	res.LocalesFetched = append(res.LocalesFetched, detect)
	res.Warnings = append(res.Warnings, first.Warnings()...)

	if !first.OK() {
		res.Reason = fmt.Sprintf("detection locale %s failed: %v", detect, first.Err)
		res.Warnings = append(res.Warnings, res.Reason)
		res.Table = prev
		res.Duration = r.now().Sub(start)
		r.publishLast(res)
		return res
	}

	// Compare like with like: a table holding only the detection locale against
	// the previous table's view of that same locale.
	opts.Baseline = 0
	if prev != nil {
		opts.Baseline = prev.LiveCount()
	}
	probe := r.buildSingleLocale(detect, first, prev)
	if err := r.checkPlausible(probe, opts); err != nil {
		res.Reason = err.Error()
		res.Warnings = append(res.Warnings, res.Reason)
		res.Table = prev
		res.Duration = r.now().Sub(start)
		r.publishLast(res)
		return res
	}

	now := r.now().UTC().Format(time.RFC3339)

	// A due full resync fetches every locale even when nothing appears to have
	// changed. This is the only thing that repairs a translation-only rename,
	// which a single-locale diff can never see.
	fullSync := prev == nil || prev.FullSyncDue(r.now(), opts.FullResyncInterval)

	// ── step 2: did anything actually change? ───────────────────────────────
	if !fullSync && sameLocale(prev, probe, detect) {
		updated := prev.Clone()
		updated.CheckedAt = now
		updated.Seal()

		res.Outcome = OutcomeUnchanged
		res.Table = updated
		res.Duration = r.now().Sub(start)
		if opts.DryRun {
			res.Outcome = OutcomeSkipped
			res.Reason = "dry run: nothing was written"
			res.Table = prev
			r.publishLast(res)
			return res
		}
		if err := r.store.Save(updated); err != nil {
			res.Outcome = OutcomeFailed
			res.Reason = fmt.Sprintf("save unchanged table: %v", err)
			res.Warnings = append(res.Warnings, res.Reason)
			res.Table = prev
			r.publishLast(res)
			return res
		}
		r.table = updated
		r.publishedTable.Store(updated)
		r.publishLast(res)
		return res
	}

	// ── step 3: a change, or a due full resync. fetch the rest ──────────────
	var next *Table
	if prev == nil {
		next = NewTable()
	} else {
		// Start from the stored table so a language whose page fails keeps its
		// previous values, and so removals are observable as "went from live to
		// retired" rather than "vanished".
		next = prev.Clone()
	}
	next.Source = r.source(opts)
	mergeLocale(next, detect, first, prev)

	locales := append([]Locale(nil), opts.Locales...)
	for _, loc := range locales {
		if loc == detect {
			continue
		}
		lr := r.fetcher.FetchLocale(ctx, loc)
		res.LocalesFetched = append(res.LocalesFetched, loc)
		res.Warnings = append(res.Warnings, lr.Warnings()...)
		if !lr.OK() {
			// A missing translation is not a reason to discard the refresh: the
			// previous values for that locale stay in place.
			res.Warnings = append(res.Warnings,
				fmt.Sprintf("locale %s not refreshed, keeping previous values: %v", loc, lr.Err))
			continue
		}
		mergeLocale(next, loc, lr, prev)
	}

	next.GeneratedAt = now
	next.CheckedAt = now
	if fullSync {
		next.LastFullSyncAt = now
	} else if prev != nil {
		next.LastFullSyncAt = prev.LastFullSyncAt
	}
	recompute(next)

	if err := r.checkPlausible(next, opts); err != nil {
		res.Reason = err.Error()
		res.Warnings = append(res.Warnings, res.Reason)
		res.Table = prev
		res.Duration = r.now().Sub(start)
		r.publishLast(res)
		return res
	}

	// ── step 4: thresholds ──────────────────────────────────────────────────
	r.diff(prev, next, res)
	res.Duration = r.now().Sub(start)

	if reason := r.judge(prev, next, res, opts); reason != "" {
		res.Outcome = OutcomeQuarantined
		res.Reason = reason
		res.Table = prev
		next.Seal()
		res.Candidate = next
		if !opts.DryRun {
			if err := r.store.SaveCandidate(next); err != nil {
				res.Reason = reason + "; also failed to write the candidate file: " + err.Error()
				res.Warnings = append(res.Warnings, err.Error())
			}
		}
		r.logger.Warn("genre refresh quarantined", "reason", reason,
			"added", len(res.Added), "removed", len(res.Removed), "renamed", len(res.Renamed))
		r.publishLast(res)
		return res
	}

	next.Seal()
	res.Table = next
	if prev == nil {
		res.Outcome = OutcomeCreated
	} else {
		res.Outcome = OutcomeUpdated
	}

	if opts.DryRun {
		res.Outcome = OutcomeSkipped
		res.Reason = "dry run: nothing was written"
		res.Table = prev
		r.publishLast(res)
		return res
	}

	if err := r.store.Save(next); err != nil {
		res.Outcome = OutcomeFailed
		res.Reason = fmt.Sprintf("save table: %v", err)
		res.Warnings = append(res.Warnings, res.Reason)
		res.Table = prev
		r.publishLast(res)
		return res
	}

	r.table = next
	r.publishedTable.Store(next)
	r.publishLast(res)
	r.logger.Info("genre table refreshed", "outcome", string(res.Outcome),
		"added", len(res.Added), "removed", len(res.Removed), "renamed", len(res.Renamed),
		"locales", res.LocalesFetched, "digest", next.Digest)
	return res
}

// buildSingleLocale builds a table holding one locale's crawl only. The other
// locales' values are deliberately absent: the comparison that follows must be
// about the detection locale alone.
func (r *Refresher) buildSingleLocale(loc Locale, lr LocaleResult, prev *Table) *Table {
	t := NewTable()
	t.Source = r.source(RefreshOptions{})
	mergeLocale(t, loc, lr, prev)
	return t
}

func (r *Refresher) source(opts RefreshOptions) Source {
	opts = opts.withDefaults()
	return Source{
		BaseURL: r.fetcher.baseURL,
		Floors:  append([]string(nil), r.fetcher.floors...),
		Locales: append([]Locale(nil), opts.Locales...),
	}
}

// checkPlausible rejects a table whose shape cannot be a real genre catalogue.
// This is the last line of defence before anything reaches disk.
//
// It normalizes first: merging appends entries in crawl order, and Validate is
// deliberately strict about canonical order so that an unsorted file can never be
// written.
func (r *Refresher) checkPlausible(t *Table, opts RefreshOptions) error {
	if t == nil {
		return errors.New("no table was built")
	}
	t.Normalize()
	n := t.LiveCount()

	if opts.Baseline > 0 {
		// A previous table exists, so its size is the meaningful reference. The
		// absolute bounds would reject a legitimate small deployment and accept a
		// catastrophic shrink, which is the opposite of what is wanted.
		if floor := opts.Baseline * (100 - opts.MaxShrinkPct) / 100; n < floor {
			return fmt.Errorf("table shrank from %d to %d live codes, below the %d%% "+
				"floor of %d; a partial render is likely", opts.Baseline, n, opts.MaxShrinkPct, floor)
		}
		if n > opts.MaxCodes {
			return fmt.Errorf("table has %d live codes, over the %d limit", n, opts.MaxCodes)
		}
	} else if n < opts.MinCodes || n > opts.MaxCodes {
		return fmt.Errorf("table has %d live codes, outside the plausible range %d-%d; "+
			"the page layout probably changed", n, opts.MinCodes, opts.MaxCodes)
	}

	if err := t.Validate(); err != nil {
		return fmt.Errorf("table failed validation: %w", err)
	}
	return nil
}

// judge returns a non-empty reason when the change must be quarantined.
func (r *Refresher) judge(prev, next *Table, res *Result, opts RefreshOptions) string {
	if prev == nil {
		// First run: only the absolute plausibility bounds apply, and those were
		// already checked.
		return ""
	}
	total := len(res.Added) + len(res.Removed) + len(res.Renamed)
	if total > opts.MaxAdded {
		return fmt.Sprintf("%d changes (added %d, removed %d, renamed %d) exceed the limit of %d; "+
			"a page redesign or an upstream anomaly is likely",
			total, len(res.Added), len(res.Removed), len(res.Renamed), opts.MaxAdded)
	}
	if live := prev.LiveCount(); live > 0 {
		if pct := len(res.Removed) * 100 / live; pct > opts.MaxRemovedPct {
			return fmt.Sprintf("%d codes disappeared (%d%% of %d), over the %d%% limit",
				len(res.Removed), pct, live, opts.MaxRemovedPct)
		}
	}
	return ""
}

// diff records what changed between prev and next.
//
// "Removed" means the code went from live to retired. It stays in the table: old
// works still reference it, and a code that reappears is restored rather than
// re-added.
func (r *Refresher) diff(prev, next *Table, res *Result) {
	if prev == nil {
		for _, e := range next.Items {
			if !e.Retired {
				res.Added = append(res.Added, e.Code)
			}
		}
		return
	}

	old := make(map[string]Entry, len(prev.Items))
	for _, e := range prev.Items {
		old[e.Code] = e
	}
	seen := make(map[string]bool, len(next.Items))

	for _, e := range next.Items {
		seen[e.Code] = true
		before, ok := old[e.Code]
		if !ok {
			if !e.Retired {
				res.Added = append(res.Added, e.Code)
			}
			continue
		}
		switch {
		case before.Retired && !e.Retired:
			res.Restored = append(res.Restored, e.Code)
		case !before.Retired && e.Retired:
			res.Removed = append(res.Removed, e.Code)
		}
		if renamed(before, e) {
			res.Renamed = append(res.Renamed, e.Code)
		}
	}
	for _, e := range prev.Items {
		if !seen[e.Code] && !e.Retired {
			res.Removed = append(res.Removed, e.Code)
		}
	}
}

// renamed reports whether any locale's name for a code changed. Category moves
// are not counted: DLsite re-splits headings between locales, and a move is not
// the kind of event that suggests a redesign.
func renamed(a, b Entry) bool {
	for _, loc := range Locales {
		if a.Name(loc) != b.Name(loc) {
			return true
		}
	}
	return false
}
