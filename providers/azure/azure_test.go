package azure

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/quailyquaily/uniai/chat"
	"github.com/quailyquaily/uniai/internal/oaicompat"
	"github.com/quailyquaily/uniai/jsonmap"
)

func TestApplyAzureOptionsMapsPromptCacheRetention(t *testing.T) {
	params := oaicompat.ChatParams{}
	if err := applyAzureOptions(&params, jsonmap.JSONMap{
		"prompt_cache_retention": "24h",
	}, nil); err != nil {
		t.Fatalf("applyAzureOptions: %v", err)
	}

	data, err := json.Marshal(params)
	if err != nil {
		t.Fatalf("marshal params: %v", err)
	}
	if !strings.Contains(string(data), `"prompt_cache_retention":"24h"`) {
		t.Fatalf("expected prompt_cache_retention in payload, got %s", string(data))
	}
}

func TestToResultReadsCachedInputTokens(t *testing.T) {
	resp := &oaicompat.ChatCompletion{
		Model: "deployment",
		Usage: oaicompat.CompletionUsage{
			PromptTokens:     10,
			CompletionTokens: 3,
			TotalTokens:      13,
			PromptTokensDetails: oaicompat.PromptTokensDetails{
				CachedTokens: oaicompat.Int64(4),
			},
		},
		Choices: []oaicompat.ChatCompletionChoice{
			{
				Message: oaicompat.ChatCompletionMessage{
					Content: "hello",
				},
			},
		},
	}

	result := toResult(resp)
	if result.Usage.Cache.CachedInputTokens != 4 {
		t.Fatalf("unexpected cache usage: %#v", result.Usage.Cache)
	}
}

func TestToResultReadsTopLevelCachedTokensFallback(t *testing.T) {
	var resp oaicompat.ChatCompletion
	if err := json.Unmarshal([]byte(`{
		"model": "deployment",
		"choices": [
			{
				"message": {
					"role": "assistant",
					"content": "hello"
				}
			}
		],
		"usage": {
			"prompt_tokens": 10,
			"completion_tokens": 3,
			"total_tokens": 13,
			"cached_tokens": 5
		}
	}`), &resp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}

	result := toResult(&resp)
	if result.Usage.Cache.CachedInputTokens != 5 {
		t.Fatalf("unexpected cache usage: %#v", result.Usage.Cache)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func fakeHTTPResponse(req *http.Request, status int, contentType, body string, headers map[string]string) *http.Response {
	hdr := make(http.Header)
	if contentType != "" {
		hdr.Set("Content-Type", contentType)
	}
	for k, v := range headers {
		hdr.Set(k, v)
	}
	return &http.Response{
		StatusCode: status,
		Status:     http.StatusText(status),
		Header:     hdr,
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    req,
	}
}

const fakeChatCompletionJSON = `{
	"id": "chatcmpl-1",
	"object": "chat.completion",
	"model": "dep-model",
	"choices": [{
		"index": 0,
		"message": {"role": "assistant", "content": "hello from azure"},
		"finish_reason": "stop"
	}],
	"usage": {"prompt_tokens": 8, "completion_tokens": 3, "total_tokens": 11}
}`

func TestNewValidationErrors(t *testing.T) {
	cases := []struct {
		name      string
		cfg       Config
		wantError string
		forbid    string
	}{
		{
			name: "missing_api_key",
			cfg: Config{
				Endpoint:   "https://azure.example",
				Deployment: "dep",
			},
			wantError: "azure openai api key and endpoint are required",
		},
		{
			name: "missing_endpoint",
			cfg: Config{
				APIKey:     "az-key",
				Deployment: "dep",
			},
			wantError: "azure openai api key and endpoint are required",
		},
		{
			name: "missing_deployment",
			cfg: Config{
				APIKey:   "az-key",
				Endpoint: "https://azure.example",
			},
			wantError: "azure openai deployment is required",
		},
		{
			name: "endpoint_missing_scheme",
			cfg: Config{
				APIKey:     "az-key",
				Endpoint:   "azure.example",
				Deployment: "dep",
			},
			wantError: "scheme and host are required",
		},
		{
			name: "endpoint_malformed",
			cfg: Config{
				APIKey:     "az-key",
				Endpoint:   "://bad",
				Deployment: "dep",
			},
			wantError: "azure openai endpoint",
		},
		{
			name: "endpoint_missing_host",
			cfg: Config{
				APIKey:     "az-key",
				Endpoint:   "https:///only-path",
				Deployment: "dep",
			},
			wantError: "scheme and host are required",
		},
		{
			name: "endpoint_opaque",
			cfg: Config{
				APIKey:     "az-key",
				Endpoint:   "https:opaque",
				Deployment: "dep",
			},
			wantError: "scheme and host are required",
		},
		{
			name: "endpoint_userinfo_rejected",
			cfg: Config{
				APIKey:     "az-key",
				Endpoint:   "https://user:supersecret@azure.example",
				Deployment: "dep",
			},
			wantError: "URL credentials are not allowed",
			forbid:    "supersecret",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := New(tc.cfg)
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.wantError)
			}
			if !strings.Contains(err.Error(), tc.wantError) {
				t.Fatalf("error = %q, want substring %q", err.Error(), tc.wantError)
			}
			if tc.forbid != "" && strings.Contains(err.Error(), tc.forbid) {
				t.Fatalf("error %q leaked forbidden substring %q", err.Error(), tc.forbid)
			}
		})
	}
}

