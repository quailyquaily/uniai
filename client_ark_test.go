package uniai

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/quailyquaily/uniai/chat"
	"github.com/quailyquaily/uniai/evaluate"
	"github.com/quailyquaily/uniai/internal/apibase"
	"github.com/quailyquaily/uniai/internal/httputil"
)

func TestConfigArkResolvesAPIBase(t *testing.T) {
	const byteplus = "https://ark.ap-southeast.bytepluses.com/api/v3"
	for _, tt := range []struct {
		name, provider, base, want string
	}{
		{"default", "ark", "", arkAPIBase},
		{"openai default base", "ark", DefaultOpenAIAPIBase, arkAPIBase},
		{"openai default base with trailing slash", "ark", DefaultOpenAIAPIBase + "/", arkAPIBase},
		{"openai default base with trailing slashes", "doubao", DefaultOpenAIAPIBase + "//", arkAPIBase},
		{"openai default base with explicit port", "ark", "https://api.openai.com:443/v1", arkAPIBase},
		{"openai default base with case and dot", "ark", " HTTPS://API.OpenAI.com.:443/v1/ ", arkAPIBase},
		{"openai default base with query", "ark", "https://api.openai.com/v1?x=1", arkAPIBase},
		{"openai default base with dot segment", "ark", "https://api.openai.com/v1/.", arkAPIBase},
		{"openai default base with dot-dot segment", "ark", "https://api.openai.com/v1/x/..", arkAPIBase},
		{"openai default base with repeated slashes", "ark", "https://api.openai.com//v1//", arkAPIBase},
		// A different scheme, port, or path is another endpoint.
		{"openai other port", "ark", "https://api.openai.com:8443/v1", "https://api.openai.com:8443/v1"},
		{"openai other path", "ark", "https://api.openai.com/v2", "https://api.openai.com/v2"},
		{"openai parent path", "ark", "https://api.openai.com/v1/..", "https://api.openai.com/v1/.."},
		{"openai empty segment then parent", "ark", "https://api.openai.com/v1//..", arkAPIBase},
		{"openai plain http", "ark", "http://api.openai.com/v1", "http://api.openai.com/v1"},
		{"byteplus region", "ark", byteplus, byteplus},
		{"doubao alias", "doubao", "", arkAPIBase},
		{"doubao alias with region", "doubao", byteplus, byteplus},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cfg := New(Config{Provider: tt.provider, OpenAIAPIBase: tt.base, OpenAIModel: "doubao-seed-2-1-pro-260915"}).GetConfig()
			if cfg.Provider != "ark" || cfg.APIBase != tt.want || cfg.Model != "doubao-seed-2-1-pro-260915" {
				t.Fatalf("got %#v, want provider ark, base %q", cfg, tt.want)
			}
		})
	}
	if apibase.OpenAIDefault != DefaultOpenAIAPIBase {
		t.Fatalf("apibase.OpenAIDefault = %q, want %q", apibase.OpenAIDefault, DefaultOpenAIAPIBase)
	}
	if got := resolveArkAPIBase(""); got != "https://ark.cn-beijing.volces.com/api/v3" {
		t.Fatalf("Ark default base = %q", got)
	}
}

