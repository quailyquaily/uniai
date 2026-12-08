package doubao

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

type wrappedTransport struct{ http.RoundTripper }

func TestNewSpeechClientKeepsWrappedTransport(t *testing.T) {
	wrapped := wrappedTransport{http.DefaultTransport}
	client := newSpeechClient(wrapped)
	if client.Transport != wrapped {
		t.Errorf("transport = %T, want the wrapper as is", client.Transport)
	}

	base := &http.Transport{}
	client = newSpeechClient(base)
	tuned, ok := client.Transport.(*http.Transport)
	if !ok || tuned == base || tuned.ResponseHeaderTimeout == 0 {
		t.Errorf("transport = %#v, want a tuned clone", client.Transport)
	}
	if base.ResponseHeaderTimeout != 0 {
		t.Error("the base transport was changed")
	}
}

func TestSameOriginClientRedirectPolicy(t *testing.T) {
	origin, _ := url.Parse("https://voice.example.com:8443/api/v3/text-to-speech/v/streaming")
	redirect := func(client *http.Client, target string, hops int) error {
		next, err := http.NewRequest(http.MethodPost, target, nil)
		if err != nil {
			t.Fatal(err)
		}
		return client.CheckRedirect(next, make([]*http.Request, hops))
	}

	client := sameOriginClient(&http.Client{}, origin)
	for _, target := range []string{
		"https://evil.example.com:8443/x",
		"http://voice.example.com:8443/x",
		"https://voice.example.com/x",
		"https://user:pw@voice.example.com:8443/x",
	} {
		if err := redirect(client, target, 1); err == nil || !strings.Contains(err.Error(), "configured origin") {
			t.Errorf("%s: err = %v", target, err)
		}
	}
	if err := redirect(client, "https://VOICE.example.com:8443/moved", 1); err != nil {
		t.Errorf("same origin: %v", err)
	}
	if err := redirect(client, "https://voice.example.com:8443/moved", 10); err == nil {
		t.Error("followed more than 10 redirects")
	}

	// The client's own policy still applies to same-origin redirects, and the
	// original client is not changed.
	stop := errors.New("no redirects")
	own := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return stop }}
	if err := redirect(sameOriginClient(own, origin), "https://voice.example.com:8443/moved", 1); !errors.Is(err, stop) {
		t.Errorf("inherited policy: err = %v", err)
	}
	if err := own.CheckRedirect(nil, nil); !errors.Is(err, stop) {
		t.Error("the original client's policy was replaced")
	}
}

func TestIsOfficialSpeechBase(t *testing.T) {
	cases := map[string]bool{
		"":                                     true,
		"https://voice.cn-beijing.volces.com":  true,
		"https://voice.cn-beijing.volces.com/": true,
		"https://voice.cn-beijing.volces.com:443":          true,
		"https://VOICE.CN-BEIJING.volces.com:443/":         true,
		"https://voice.cn-beijing.volces.com.":             true,
		" https://voice.cn-beijing.volces.com ":            true,
		"http://voice.cn-beijing.volces.com":               false,
		"https://voice.cn-beijing.volces.com:8443":         false,
		"https://voice.cn-beijing.volces.com/proxy":        false,
		"https://proxy.example.com":                        false,
		"https://voice.cn-beijing.volces.com.evil.example": false,
	}
	for base, want := range cases {
		if got := isOfficialSpeechBase(base); got != want {
			t.Errorf("isOfficialSpeechBase(%q) = %v, want %v", base, got, want)
		}
	}
}

func TestSpeechURL(t *testing.T) {
	ok := map[string]string{
		"":                                     "https://voice.cn-beijing.volces.com/api/v3/text-to-speech/a%2Fb/streaming",
		"https://voice.cn-beijing.volces.com/": "https://voice.cn-beijing.volces.com/api/v3/text-to-speech/a%2Fb/streaming",
		"http://localhost:8080/proxy//":        "http://localhost:8080/proxy/api/v3/text-to-speech/a%2Fb/streaming",
	}
	for base, want := range ok {
		got, err := speechURL(base, "a/b")
		if err != nil || got != want {
			t.Errorf("speechURL(%q) = %q, %v; want %q", base, got, err, want)
		}
	}
	for _, base := range []string{"https://h/?a=1", "https://h/#f", "https://h?", "ftp://h", "https://", "::"} {
		if got, err := speechURL(base, "v"); err == nil {
			t.Errorf("speechURL(%q) = %q, want an error", base, got)
		}
	}
}

func TestCheckSpeechOutputFormat(t *testing.T) {
	valid := []map[string]any{
		{"format": "mp3"},
		{"format": "mp3", "sample_rate": 8000.0, "bit_rate": 64000.0},
		{"format": "mp3", "sample_rate": 44100.0, "bit_rate": 160000.0},
		{"format": "pcm", "sample_rate": 16000.0},
		{"format": "ogg_opus", "sample_rate": 48000.0, "bit_rate": 160000.0},
	}
	for _, outputFormat := range valid {
		if err := checkSpeechOutputFormat(outputFormat); err != nil {
			t.Errorf("%v: %v", outputFormat, err)
		}
	}
	invalid := []map[string]any{
		{"format": "mp3", "sample_rate": 8000.0, "bit_rate": 160000.0},
		{"format": "mp3", "sample_rate": 11025.0},
		{"format": "mp3", "bit_rate": 96000.0},
		{"format": "mp3", "bit_rate": "64000"},
		{"format": "pcm", "bit_rate": 64000.0},
		{"format": "ogg_opus", "sample_rate": 24000.0},
		{"format": "pcm", "sample_rate": 16000.5},
	}
	for _, outputFormat := range invalid {
		if err := checkSpeechOutputFormat(outputFormat); err == nil {
			t.Errorf("%v accepted", outputFormat)
		}
	}
}

func TestBuildSpeechBodyChecksMergedOptions(t *testing.T) {
	params := SpeechParams{Input: "hi", Voice: "v", Options: map[string]any{
		"silence_duration": 30000,
		"voice_settings":   map[string]any{"pitch": -12},
		"output_format":    map[string]any{"sample_rate": 8000, "bit_rate": 64000},
	}}
	if _, err := buildSpeechBody(params, true); err != nil {
		t.Fatalf("valid options: %v", err)
	}
	params.Options = map[string]any{"voice_settings": map[string]any{"pitch": 1.5}}
	if _, err := buildSpeechBody(params, true); err == nil {
		t.Error("pitch 1.5 accepted on the official host")
	}
	if _, err := buildSpeechBody(params, false); err != nil {
		t.Errorf("custom host: %v", err)
	}
}
