package gemini

import "testing"

func TestNormalizeGeminiBaseStripsOnlyTrailingAPIPath(t *testing.T) {
	cases := map[string]string{
		"":                                     geminiAPIBase,
		"https://openai-gw.example.com/gemini": "https://openai-gw.example.com/gemini",
		"https://gw.example.com/openai-proxy/google":               "https://gw.example.com/openai-proxy/google",
		"https://generativelanguage.googleapis.com/v1beta/openai/": "https://generativelanguage.googleapis.com",
		"https://generativelanguage.googleapis.com/v1beta":         "https://generativelanguage.googleapis.com",
	}
	for in, want := range cases {
		if got := normalizeGeminiBase(in); got != want {
			t.Errorf("normalizeGeminiBase(%q) = %q, want %q", in, got, want)
		}
	}
}
