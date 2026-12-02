package dlsite

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/rosystain/dlma-api/internal/core"
)

func TestParsePageSections(t *testing.T) {
	page, err := parsePage(readFixture(t, "page_audio.html"))
	if err != nil {
		t.Fatalf("parsePage: %v", err)
	}

	if page.CanonicalWorkID != "RJ01203791" {
		t.Errorf("canonical work id = %q", page.CanonicalWorkID)
	}

	if len(page.Sections) != 2 {
		t.Fatalf("sections = %d, want 2 (image-only sections carry no text)", len(page.Sections))
	}

	if page.Sections[0].Title != "☆サンプル設定" {
		t.Errorf("section 0 title = %q", page.Sections[0].Title)
	}

	// <br> must become real newlines, and entities must be unescaped.
	body := page.Sections[0].Text
	if !strings.Contains(body, "一行目の説明です。\n") {
		t.Errorf("expected a newline after the first line, got %q", body)
	}
	if !strings.Contains(body, "&記号") {
		t.Errorf("HTML entities should be unescaped, got %q", body)
	}
	if strings.Contains(body, "<br") {
		t.Errorf("markup leaked into the text: %q", body)
	}

	// Runs of blank lines collapse to one, so paragraphs stay readable.
	if strings.Contains(body, "\n\n\n") {
		t.Errorf("consecutive blank lines should collapse, got %q", body)
	}

	if page.Sections[1].Title != "☆トラックリスト" {
		t.Errorf("section 1 title = %q", page.Sections[1].Title)
	}
	if !strings.Contains(page.Sections[1].Text, "トラック2") {
		t.Errorf("section 1 body = %q", page.Sections[1].Text)
	}
}

func TestParsePagePlainJoinsSections(t *testing.T) {
	page, err := parsePage(readFixture(t, "page_audio.html"))
	if err != nil {
		t.Fatalf("parsePage: %v", err)
	}
	if !strings.Contains(page.Plain, "☆") && !strings.Contains(page.Plain, "一行目") {
		t.Errorf("plain body should contain the section text, got %q", page.Plain)
	}
	if !strings.Contains(page.Plain, "トラック1") {
		t.Errorf("plain body should join all sections, got %q", page.Plain)
	}
}

func TestParsePageWithoutSectionsIsNotAnError(t *testing.T) {
	page, err := parsePage([]byte(`<!doctype html><html><body><p>no content</p></body></html>`))
	if err != nil {
		t.Fatalf("parsePage: %v", err)
	}
	if len(page.Sections) != 0 {
		t.Errorf("sections = %d, want 0", len(page.Sections))
	}
	if page.Plain != "" {
		t.Errorf("plain = %q, want empty", page.Plain)
	}
}

func TestParsePageComicSingleSection(t *testing.T) {
	page, err := parsePage(readFixture(t, "page_comic.html"))
	if err != nil {
		t.Fatalf("parsePage: %v", err)
	}
	if page.CanonicalWorkID != "BJ01008327" {
		t.Errorf("canonical = %q", page.CanonicalWorkID)
	}
	if len(page.Sections) != 1 {
		t.Fatalf("sections = %d, want 1", len(page.Sections))
	}
	if page.Sections[0].Title != "" {
		t.Errorf("a section without a heading should have an empty title, got %q", page.Sections[0].Title)
	}
	if !strings.Contains(page.Sections[0].Text, "漫画の紹介文") {
		t.Errorf("body = %q", page.Sections[0].Text)
	}
}

func TestParsePageMalformedHTMLLeaksNothing(t *testing.T) {
	// An unclosed section must still parse rather than panic.
	_, err := parsePage([]byte(`<section class="c-productContent"><div class="c-productContent__text">abc`))
	if err != nil {
		t.Fatalf("parsePage on malformed input: %v", err)
	}
}

func TestBuildPlainTruncatesOnRuneBoundary(t *testing.T) {
	// excerptLen+50 multi-byte runes: truncation must not split a character.
	text := strings.Repeat("あ", excerptLen+50)
	plain := buildPlain([]core.Section{{Text: text}})
	if len([]rune(plain)) != excerptLen {
		t.Errorf("rune length = %d, want %d", len([]rune(plain)), excerptLen)
	}
	if !utf8.ValidString(plain) {
		t.Error("truncated plain body is not valid UTF-8")
	}
}
