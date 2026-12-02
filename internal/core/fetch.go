package core

// FetchOptions is the per-request configuration a provider receives.
//
// It is a struct rather than a single mode string because the set of knobs grows
// (raw payloads, language preference) and positional parameters make the call
// sites unreadable.
type FetchOptions struct {
	// Description selects the long-form body: "full", "summary" or "none".
	// An empty value leaves the provider's own default in place.
	Description string
	// IncludeRaw asks the provider to attach the upstream payload it mapped from.
	// It is opt-in because the payload is large and its schema is internal.
	IncludeRaw bool
}

// Description modes shared by every provider that has a notion of body text.
const (
	DescriptionFull    = "full"
	DescriptionSummary = "summary"
	DescriptionNone    = "none"
)