func TestClientChatRoutesArkToChatCompletions(t *testing.T) {
	for _, provider := range []string{"ark", "doubao"} {
		t.Run(provider, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/v3/chat/completions" {
					t.Errorf("unexpected path: %s", r.URL.Path)
				}
				if got := r.Header.Get("Authorization"); got != "Bearer ark-key" {
					t.Errorf("expected Ark bearer token, got %q", got)
				}
				var payload map[string]any
				if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
					t.Errorf("decode request: %v", err)
				}
				if payload["model"] != "doubao-seed-2-1-pro-260915" {
					t.Errorf("model = %v", payload["model"])
				}
				if payload["thinking"] == nil {
					t.Errorf("reasoning effort none did not disable thinking: %v", payload)
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{
					"id": "021-ark",
					"object": "chat.completion",
					"created": 0,
					"model": "doubao-seed-2-1-pro-260915",
					"choices": [{"index": 0, "finish_reason": "stop", "message": {"role": "assistant", "content": "ok", "reasoning_content": "thought"}}],
					"usage": {"prompt_tokens": 100, "completion_tokens": 10, "total_tokens": 110,
						"prompt_tokens_details": {"cached_tokens": 40},
						"completion_tokens_details": {"reasoning_tokens": 4}}
				}`))
			}))
			defer server.Close()

			client := New(Config{OpenAIAPIKey: "ark-key", OpenAIAPIBase: server.URL + "/api/v3", OpenAIModel: "doubao-seed-2-1-pro-260915"})
			resp, err := client.Chat(context.Background(),
				chat.WithProvider(provider),
				chat.WithMessages(chat.User("hello")),
				chat.WithReasoningEffort(chat.ReasoningEffortNone),
			)
			if err != nil {
				t.Fatalf("chat: %v", err)
			}
			if resp.Text != "ok" || len(resp.Messages) != 1 || resp.Messages[0].ReasoningContent != "thought" {
				t.Fatalf("unexpected result: %#v", resp)
			}
			if resp.Usage.InputTokens != 100 || resp.Usage.Cache.CachedInputTokens != 40 {
				t.Fatalf("unexpected usage: %#v", resp.Usage)
			}
		})
	}
}

func TestEvaluateAcceptsArkChatEmulation(t *testing.T) {
	for _, provider := range []string{"ark", "doubao"} {
		t.Run(provider, func(t *testing.T) {
			var calls int
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if r.URL.Path != "/api/v3/chat/completions" {
					t.Errorf("unexpected path: %s", r.URL.Path)
				}
				http.Error(w, `{"error":{"message":"stop here"}}`, http.StatusBadRequest)
			}))
			defer server.Close()

			c := New(Config{OpenAIAPIKey: "key", OpenAIAPIBase: server.URL + "/api/v3"})
			req := emulationRequest()
			req.Provider = provider
			req.Model = "doubao-seed-2-1-lite-260915"
			req.EmulationMode = evaluate.EmulationForce
			_, err := c.Evaluate(context.Background(), req)
			if err == nil || errors.Is(err, evaluate.ErrUnsupported) {
				t.Fatalf("expected the upstream error from the Chat path, got %v", err)
			}
			if calls != 1 {
				t.Fatalf("expected one Chat Completions call, got %d", calls)
			}
		})
	}
}

// useArkTestTransport routes every default-client request through fn, so tests
// can assert the final request URL without network access.
func useArkTestTransport(t *testing.T, fn rootRoundTripFunc) {
	t.Helper()
	original, originalTransport := httputil.DefaultClient, http.DefaultTransport
	httputil.DefaultClient = &http.Client{Transport: fn}
	http.DefaultTransport = fn
	t.Cleanup(func() { httputil.DefaultClient = original; http.DefaultTransport = originalTransport })
}

// arkOpenAIDefaultBaseSpellings all reach the OpenAI default service, so none
// of them may receive the Ark key.
var arkOpenAIDefaultBaseSpellings = []string{
	"",
	DefaultOpenAIAPIBase,
	DefaultOpenAIAPIBase + "/",
	DefaultOpenAIAPIBase + "//",
	"https://api.openai.com:443/v1",
	"https://api.openai.com:443/v1/",
	"HTTPS://API.OPENAI.COM/v1",
	"https://api.openai.com.:443/v1",
	// The SDK removes dot segments when it resolves the endpoint, so these
	// send to https://api.openai.com/v1/chat/completions as well.
	DefaultOpenAIAPIBase + "/.",
	DefaultOpenAIAPIBase + "/./",
	DefaultOpenAIAPIBase + "/x/..",
	DefaultOpenAIAPIBase + "/%2E",
	// Repeated slashes are sent as written, but a server may fold them.
	"https://api.openai.com//v1",
	"https://api.openai.com/v1//.",
	// The SDK resolves "chat/completions" against "/v1//../": the ".."
	// removes only the empty segment, so this reaches /v1/chat/completions.
	"https://api.openai.com/v1//..",
}

// A configured base that reaches the OpenAI default service, however it is
// spelled, must not send the Ark key to api.openai.com.
func TestClientChatArkIgnoresOpenAIDefaultBaseWithTrailingSlash(t *testing.T) {
	for _, base := range arkOpenAIDefaultBaseSpellings {
		t.Run(base, func(t *testing.T) {
			var hosts []string
			useArkTestTransport(t, func(r *http.Request) (*http.Response, error) {
				hosts = append(hosts, r.URL.Host)
				if r.URL.Path != "/api/v3/chat/completions" {
					t.Errorf("unexpected path: %s", r.URL.Path)
				}
				if got := r.Header.Get("Authorization"); got != "Bearer ark-key" {
					t.Errorf("unexpected auth: %q", got)
				}
				body := `{"id":"x","object":"chat.completion","created":0,"model":"doubao-seed-2-1-pro-260915",
					"choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"ok"}}]}`
				return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
			})
			client := New(Config{Provider: "ark", OpenAIAPIKey: "ark-key", OpenAIAPIBase: base, OpenAIModel: "doubao-seed-2-1-pro-260915"})
			if _, err := client.Chat(context.Background(), chat.WithMessages(chat.User("hi"))); err != nil {
				t.Fatal(err)
			}
			if len(hosts) != 1 || hosts[0] != "ark.cn-beijing.volces.com" {
				t.Fatalf("request hosts = %v, want ark.cn-beijing.volces.com", hosts)
			}
		})
	}
}

