package core

import (
	"context"
	"encoding/json"
	"testing"
)

// stubProvider is a Provider that records how it was called.
type stubProvider struct {
	name     string
	prefixes []string
	hits     int
	lastID   string
	result   *Work
	err      error
}

func (s *stubProvider) Name() string { return s.name }

func (s *stubProvider) Supports(id string) bool {
	for _, p := range s.prefixes {
		if len(id) >= len(p) && id[:len(p)] == p {
			return true
		}
	}
	return false
}

func (s *stubProvider) Fetch(_ context.Context, id string) (*Work, error) {
	s.hits++
	s.lastID = id
	return s.result, s.err
}

func TestRegistryResolveNormalisesAndRoutes(t *testing.T) {
	first := &stubProvider{name: "first", prefixes: []string{"AA"}}
	second := &stubProvider{name: "second", prefixes: []string{"BB"}}

	reg := NewRegistry()
	reg.Register(first)
	reg.Register(second)

	p, id, err := reg.Resolve("aa123456")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if p.Name() != "first" {
		t.Errorf("provider = %q, want first", p.Name())
	}
	if id != "AA123456" {
		t.Errorf("id = %q, want the upper-cased form", id)
	}

	p, _, err = reg.Resolve("BB123456")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if p.Name() != "second" {
		t.Errorf("provider = %q, want second", p.Name())
	}
}

func TestRegistryResolveRejectsUnknown(t *testing.T) {
	reg := NewRegistry()
	reg.Register(&stubProvider{name: "dlsite", prefixes: []string{"RJ"}})

	if _, _, err := reg.Resolve("ZZ123456"); err == nil {
		t.Fatal("expected an error for an unknown identifier")
	} else if AsAPIError(err).Code != CodeInvalidID {
		t.Errorf("code = %q, want invalid_id", AsAPIError(err).Code)
	}

	if _, _, err := reg.Resolve("   "); err == nil {
		t.Fatal("expected an error for a blank identifier")
	}
}

func TestRegistryProvidersIsASnapshot(t *testing.T) {
	reg := NewRegistry()
	reg.Register(&stubProvider{name: "a", prefixes: []string{"A"}})

	snapshot := reg.Providers()
	reg.Register(&stubProvider{name: "b", prefixes: []string{"B"}})

	if len(snapshot) != 1 {
		t.Errorf("snapshot length = %d, want 1", len(snapshot))
	}
	if len(reg.Providers()) != 2 {
		t.Errorf("registry length = %d, want 2", len(reg.Providers()))
	}
}

func TestAPIErrorEnvelope(t *testing.T) {
	err := NewNotFound("dlsite", "RJ999999")
	apiErr := AsAPIError(err)

	if apiErr.Status != 404 || apiErr.Code != CodeWorkNotFound {
		t.Fatalf("status/code = %d/%q", apiErr.Status, apiErr.Code)
	}
	if apiErr.Detail["id"] != "RJ999999" {
		t.Errorf("detail.id = %v", apiErr.Detail["id"])
	}

	body, marshalErr := json.Marshal(apiErr)
	if marshalErr != nil {
		t.Fatalf("marshal: %v", marshalErr)
	}
	var decoded map[string]any
	if unmarshalErr := json.Unmarshal(body, &decoded); unmarshalErr != nil {
		t.Fatalf("unmarshal: %v", unmarshalErr)
	}
	// Status is internal: it must not leak into the JSON body.
	if _, ok := decoded["Status"]; ok {
		t.Error("Status must be json-ignored")
	}
	// A wrapped cause must never be serialised.
	if _, ok := decoded["Err"]; ok {
		t.Error("Err must be json-ignored")
	}
}

func TestAsAPIErrorWrapsUnknownErrors(t *testing.T) {
	apiErr := AsAPIError(context.DeadlineExceeded)
	if apiErr.Status != 500 || apiErr.Code != CodeInternal {
		t.Errorf("status/code = %d/%q, want 500/internal_error", apiErr.Status, apiErr.Code)
	}
	// The internal message must not disclose the cause.
	if apiErr.Message != "internal error" {
		t.Errorf("message = %q", apiErr.Message)
	}
}

func TestWorkExtraAlwaysPresent(t *testing.T) {
	// A nil map would serialise as null and force every client to null-check.
	work := &Work{Source: "dlsite", SourceID: "RJ1", Extra: nil}
	body, err := json.Marshal(work)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(body, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if _, ok := decoded["extra"]; !ok {
		t.Error("extra must always be present")
	}
}

func TestRegistryExplainsBareNumbers(t *testing.T) {
	reg := NewRegistry()
	reg.Register(&stubProvider{name: "dlsite", prefixes: []string{"RJ"}})

	_, _, err := reg.Resolve("1203791")
	apiErr := AsAPIError(err)
	reason, _ := apiErr.Detail["reason"].(string)
	if reason == "" {
		t.Fatal("expected a reason for the rejection")
	}
	// The message must tell the caller how to fix the identifier.
	if !contains(reason, "prefix") {
		t.Errorf("reason = %q, want a hint about prefixing", reason)
	}
}

func contains(haystack, needle string) bool {
	for i := 0; i+len(needle) <= len(haystack); i++ {
		if haystack[i:i+len(needle)] == needle {
			return true
		}
	}
	return false
}
