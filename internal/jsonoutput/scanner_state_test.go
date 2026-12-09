package jsonoutput

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestAttemptRepairLeavesStringContentAlone(t *testing.T) {
	out := AttemptRepair(`{"msg":"a, ]b ,}c","x":1,}`)
	var value map[string]any
	if err := json.Unmarshal([]byte(out), &value); err != nil || value["msg"] != "a, ]b ,}c" {
		t.Fatalf("repaired = %s, err = %v", out, err)
	}
}

func TestAttemptRepairClosesInnermostFirst(t *testing.T) {
	cases := map[string]string{
		`{"a":[1,2`: `{"a":[1,2]}`,
		`{"tool":"x","arguments":{"items":["a","b"`: `{"tool":"x","arguments":{"items":["a","b"]}}`,
		`{"a":"}"`: `{"a":"}"}`,
		`[{"a":1`:  `[{"a":1}]`,
		`{"a":1,`:  `{"a":1}`,
		`{"a":"un`: `{"a":"un"}`,
	}
	for in, want := range cases {
		if got := AttemptRepair(in); got != want {
			t.Errorf("AttemptRepair(%s) = %s, want %s", in, got, want)
		}
	}
}

func TestStripNonJSONLinesIgnoresDroppedProse(t *testing.T) {
	cases := map[string]string{
		"The screen is 5\" wide\n{\n  \"a\": 1,\n  \"b\": 2\n}":                                "{\n  \"a\": 1,\n  \"b\": 2\n}",
		"This is a long explanation of a set {oops\nmore prose one\nmore prose two\n{\"a\":1}": "{\"a\":1}",
	}
	for in, want := range cases {
		if got := StripNonJSONLines(in); got != want {
			t.Errorf("StripNonJSONLines(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestFindSnippetsStaysLinearOnUnclosedOpeners(t *testing.T) {
	garbage := strings.Repeat("{", 200000)
	started := time.Now()
	got := FindSnippets(garbage + ` {"a":1}`)
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("FindSnippets took %v", elapsed)
	}
	if len(got) != 1 || got[0] != `{"a":1}` {
		t.Fatalf("snippets = %v", got)
	}
	started = time.Now()
	FindSnippets(garbage + strings.Repeat("}", 200000))
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("FindSnippets on balanced invalid input took %v", elapsed)
	}
}