func TestChatBlockingRequestAndHeaders(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "sk-ambient-should-not-leak")
	t.Setenv("OPENAI_ADMIN_KEY", "sk-admin-should-not-leak")

	var captured *http.Request
	var capturedBody []byte
	client := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			var err error
			capturedBody, err = io.ReadAll(req.Body)
			if err != nil {
				return nil, err
			}
			captured = req
			return fakeHTTPResponse(req, http.StatusOK, "application/json", fakeChatCompletionJSON, nil), nil
		}),
	}

	headers := map[string]string{
		"X-Custom-Header": "custom-val",
	}
	p, err := New(Config{
		APIKey:     "az-secret",
		Endpoint:   "https://my-resource.openai.azure.com#frag",
		Deployment: "dep-model",
		Headers:    headers,
		HTTPClient: client,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	// Mutating caller map after New must not affect requests.
	headers["Api-Key"] = "mutated-after-new"

	res, err := p.Chat(context.Background(), &chat.Request{
		Model: "ignored-caller-model",
		Messages: []chat.Message{
			chat.User("hello"),
		},
	})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if res.Text != "hello from azure" {
		t.Fatalf("res.Text = %q, want %q", res.Text, "hello from azure")
	}
	if raw, ok := res.Raw.(json.RawMessage); !ok || string(raw) != fakeChatCompletionJSON {
		t.Fatalf("res.Raw = %T (%q), want exact fakeChatCompletionJSON", res.Raw, raw)
	}
	if captured == nil {
		t.Fatalf("expected request to be captured")
	}
	if captured.Method != http.MethodPost {
		t.Fatalf("Method = %q, want POST", captured.Method)
	}
	if captured.URL.Scheme != "https" || captured.URL.Host != "my-resource.openai.azure.com" {
		t.Fatalf("URL origin = %s://%s, want https://my-resource.openai.azure.com", captured.URL.Scheme, captured.URL.Host)
	}
	if got := captured.URL.EscapedPath(); got != "/openai/deployments/dep-model/chat/completions" {
		t.Fatalf("EscapedPath = %q, want %q", got, "/openai/deployments/dep-model/chat/completions")
	}
	if captured.URL.Fragment != "" {
		t.Fatalf("Fragment = %q, want empty", captured.URL.Fragment)
	}
	q := captured.URL.Query()
	if versions := q["api-version"]; len(versions) != 1 || versions[0] != azureAPIVersion {
		t.Fatalf("api-version = %#v, want [%q]", versions, azureAPIVersion)
	}
	if got := captured.Header.Get("Api-Key"); got != "az-secret" {
		t.Fatalf("Api-Key = %q, want %q", got, "az-secret")
	}
	if authVals := captured.Header.Values("Authorization"); len(authVals) != 0 {
		t.Fatalf("Authorization = %#v, want none", authVals)
	}
	if got := captured.Header.Get("X-Custom-Header"); got != "custom-val" {
		t.Fatalf("X-Custom-Header = %q, want %q", got, "custom-val")
	}

	var payload map[string]any
	if err := json.Unmarshal(capturedBody, &payload); err != nil {
		t.Fatalf("unmarshal request body: %v", err)
	}
	if payload["model"] != "dep-model" {
		t.Fatalf("body model = %#v, want %q", payload["model"], "dep-model")
	}
}

func TestChatConfigHeadersOverridePrecedence(t *testing.T) {
	var captured *http.Request
	client := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			captured = req
			return fakeHTTPResponse(req, http.StatusOK, "application/json", fakeChatCompletionJSON, nil), nil
		}),
	}

	p, err := New(Config{
		APIKey:     "az-default-key",
		Endpoint:   "https://azure.example",
		Deployment: "dep-model",
		Headers: map[string]string{
			"Api-Key":       "az-override-key",
			"Authorization": "Bearer explicit-override",
		},
		HTTPClient: client,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	if _, err := p.Chat(context.Background(), &chat.Request{
		Messages: []chat.Message{chat.User("hi")},
	}); err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if got := captured.Header.Get("Api-Key"); got != "az-override-key" {
		t.Fatalf("Api-Key = %q, want %q", got, "az-override-key")
	}
	if got := captured.Header.Get("Authorization"); got != "Bearer explicit-override" {
		t.Fatalf("Authorization = %q, want %q", got, "Bearer explicit-override")
	}
}

func TestChatEndpointRoutingVariants(t *testing.T) {
	cases := []struct {
		name            string
		endpoint        string
		deployment      string
		apiVersion      string
		wantScheme      string
		wantHost        string
		wantEscapedPath string
		wantAPIVersion  string
		wantExtraQuery  map[string]string
	}{
		{
			name:            "prefix_without_trailing_slash",
			endpoint:        "https://azure.example/prefix",
			deployment:      "dep-1",
			wantScheme:      "https",
			wantHost:        "azure.example",
			wantEscapedPath: "/prefix/openai/deployments/dep-1/chat/completions",
			wantAPIVersion:  azureAPIVersion,
		},
		{
			name:            "prefix_with_trailing_slash",
			endpoint:        "https://azure.example/prefix/",
			deployment:      "dep-1",
			wantScheme:      "https",
			wantHost:        "azure.example",
			wantEscapedPath: "/prefix/openai/deployments/dep-1/chat/completions",
			wantAPIVersion:  azureAPIVersion,
		},
		{
			name:            "nested_prefix_and_http_scheme",
			endpoint:        "http://127.0.0.1:8080/gateway/v1/",
			deployment:      "dep-local",
			apiVersion:      "2024-10-21",
			wantScheme:      "http",
			wantHost:        "127.0.0.1:8080",
			wantEscapedPath: "/gateway/v1/openai/deployments/dep-local/chat/completions",
			wantAPIVersion:  "2024-10-21",
		},
		{
			name:            "endpoint_query_preserved_with_configured_api_version",
			endpoint:        "https://azure.example/prefix?foo=bar",
			deployment:      "dep-1",
			apiVersion:      "2024-10-21",
			wantScheme:      "https",
			wantHost:        "azure.example",
			wantEscapedPath: "/prefix/openai/deployments/dep-1/chat/completions",
			wantAPIVersion:  "2024-10-21",
			wantExtraQuery:  map[string]string{"foo": "bar"},
		},
		{
			name:            "endpoint_query_api_version_wins_without_duplication",
			endpoint:        "https://azure.example/prefix?foo=bar&api-version=2025-01-01",
			deployment:      "dep-1",
			apiVersion:      "2024-10-21",
			wantScheme:      "https",
			wantHost:        "azure.example",
			wantEscapedPath: "/prefix/openai/deployments/dep-1/chat/completions",
			wantAPIVersion:  "2025-01-01",
			wantExtraQuery:  map[string]string{"foo": "bar"},
		},
		{
			name:            "deployment_with_space",
			endpoint:        "https://azure.example",
			deployment:      "my dep",
			wantScheme:      "https",
			wantHost:        "azure.example",
			wantEscapedPath: "/openai/deployments/my%20dep/chat/completions",
			wantAPIVersion:  azureAPIVersion,
		},
		{
			name:            "deployment_dot_dot",
			endpoint:        "https://azure.example",
			deployment:      "..",
			wantScheme:      "https",
			wantHost:        "azure.example",
			wantEscapedPath: "/openai/deployments/%2E%2E/chat/completions",
			wantAPIVersion:  azureAPIVersion,
		},
		{
			name:            "deployment_single_dot",
			endpoint:        "https://azure.example",
			deployment:      ".",
			wantScheme:      "https",
			wantHost:        "azure.example",
			wantEscapedPath: "/openai/deployments/%2E/chat/completions",
			wantAPIVersion:  azureAPIVersion,
		},
		{
			name:            "deployment_with_slash",
			endpoint:        "https://azure.example/prefix",
			deployment:      "team/gpt-4o",
			wantScheme:      "https",
			wantHost:        "azure.example",
			wantEscapedPath: "/prefix/openai/deployments/team%2Fgpt-4o/chat/completions",
			wantAPIVersion:  azureAPIVersion,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var captured *http.Request
			client := &http.Client{
				Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
					captured = req
					return fakeHTTPResponse(req, http.StatusOK, "application/json", fakeChatCompletionJSON, nil), nil
				}),
			}

			p, err := New(Config{
				APIKey:     "az-key",
				Endpoint:   tc.endpoint,
				Deployment: tc.deployment,
				APIVersion: tc.apiVersion,
				HTTPClient: client,
			})
			if err != nil {
				t.Fatalf("New: %v", err)
			}

			if _, err := p.Chat(context.Background(), &chat.Request{
				Messages: []chat.Message{chat.User("ping")},
			}); err != nil {
				t.Fatalf("Chat: %v", err)
			}

			if captured == nil {
				t.Fatalf("request was not captured")
			}
			if captured.URL.Scheme != tc.wantScheme || captured.URL.Host != tc.wantHost {
				t.Fatalf("origin = %s://%s, want %s://%s", captured.URL.Scheme, captured.URL.Host, tc.wantScheme, tc.wantHost)
			}
			if got := captured.URL.EscapedPath(); got != tc.wantEscapedPath {
				t.Fatalf("EscapedPath = %q, want %q", got, tc.wantEscapedPath)
			}
			q := captured.URL.Query()
			if versions := q["api-version"]; len(versions) != 1 || versions[0] != tc.wantAPIVersion {
				t.Fatalf("api-version = %#v, want [%q]", versions, tc.wantAPIVersion)
			}
			for k, wantVal := range tc.wantExtraQuery {
				if vals := q[k]; len(vals) != 1 || vals[0] != wantVal {
					t.Fatalf("query[%q] = %#v, want [%q]", k, vals, wantVal)
				}
			}
		})
	}
}

