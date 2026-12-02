package httpapi

import (
	"encoding/json"

	"github.com/rosystain/dlma-api/internal/core"
)

// WorkResponse is the body of a successful single-work request.
//
// fetch describes how the answer was produced (useful when debugging caching or
// degradation); work is the metadata. The response carries no consumer-specific
// projection: shaping the data into a file format is the consumer's job.
type WorkResponse struct {
	SchemaVersion int        `json:"schema_version"`
	Fetch         FetchInfo  `json:"fetch"`
	Work          *core.Work `json:"work"`
	// Raw is the upstream payload as the provider received it, emitted only for
	// ?raw=1. It is embedded rather than escaped as a string so a caller can
	// inspect it directly.
	Raw json.RawMessage `json:"raw,omitempty"`
}

// FetchInfo records the provenance of a response.
type FetchInfo struct {
	Source    string   `json:"source"`
	SourceID  string   `json:"source_id"`
	FetchedAt string   `json:"fetched_at"`
	Cached    bool     `json:"cached"`
	Sources   []string `json:"sources"`
}

// BatchResponse is the body of a batch request. Partial success is normal: each
// failed identifier is reported in errors with the same envelope a single request
// would have produced.
type BatchResponse struct {
	SchemaVersion int                      `json:"schema_version"`
	Items         []WorkResponse           `json:"items"`
	Errors        map[string]ErrorEnvelope `json:"errors"`
}

// ErrorResponse is the body of a failed request.
type ErrorResponse struct {
	Error *core.APIError `json:"error"`
}

// ErrorEnvelope exists so the batch map can hold *core.APIError with its status
// preserved during collection.
type ErrorEnvelope struct {
	Error *core.APIError `json:"error"`
}
