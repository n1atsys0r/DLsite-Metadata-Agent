// Package dlsite implements the DLsite source for the metadata API.
//
// Two upstream calls are available and they serve different purposes:
//
//	/{floor}/api/=/product.json?workno={ID}   structured catalogue record
//	/{floor}/work/=/product_id/{ID}.html      rendered page with the long body
//
// The JSON record is the primary source because it is complete, stable and
// cheap (≈8 KB compressed). The page is fetched only when a long description is
// wanted, and its failure is never fatal.
package dlsite

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/rosystain/dlma-api/internal/core"
	"github.com/rosystain/dlma-api/internal/httpx"
)

// SourceName is the value exposed as work.source.
const SourceName = "dlsite"

const defaultBaseURL = "https://www.dlsite.com"

// Options configures the provider.
type Options struct {
	// BaseURL overrides https://www.dlsite.com (tests point this at an
	// httptest server).
	BaseURL string
	// Floor is the site prefix used for the JSON endpoint. It does not affect
	// which works are reachable — the endpoint resolves the real floor from the
	// identifier — so the default is fine for every ID type.
	Floor string
	// DescriptionMode is the default for callers that do not override it:
	// "full", "summary" or "none".
	DescriptionMode string
}

// Provider resolves DLsite identifiers.
type Provider struct {
	client   *httpx.Client
	baseURL  string
	floor    string
	descMode string
}

// New builds a provider. A nil client is rejected at construction time rather
// than failing every request later.
func New(client *httpx.Client, opts Options) *Provider {
	base := strings.TrimRight(opts.BaseURL, "/")
	if base == "" {
		base = defaultBaseURL
	}
	floor := strings.TrimSpace(opts.Floor)
	if floor == "" {
		floor = "maniax"
	}
	mode := opts.DescriptionMode
	switch mode {
	case DescriptionFull, DescriptionSummary, DescriptionNone:
	case "":
		mode = DescriptionFull
	default:
		mode = DescriptionFull
	}
	return &Provider{client: client, baseURL: base, floor: floor, descMode: mode}
}

// Name implements core.Provider.
func (p *Provider) Name() string { return SourceName }

// Supports implements core.Provider. It accepts the canonical upper-case form
// produced by the registry.
func (p *Provider) Supports(id string) bool { return supports(id) }

// Fetch implements core.Provider.
//
// It resolves the identifier, reads the catalogue record, and — depending on the
// description mode — enriches the result with the rendered page's body text.
func (p *Provider) Fetch(ctx context.Context, id string) (*core.Work, error) {
	return p.FetchWithOptions(ctx, id, core.FetchOptions{})
}

// FetchWithOptions is Fetch with per-request options.
func (p *Provider) FetchWithOptions(ctx context.Context, id string, opts core.FetchOptions) (*core.Work, error) {
	canonical, err := NormalizeID(id)
	if err != nil {
		return nil, err
	}

	mode := opts.Description
	switch mode {
	case core.DescriptionFull, core.DescriptionSummary, core.DescriptionNone:
	case "":
		mode = p.descMode
	default:
		mode = p.descMode
	}

	record, err := p.fetchRecord(ctx, canonical)
	if err != nil {
		return nil, err
	}

	var page *pageContent
	if mode == core.DescriptionFull {
		// Only the long-form mode needs the rendered page. Fetching it for
		// summary mode would cost an extra upstream request for a body the
		// caller will not receive.
		//
		// Page failures degrade to the JSON summary rather than failing the
		// request: the summary is always present and callers that need the body
		// can retry with ?refresh=1.
		page = p.fetchPage(ctx, record, canonical)
	}

	work := buildWork(record, page, canonical, mode)
	if opts.IncludeRaw {
		work.Raw = rawRecord(record)
	}
	return work, nil
}

// rawRecord returns the untouched upstream JSON element for ?raw=1 responses.
func rawRecord(rec *productRecord) []byte {
	if len(rec.raw) == 0 {
		return nil
	}
	return rec.raw
}

// fetchRecord reads and validates the catalogue record.
func (p *Provider) fetchRecord(ctx context.Context, id string) (*productRecord, error) {
	url := p.baseURL + "/" + p.floor + "/api/=/product.json?workno=" + id

	resp, err := p.client.Get(ctx, url)
	if err != nil {
		return nil, classify(err, "product.json")
	}

	record, err := decodeProduct(resp.Body)
	if err != nil {
		return nil, core.NewUpstream(SourceName, err)
	}
	if record == nil {
		// The endpoint answers 200 with [] for unknown identifiers; there is no
		// status code to rely on.
		return nil, core.NewNotFound(SourceName, id)
	}
	if strings.TrimSpace(record.Workno) == "" && strings.TrimSpace(record.WorkName) == "" {
		// A placeholder record: DLsite returns one for some unpublished or
		// removed works, carrying only prices and a synthetic title.
		return nil, core.NewNotFound(SourceName, id)
	}
	return record, nil
}

// fetchPage reads the rendered work page and extracts the body sections.
//
// The page is requested from the floor the record reports, which avoids a 301
// hop: a BJ id under /maniax redirects to /books.
func (p *Provider) fetchPage(ctx context.Context, rec *productRecord, id string) *pageContent {
	floor := rec.SiteID
	if floor == "" {
		floor = p.floor
	}
	// locale=ja_JP pins the Japanese edition. Without it DLsite serves a
	// machine-translated page for some works, and the field labels differ.
	url := p.baseURL + "/" + floor + "/work/=/product_id/" + id + ".html?locale=ja_JP"

	resp, err := p.client.Get(ctx, url)
	if err != nil {
		return nil
	}
	if resp.Status != http.StatusOK {
		return nil
	}

	page, err := parsePage(resp.Body)
	if err != nil {
		return nil
	}
	return page
}

// classify turns a transport/status error into the service's error model.
func classify(err error, what string) error {
	var statusErr *httpx.StatusError
	if errors.As(err, &statusErr) {
		if statusErr.IsNotFound() {
			return core.NewNotFound(SourceName, what)
		}
		return core.NewUpstream(SourceName, err)
	}
	if httpx.IsTimeout(err) || errors.Is(err, context.DeadlineExceeded) {
		return core.NewUpstreamTimeout(SourceName, err)
	}
	if errors.Is(err, httpx.ErrBudget) || errors.Is(err, context.Canceled) {
		return core.NewUpstream(SourceName, err)
	}
	return core.NewUpstream(SourceName, err)
}