func TestChatStreamingRequestAndSSE(t *testing.T) {
	sseBody := strings.Join([]string{
		`data: {"id":"chatcmpl-s1","object":"chat.completion.chunk","model":"dep-stream","choices":[{"index":0,"delta":{"role":"assistant","content":"Hel"},"finish_reason":null}]}`,
		"",
		`data: {"id":"chatcmpl-s1","object":"chat.completion.chunk","model":"dep-stream","choices":[{"index":0,"delta":{"content":"lo!"},"finish_reason":"stop"}]}`,
		"",
		`data: {"id":"chatcmpl-s1","object":"chat.completion.chunk","model":"dep-stream","choices":[],"usage":{"prompt_tokens":6,"completion_tokens":2,"total_tokens":8}}`,
		"",
		`data: [DONE]`,
		"",
	}, "\n")

	var captured *http.Request
	var capturedBody []byte
	client := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			var err error
			capturedBody, err = io.ReadAll(req.Body)
			if err != nil {
				return nil, err
			}
			captured = req
			return fakeHTTPResponse(req, http.StatusOK, "text/event-stream", sseBody, nil), nil
		}),
	}

	p, err := New(Config{
		APIKey:     "az-stream-key",
		Endpoint:   "https://azure.example/prefix/",
		Deployment: "dep stream",
		APIVersion: "2024-10-21",
		HTTPClient: client,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	var deltas strings.Builder
	var sawDone bool
	res, err := p.Chat(context.Background(), &chat.Request{
		Messages: []chat.Message{chat.User("say hello")},
		Options: chat.Options{
			OnStream: func(ev chat.StreamEvent) error {
				if ev.Delta != "" {
					if rawChunk, ok := ev.Raw.(json.RawMessage); !ok || !json.Valid(rawChunk) {
						t.Errorf("delta Raw = %T, want valid json.RawMessage", ev.Raw)
					}
					deltas.WriteString(ev.Delta)
				}
				if ev.Done {
					if rawChunks, ok := ev.Raw.([]json.RawMessage); !ok || len(rawChunks) != 3 {
						t.Errorf("done Raw = %T, want 3 []json.RawMessage chunks", ev.Raw)
					}
					sawDone = true
				}
				return nil
			},
		},
	})
	if err != nil {
		t.Fatalf("Chat stream: %v", err)
	}
	if !sawDone {
		t.Fatalf("expected Done stream event")
	}
	if rawChunks, ok := res.Raw.([]json.RawMessage); !ok || len(rawChunks) != 3 {
		t.Fatalf("res.Raw = %T, want 3 []json.RawMessage chunks", res.Raw)
	}
	if deltas.String() != "Hello!" || res.Text != "Hello!" {
		t.Fatalf("streamed=%q res.Text=%q, want %q", deltas.String(), res.Text, "Hello!")
	}
	if res.Usage.TotalTokens != 8 {
		t.Fatalf("Usage = %#v, want TotalTokens=8", res.Usage)
	}

	if captured == nil {
		t.Fatalf("request was not captured")
	}
	if captured.Method != http.MethodPost {
		t.Fatalf("Method = %q, want POST", captured.Method)
	}
	if got := captured.URL.EscapedPath(); got != "/prefix/openai/deployments/dep%20stream/chat/completions" {
		t.Fatalf("EscapedPath = %q, want %q", got, "/prefix/openai/deployments/dep%20stream/chat/completions")
	}
	if versions := captured.URL.Query()["api-version"]; len(versions) != 1 || versions[0] != "2024-10-21" {
		t.Fatalf("api-version = %#v, want [\"2024-10-21\"]", versions)
	}
	if got := captured.Header.Get("Api-Key"); got != "az-stream-key" {
		t.Fatalf("Api-Key = %q, want %q", got, "az-stream-key")
	}
	if authVals := captured.Header.Values("Authorization"); len(authVals) != 0 {
		t.Fatalf("Authorization = %#v, want none", authVals)
	}

	var payload map[string]any
	if err := json.Unmarshal(capturedBody, &payload); err != nil {
		t.Fatalf("unmarshal stream request body: %v", err)
	}
	if payload["stream"] != true {
		t.Fatalf("body stream = %#v, want true", payload["stream"])
	}
	if payload["model"] != "dep stream" {
		t.Fatalf("body model = %#v, want %q", payload["model"], "dep stream")
	}
}

func TestChatRetriesAndOpenAIErrorPreserved(t *testing.T) {
	intPtr := func(v int) *int { return &v }
	cases := []struct {
		name         string
		maxRetries   *int
		wantAttempts int
	}{
		{
			name:         "zero_disables_retries",
			maxRetries:   intPtr(0),
			wantAttempts: 1,
		},
		{
			name:         "negative_clamped_to_zero",
			maxRetries:   intPtr(-2),
			wantAttempts: 1,
		},
		{
			name:         "two_retries_makes_three_attempts",
			maxRetries:   intPtr(2),
			wantAttempts: 3,
		},
		{
			name:         "nil_uses_sdk_default_two_retries",
			maxRetries:   nil,
			wantAttempts: 3,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var attempts atomic.Int32
			client := &http.Client{
				Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
					attempts.Add(1)
					if got := req.URL.EscapedPath(); got != "/prefix/openai/deployments/dep-retry/chat/completions" {
						t.Errorf("attempt %d EscapedPath = %q", attempts.Load(), got)
					}
					q := req.URL.Query()
					if versions := q["api-version"]; len(versions) != 1 || versions[0] != azureAPIVersion {
						t.Errorf("attempt %d api-version = %#v", attempts.Load(), versions)
					}
					if foo := q["foo"]; len(foo) != 1 || foo[0] != "bar" {
						t.Errorf("attempt %d foo = %#v", attempts.Load(), foo)
					}
					return fakeHTTPResponse(
						req,
						http.StatusInternalServerError,
						"application/json",
						`{"error":{"message":"upstream boom","type":"server_error"}}`,
						map[string]string{"Retry-After-Ms": "1"},
					), nil
				}),
			}

			var maxRetriesCopy *int
			if tc.maxRetries != nil {
				v := *tc.maxRetries
				maxRetriesCopy = &v
			}
			p, err := New(Config{
				APIKey:     "az-key",
				Endpoint:   "https://azure.example/prefix?foo=bar",
				Deployment: "dep-retry",
				HTTPClient: client,
				MaxRetries: maxRetriesCopy,
			})
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			if maxRetriesCopy != nil {
				*maxRetriesCopy = 5
			}

			_, err = p.Chat(context.Background(), &chat.Request{
				Messages: []chat.Message{chat.User("hello")},
			})
			if err == nil {
				t.Fatalf("expected error on 500 response")
			}
			if got := int(attempts.Load()); got != tc.wantAttempts {
				t.Fatalf("attempts = %d, want %d (err=%v)", got, tc.wantAttempts, err)
			}
			var httpErr *chat.HTTPError
			if !errors.As(err, &httpErr) {
				t.Fatalf("expected *chat.HTTPError, got %T (%v)", err, err)
			}
			if httpErr.Provider != "azure" || httpErr.StatusCode != http.StatusInternalServerError || httpErr.Message != "upstream boom" || httpErr.Type != "server_error" {
				t.Fatalf("unexpected *chat.HTTPError: %+v", httpErr)
			}
		})
	}
}