// The SDK resolves the endpoint against the base with dot segments removed, so
// "/v1/." and "/v1//.." reach the OpenAI default endpoint. This pins the SDK
// behaviour that isOpenAIDefaultAPIBase reproduces, against real requests.
func TestOpenAIProviderResolvesDotSegmentBase(t *testing.T) {
	for base, want := range map[string]string{
		DefaultOpenAIAPIBase + "/.":      "/v1/chat/completions",
		DefaultOpenAIAPIBase + "/x/..":   "/v1/chat/completions",
		DefaultOpenAIAPIBase + "/..":     "/chat/completions",
		DefaultOpenAIAPIBase + "//..":    "/v1/chat/completions",
		DefaultOpenAIAPIBase + "//../..": "/chat/completions",
	} {
		t.Run(base, func(t *testing.T) {
			var got []string
			useArkTestTransport(t, func(r *http.Request) (*http.Response, error) {
				got = append(got, r.URL.Host+r.URL.Path)
				body := `{"id":"x","object":"chat.completion","created":0,"model":"gpt-4.1",
					"choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"ok"}}]}`
				return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
			})
			client := New(Config{Provider: "openai", OpenAIAPIKey: "openai-key", OpenAIAPIBase: base, OpenAIModel: "gpt-4.1"})
			if _, err := client.Chat(context.Background(), chat.WithMessages(chat.User("hi"))); err != nil {
				t.Fatal(err)
			}
			if len(got) != 1 || got[0] != "api.openai.com"+want {
				t.Fatalf("requests = %v, want api.openai.com%s", got, want)
			}
			if isOpenAIDefaultAPIBase(base) != (want == "/v1/chat/completions") {
				t.Fatalf("isOpenAIDefaultAPIBase(%q) disagrees with the SDK path %s", base, want)
			}
		})
	}
}

