package dlsite

import (
	"bytes"
	"strings"

	"github.com/PuerkitoBio/goquery"
	"github.com/rosystain/dlma-api/internal/core"
)

// pageContent is the long-form body extracted from a work page.
type pageContent struct {
	// Sections are the titled blocks of the "作品内容" area, in page order.
	Sections []core.Section
	// Plain is every section body concatenated, suitable for a short summary
	// field that has no structure.
	Plain string
	// CanonicalWorkID is the workno the page actually rendered. It differs from
	// the requested ID when the request followed a translation redirect.
	CanonicalWorkID string
}

// excerptLen is how much of the body is kept in pageContent.Plain. Long bodies
// (audio works routinely exceed 2000 characters) are not useful as a single
// flat string; callers that want the whole thing read Sections.
const excerptLen = 2000

// parsePage extracts the description blocks from a rendered work page.
//
// Only the DOM contract observed on live pages is used:
//
//	section.c-productContent
//	  ├ h3.headline__title > span        (section heading, may be absent)
//	  └ div.c-productContent__text       (body, may be absent for image-only blocks)
//
// A page with no matching sections is not an error: plenty of works carry no
// text body at all, and the caller falls back to the JSON summary.
func parsePage(body []byte) (*pageContent, error) {
	// Rewrite <br> into newlines first: goquery's Text() concatenates adjacent
	// text nodes with no separator, which would merge consecutive paragraph
	// lines into one run-on string.
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(replaceBreaks(body)))
	if err != nil {
		return nil, err
	}

	page := &pageContent{}

	if href, ok := doc.Find(`link[rel="canonical"]`).First().Attr("href"); ok {
		if m := productIDInURL.FindStringSubmatch(href); m != nil {
			page.CanonicalWorkID = m[1]
		}
	}

	doc.Find("section.c-productContent").Each(func(_ int, sec *goquery.Selection) {
		title := cleanInline(sec.Find("h3").First().Text())
		text := cleanBlock(sec.Find(".c-productContent__text").First().Text())
		if text == "" {
			return
		}
		page.Sections = append(page.Sections, core.Section{Title: title, Text: text})
	})

	page.Plain = buildPlain(page.Sections)
	return page, nil
}

// buildPlain joins the section bodies with a blank line, trimming to excerptLen
// on a rune boundary so the output is always valid UTF-8.
func buildPlain(sections []core.Section) string {
	if len(sections) == 0 {
		return ""
	}
	parts := make([]string, 0, len(sections))
	for _, s := range sections {
		parts = append(parts, s.Text)
	}
	joined := strings.Join(parts, "\n\n")

	runes := []rune(joined)
	if len(runes) <= excerptLen {
		return joined
	}
	return strings.TrimSpace(string(runes[:excerptLen]))
}

// cleanInline collapses all whitespace, for headings.
func cleanInline(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// cleanBlock normalises paragraph breaks produced by replaceBreaks.
func cleanBlock(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = strings.ReplaceAll(s, "\u00a0", " ")

	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	blank := 0
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			blank++
			if blank > 1 {
				continue
			}
			out = append(out, "")
			continue
		}
		blank = 0
		out = append(out, line)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

// replaceBreaks rewrites <br>, <br/>, <br /> into newlines before HTML parsing,
// so block structure survives goquery's text extraction.
var breakTags = []string{"<br>", "<br/>", "<br />", "<br  />"}

func replaceBreaks(body []byte) []byte {
	out := body
	for _, tag := range breakTags {
		out = bytes.ReplaceAll(out, []byte(tag), []byte("\n"))
	}
	return out
}
