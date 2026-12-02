package dlsite

import (
	"regexp"
	"strings"

	"github.com/rosystain/dlma-api/internal/core"
)

// idPattern matches the catalogue numbers DLsite uses.
//
//	RJ — 同人 (doujin): audio, manga, games
//	BJ — 成年コミック (books)
//	VJ — 美少女ゲーム (pro)
//	RE — ソフト (soft)
//
// The numeric part is 6-10 digits today (RE numbers are shorter than RJ ones).
var idPattern = regexp.MustCompile(`^(RJ|BJ|VJ|RE)\d{6,10}$`)

// productIDInURL extracts the product_id segment of a DLsite work URL, e.g.
//
//	https://www.dlsite.com/maniax/work/=/product_id/RJ01203791.html
//
// → RJ01203791
var productIDInURL = regexp.MustCompile(`/product_id/((?:RJ|BJ|VJ|RE)\d{6,10})(?:\.html)?`)

// NormalizeID turns user input into the canonical identifier used upstream.
//
// Accepted forms:
//
//	RJ01203791        canonical
//	rj01203791        lower case
//	RJ01203791.html   copied from a file name or URL
//	https://www.dlsite.com/maniax/work/=/product_id/RJ01203791.html?foo=bar
//
// A pure number is rejected on purpose: with more providers planned, a bare
// number is ambiguous, and a 400 with an explicit reason is more useful than a
// guess.
func NormalizeID(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", core.NewInvalidID(raw, "identifier is empty")
	}

	if strings.Contains(s, "://") || strings.Contains(s, "/product_id/") {
		if m := productIDInURL.FindStringSubmatch(s); m != nil {
			return m[1], nil
		}
		return "", core.NewInvalidID(raw, "URL does not contain a product_id segment")
	}

	s = strings.ToUpper(s)
	s = strings.TrimSuffix(s, ".HTML")
	s = strings.TrimSuffix(s, ".HTML/")

	if idPattern.MatchString(s) {
		return s, nil
	}
	if regexp.MustCompile(`^\d{6,10}$`).MatchString(s) {
		return "", core.NewInvalidID(raw, "bare numbers are ambiguous; prefix it with the source (e.g. RJ)")
	}
	return "", core.NewInvalidID(raw, "expected a source-prefixed identifier such as RJ01203791")
}

// supports reports whether the identifier belongs to this provider without
// touching the network.
func supports(id string) bool { return idPattern.MatchString(id) }