func TestBuildAzureRoutingNormalizationAndOptionsPrecedence(t *testing.T) {
	u, err := buildAzureRouting("https://azure.example/prefix/?foo=1&api-version=&api-version=2025-02-01#frag", "../dep", azureAPIVersion)
	if err != nil {
		t.Fatalf("buildAzureRouting: %v", err)
	}
	if got := u.EscapedPath(); got != "/prefix/openai/deployments/..%2Fdep/chat/completions" {
		t.Fatalf("EscapedPath = %q", got)
	}
	if u.Fragment != "" {
		t.Fatalf("Fragment = %q, want empty", u.Fragment)
	}
	if versions := u.Query()["api-version"]; len(versions) != 1 || versions[0] != azureAPIVersion {
		t.Fatalf("api-version = %#v, want [%q]", versions, azureAPIVersion)
	}

	// Options.Azure wins over Options.OpenAI when non-empty, and explicit 0/false survive.
	var capturedBody []byte
	client := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			var readErr error
			capturedBody, readErr = io.ReadAll(req.Body)
			if readErr != nil {
				return nil, readErr
			}
			return fakeHTTPResponse(req, http.StatusOK, "application/json", fakeChatCompletionJSON, nil), nil
		}),
	}
	p, err := New(Config{
		APIKey:     "az-key",
		Endpoint:   "https://azure.example",
		Deployment: "dep-model",
		HTTPClient: client,
	})
	if err != nil {
		t.Fatal(err)
	}
	zero := 0.0
	if _, err := p.Chat(context.Background(), &chat.Request{
		Messages: []chat.Message{chat.User("hi")},
		Options: chat.Options{
			Temperature: &zero,
			Azure:       jsonmap.JSONMap{"seed": 0, "store": false},
			OpenAI:      jsonmap.JSONMap{"seed": 99, "store": true},
		},
	}); err != nil {
		t.Fatal(err)
	}
	var payload map[string]any
	if err := json.Unmarshal(capturedBody, &payload); err != nil {
		t.Fatal(err)
	}
	if payload["temperature"] != float64(0) || payload["seed"] != float64(0) || payload["store"] != false {
		t.Fatalf("explicit zero/false or Azure option precedence lost: %s", capturedBody)
	}
}
