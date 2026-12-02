package dlsite

import (
	"testing"

	"github.com/rosystain/dlma-api/internal/core"
)

func TestNormalizeID(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		want    string
		wantErr bool
	}{
		{name: "canonical", raw: "RJ01203791", want: "RJ01203791"},
		{name: "lower case", raw: "rj01203791", want: "RJ01203791"},
		{name: "mixed case", raw: "Rj01203791", want: "RJ01203791"},
		{name: "surrounding space", raw: "  RJ01203791  ", want: "RJ01203791"},
		{name: "html suffix", raw: "RJ01203791.html", want: "RJ01203791"},
		{name: "upper html suffix", raw: "RJ01203791.HTML", want: "RJ01203791"},
		{name: "full url", raw: "https://www.dlsite.com/maniax/work/=/product_id/RJ01203791.html", want: "RJ01203791"},
		{name: "url with query", raw: "https://www.dlsite.com/maniax/work/=/product_id/RJ01203791.html?locale=ja_JP", want: "RJ01203791"},
		{name: "books url", raw: "https://www.dlsite.com/books/work/=/product_id/BJ01008327.html", want: "BJ01008327"},
		{name: "comic prefix", raw: "BJ01008327", want: "BJ01008327"},
		{name: "game prefix", raw: "VJ003877", want: "VJ003877"},
		{name: "software prefix", raw: "RE123456", want: "RE123456"},

		{name: "empty", raw: "", wantErr: true},
		{name: "whitespace only", raw: "   ", wantErr: true},
		{name: "bare number", raw: "1203791", wantErr: true},
		{name: "unknown prefix", raw: "XX123456", wantErr: true},
		{name: "too short", raw: "RJ123", wantErr: true},
		{name: "no digits", raw: "RJ", wantErr: true},
		{name: "url without product id", raw: "https://www.dlsite.com/maniax/", wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := NormalizeID(tc.raw)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("NormalizeID(%q) = %q, want error", tc.raw, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("NormalizeID(%q) unexpected error: %v", tc.raw, err)
			}
			if got != tc.want {
				t.Fatalf("NormalizeID(%q) = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}
}

func TestBareNumberErrorIsActionable(t *testing.T) {
	_, err := NormalizeID("1203791")
	if err == nil {
		t.Fatal("expected an error for a bare number")
	}
	// The reason is carried in the structured detail so an API client can show
	// the caller how to fix it.
	apiErr := core.AsAPIError(err)
	reason, _ := apiErr.Detail["reason"].(string)
	if !contains(reason, "prefix") {
		t.Fatalf("detail.reason should suggest prefixing the id, got: %q", reason)
	}
}

func TestSupports(t *testing.T) {
	yes := []string{"RJ01203791", "BJ01008327", "VJ003877", "RE123456"}
	for _, id := range yes {
		if !supports(id) {
			t.Errorf("supports(%q) = false, want true", id)
		}
	}
	no := []string{"", "RJ12", "1203791", "rj01203791", "DL01203791"}
	for _, id := range no {
		if supports(id) {
			t.Errorf("supports(%q) = true, want false", id)
		}
	}
}

func contains(haystack, needle string) bool {
	return len(haystack) >= len(needle) && (func() bool {
		for i := 0; i+len(needle) <= len(haystack); i++ {
			if haystack[i:i+len(needle)] == needle {
				return true
			}
		}
		return false
	})()
}