// Options Ark cannot honour are refused before any request is sent.
func TestClientChatArkRefusesUnsupportedOptionsLocally(t *testing.T) {
	for _, tt := range []struct {
		name, wantErr string
		opts          []chat.Option
	}{
		{"explicit prompt cache", "prompt_cache_options", []chat.Option{chat.WithOpenAIOptions(map[string]any{"prompt_cache_options": map[string]any{"mode": "explicit", "ttl": "30m"}})}},
		{"stop while thinking", "stop only with thinking disabled", []chat.Option{chat.WithStop("END")}},
		{"stop with raw low over public minimal", "stop only with thinking disabled", []chat.Option{chat.WithStop("END"), chat.WithReasoningEffort(chat.ReasoningEffortMinimal), chat.WithOpenAIOptions(map[string]any{"reasoning_effort": "low"})}},
		{"cached tool with forced emulation", "cache control on tools", []chat.Option{
			chat.WithTools([]chat.Tool{chat.WithToolCacheControl(chat.FunctionTool("get_weather", "", []byte(`{"type":"object"}`)), chat.CacheTTL5m())}),
			chat.WithToolsEmulationMode(chat.ToolsEmulationForce),
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			calls := 0
			useArkTestTransport(t, func(r *http.Request) (*http.Response, error) {
				calls++
				return nil, errors.New("unexpected request")
			})
			client := New(Config{Provider: "ark", OpenAIAPIKey: "ark-key", OpenAIModel: "seed-2-0-lite-260428"})
			_, err := client.Chat(context.Background(), append([]chat.Option{chat.WithMessages(chat.User("hi"))}, tt.opts...)...)
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("expected %q error, got %v", tt.wantErr, err)
			}
			if calls != 0 {
				t.Fatalf("%d requests sent, want 0", calls)
			}
		})
	}
}

// minimal turns thinking off on Ark Seed models, so stop is sent with it, from
// the public option or the raw one.
func TestClientChatArkSendsStopWithMinimalEffort(t *testing.T) {
	for name, opts := range map[string][]chat.Option{
		"public": {chat.WithReasoningEffort(chat.ReasoningEffortMinimal)},
		"raw":    {chat.WithOpenAIOptions(map[string]any{"reasoning_effort": "minimal"})},
	} {
		t.Run(name, func(t *testing.T) {
			var body map[string]any
			useArkTestTransport(t, func(r *http.Request) (*http.Response, error) {
				_ = json.NewDecoder(r.Body).Decode(&body)
				resp := `{"id":"x","object":"chat.completion","created":0,"model":"seed-2-0-lite-260428",
					"choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"ok"}}]}`
				return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(resp)), Request: r}, nil
			})
			client := New(Config{Provider: "ark", OpenAIAPIKey: "ark-key", OpenAIModel: "seed-2-0-lite-260428"})
			if _, err := client.Chat(context.Background(), append([]chat.Option{chat.WithMessages(chat.User("hi")), chat.WithStop("END")}, opts...)...); err != nil {
				t.Fatal(err)
			}
			if body["reasoning_effort"] != "minimal" || body["thinking"] != nil {
				t.Fatalf("effort not sent as minimal: %v", body)
			}
			if stop, _ := body["stop"].([]any); len(stop) != 1 || stop[0] != "END" {
				t.Fatalf("stop = %v", body["stop"])
			}
		})
	}
}

// The Ark route sends only the Ark key and ChatHeaders, not the headers the
// SDK reads from OPENAI_* variables for another gateway.
func TestClientChatArkIgnoresOpenAIEnvironmentHeaders(t *testing.T) {
	t.Setenv("OPENAI_CUSTOM_HEADERS", "X-Gateway-Key: gateway-secret")
	t.Setenv("OPENAI_ORG_ID", "org-1")
	t.Setenv("OPENAI_PROJECT_ID", "proj-1")
	var got http.Header
	useArkTestTransport(t, func(r *http.Request) (*http.Response, error) {
		got = r.Header.Clone()
		resp := `{"id":"x","object":"chat.completion","created":0,"model":"seed-2-0-lite-260428",
			"choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"ok"}}]}`
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(resp)), Request: r}, nil
	})
	client := New(Config{Provider: "ark", OpenAIAPIKey: "ark-key", OpenAIModel: "seed-2-0-lite-260428", ChatHeaders: map[string]string{"X-Caller": "1"}})
	if _, err := client.Chat(context.Background(), chat.WithMessages(chat.User("hi"))); err != nil {
		t.Fatal(err)
	}
	if got.Get("Authorization") != "Bearer ark-key" || got.Get("X-Caller") != "1" {
		t.Fatalf("missing Ark key or ChatHeaders: %v", got)
	}
	for _, key := range []string{"X-Gateway-Key", "OpenAI-Organization", "OpenAI-Project"} {
		if v := got.Get(key); v != "" {
			t.Fatalf("%s = %q sent to Ark", key, v)
		}
	}
}
