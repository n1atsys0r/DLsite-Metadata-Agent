package core

import (
	"errors"
	"fmt"
	"net/http"
)

// Stable error codes. These are part of the public contract: consumers match on
// the code string, never on the human-readable message.
const (
	CodeInvalidID       = "invalid_id"
	CodeWorkNotFound    = "work_not_found"
	CodeTooManyIDs      = "too_many_ids"
	CodeUpstreamError   = "upstream_error"
	CodeUpstreamTimeout = "upstream_timeout"
	CodeBusy            = "busy"
	CodeBadRequest      = "bad_request"
	CodeInternal        = "internal_error"
	CodeUnauthorized    = "unauthorized"

	// Genre table. The table is a persisted artefact rather than a live lookup,
	// so "not built yet" is its own condition rather than a 404.
	CodeGenreUnavailable = "genre_table_unavailable"
	CodeGenreNotFound    = "genre_not_found"
)

// APIError is the single error type that can reach the HTTP layer. Anything else
// is treated as an internal error and its message is withheld from the client.
type APIError struct {
	Code    string         `json:"code"`
	Message string         `json:"message"`
	Status  int            `json:"-"`
	Detail  map[string]any `json:"detail,omitempty"`
	// Err is the wrapped cause. It is logged, never serialised.
	Err error `json:"-"`
}

func (e *APIError) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("%s: %s: %v", e.Code, e.Message, e.Err)
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

func (e *APIError) Unwrap() error { return e.Err }

// WithDetail attaches structured context and returns the same error for chaining.
func (e *APIError) WithDetail(k string, v any) *APIError {
	if e.Detail == nil {
		e.Detail = map[string]any{}
	}
	e.Detail[k] = v
	return e
}

// NewInvalidID reports a caller-supplied identifier the service cannot route.
func NewInvalidID(raw, reason string) *APIError {
	return &APIError{
		Code:    CodeInvalidID,
		Message: "identifier is not valid for any supported source",
		Status:  http.StatusBadRequest,
		Detail:  map[string]any{"id": raw, "reason": reason},
	}
}

// NewNotFound reports that the source was reached but has no such work.
func NewNotFound(source, id string) *APIError {
	return &APIError{
		Code:    CodeWorkNotFound,
		Message: "no work matches this identifier at the source",
		Status:  http.StatusNotFound,
		Detail:  map[string]any{"source": source, "id": id},
	}
}

// NewTooManyIDs reports a batch request above the allowed fan-out.
func NewTooManyIDs(got, max int) *APIError {
	return &APIError{
		Code:    CodeTooManyIDs,
		Message: fmt.Sprintf("at most %d identifiers may be requested at once", max),
		Status:  http.StatusBadRequest,
		Detail:  map[string]any{"requested": got, "max": max},
	}
}

// NewBadRequest reports a malformed query parameter.
func NewBadRequest(param, reason string) *APIError {
	return &APIError{
		Code:    CodeBadRequest,
		Message: "request parameter is not valid",
		Status:  http.StatusBadRequest,
		Detail:  map[string]any{"parameter": param, "reason": reason},
	}
}

// NewUpstream reports an unrecoverable failure at the remote source.
func NewUpstream(source string, err error) *APIError {
	return &APIError{
		Code:    CodeUpstreamError,
		Message: "the upstream source returned an unusable response",
		Status:  http.StatusBadGateway,
		Err:     err,
		Detail:  map[string]any{"source": source},
	}
}

// NewUpstreamTimeout reports that the source did not answer in time.
func NewUpstreamTimeout(source string, err error) *APIError {
	return &APIError{
		Code:    CodeUpstreamTimeout,
		Message: "the upstream source did not respond in time",
		Status:  http.StatusGatewayTimeout,
		Err:     err,
		Detail:  map[string]any{"source": source},
	}
}

// NewUnauthorized reports a request that did not carry a valid token. The message
// is deliberately identical for a missing and a wrong token, so the response does
// not confirm that a guessed token was close.
func NewUnauthorized() *APIError {
	return &APIError{
		Code:    CodeUnauthorized,
		Message: "a valid bearer token is required",
		Status:  http.StatusUnauthorized,
	}
}

// NewBusy reports that the upstream rate budget could not be acquired in time.
func NewBusy() *APIError {
	return &APIError{
		Code:    CodeBusy,
		Message: "the service is at its upstream rate limit; retry shortly",
		Status:  http.StatusServiceUnavailable,
	}
}

// NewGenreUnavailable reports that no genre table has been built yet. It is a 503
// rather than a 404 because the table is expected to appear shortly, and because
// "the service cannot answer this yet" is the honest description.
func NewGenreUnavailable(reason string) *APIError {
	return &APIError{
		Code:    CodeGenreUnavailable,
		Message: "the genre table has not been built yet; it is fetched in the background",
		Status:  http.StatusServiceUnavailable,
		Detail:  map[string]any{"reason": reason},
	}
}

// NewGenreNotFound reports a code the table does not contain.
func NewGenreNotFound(code string) *APIError {
	return &APIError{
		Code:    CodeGenreNotFound,
		Message: "no genre matches this code",
		Status:  http.StatusNotFound,
		Detail:  map[string]any{"code": code},
	}
}

// AsAPIError extracts an *APIError, wrapping anything unexpected as internal.
func AsAPIError(err error) *APIError {
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return apiErr
	}
	return &APIError{
		Code:    CodeInternal,
		Message: "internal error",
		Status:  http.StatusInternalServerError,
		Err:     err,
	}
}

// IsNotFound reports whether err represents a missing work.
func IsNotFound(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.Code == CodeWorkNotFound
}
