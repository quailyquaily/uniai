package openai

import (
	"context"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/quailyquaily/uniai/chat"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// captureRequests routes the SDK's default transport through a stub and
// returns the requests it receives.
func captureRequests(t *testing.T) *[]*http.Request {
	t.Helper()
	var got []*http.Request
	original := http.DefaultTransport
	http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		got = append(got, r)
		body := `{"id":"x","object":"chat.completion","created":0,"model":"m",
			"choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"ok"}}]}`
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})
	t.Cleanup(func() { http.DefaultTransport = original })
	return &got
}

// unsetEnv clears key for the test and restores it afterwards.
func unsetEnv(t *testing.T, key string) {
	t.Helper()
	t.Setenv(key, "")
	_ = os.Unsetenv(key)
}

// A direct provider caller with Ark set reaches Ark Beijing when the base is
// empty or reaches the OpenAI default endpoint, never api.openai.com.
func TestNewArkResolvesDefaultBase(t *testing.T) {
	unsetEnv(t, "OPENAI_BASE_URL")
	for _, base := range []string{"", "https://api.openai.com/v1", "https://api.openai.com/v1/", "https://api.openai.com/v1//.."} {
		t.Run(base, func(t *testing.T) {
			got := captureRequests(t)
			p, err := New(Config{APIKey: "ark-key", BaseURL: base, Ark: true})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := p.Chat(context.Background(), &chat.Request{Model: "seed-2-0-lite-260428", Messages: []chat.Message{chat.User("hi")}}); err != nil {
				t.Fatal(err)
			}
			if len(*got) != 1 {
				t.Fatalf("requests = %d", len(*got))
			}
			if u := (*got)[0].URL; u.Host != "ark.cn-beijing.volces.com" || u.Path != "/api/v3/chat/completions" {
				t.Fatalf("request URL = %s, want Ark Beijing", u)
			}
		})
	}
}

// The SDK reads OPENAI_* environment defaults into every client. On the Ark
// route only the Ark key and the configured headers are sent; the OpenAI
// route keeps the SDK's behaviour.
func TestNewArkIgnoresOpenAIEnvironment(t *testing.T) {
	t.Setenv("OPENAI_CUSTOM_HEADERS", "X-Gateway-Key: gateway-secret")
	t.Setenv("OPENAI_ORG_ID", "org-1")
	t.Setenv("OPENAI_PROJECT_ID", "proj-1")
	t.Setenv("OPENAI_API_KEY", "openai-env-key")
	t.Setenv("OPENAI_ADMIN_KEY", "admin-env-key")
	t.Setenv("OPENAI_BASE_URL", "https://gateway.example.com/v1")

	for _, ark := range []bool{true, false} {
		got := captureRequests(t)
		base := ""
		if !ark {
			base = "https://api.openai.com/v1"
		}
		p, err := New(Config{APIKey: "ark-key", BaseURL: base, Ark: ark, Headers: map[string]string{"X-Caller": "1"}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := p.Chat(context.Background(), &chat.Request{Model: "seed-2-0-lite-260428", Messages: []chat.Message{chat.User("hi")}}); err != nil {
			t.Fatal(err)
		}
		if len(*got) != 1 {
			t.Fatalf("ark=%v: requests = %d", ark, len(*got))
		}
		r := (*got)[0]
		if got := r.Header.Get("Authorization"); got != "Bearer ark-key" {
			t.Fatalf("ark=%v: Authorization = %q", ark, got)
		}
		if r.Header.Get("X-Caller") != "1" {
			t.Fatalf("ark=%v: configured header missing: %v", ark, r.Header)
		}
		leaked := r.Header.Get("X-Gateway-Key") != "" || r.Header.Get("OpenAI-Organization") != "" || r.Header.Get("OpenAI-Project") != ""
		if ark {
			if leaked || r.URL.Host != "ark.cn-beijing.volces.com" {
				t.Fatalf("ark request carries OPENAI_* environment: %s %v", r.URL, r.Header)
			}
		} else if !leaked {
			t.Fatalf("openai route lost the SDK environment headers: %v", r.Header)
		}
	}
}
