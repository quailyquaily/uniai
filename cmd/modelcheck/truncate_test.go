package main

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestTruncateKeepsValidUTF8(t *testing.T) {
	out := truncate(strings.Repeat("日本語", 200), 301)
	if !utf8.ValidString(out) || !strings.HasSuffix(out, "...") {
		t.Fatalf("truncate produced invalid text: %q", out[len(out)-8:])
	}
}
