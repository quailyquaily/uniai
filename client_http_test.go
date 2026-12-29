package uniai

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/quailyquaily/uniai/audio"
	"github.com/quailyquaily/uniai/chat"
	"github.com/quailyquaily/uniai/classify"
	"github.com/quailyquaily/uniai/embedding"
	"github.com/quailyquaily/uniai/image"
	"github.com/quailyquaily/uniai/internal/httputil"
	"github.com/quailyquaily/uniai/rerank"
	"github.com/quailyquaily/uniai/subscription"
)

// poisonDefaultHTTP fails the test if any code path falls back to
// httputil.DefaultClient or http.DefaultTransport instead of using the
// configured per-client *http.Client.
func poisonDefaultHTTP(t *testing.T) {
	t.Helper()
	origHttputilClient := httputil.DefaultClient
	origDefaultTransport := http.DefaultTransport
	poison := rootRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		t.Errorf("unexpected fallback to global default transport for %s %s", r.Method, r.URL)
		return nil, fmt.Errorf("global default transport poisoned: %s %s", r.Method, r.URL)
	})
	httputil.DefaultClient = &http.Client{Transport: poison}
	http.DefaultTransport = poison
	t.Cleanup(func() {
		httputil.DefaultClient = origHttputilClient
		http.DefaultTransport = origDefaultTransport
	})
}

type trackedHTTPClient struct {
	client        *http.Client
	transport     http.RoundTripper
	timeout       time.Duration
	checkRedirect func(*http.Request, []*http.Request) error
	calls         atomic.Int32
}

func newTrackedHTTPClient(fn func(*http.Request) (*http.Response, error)) *trackedHTTPClient {
	t := &trackedHTTPClient{
		timeout:       45 * time.Second,
		checkRedirect: func(*http.Request, []*http.Request) error { return nil },
	}
	t.transport = rootRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		t.calls.Add(1)
		return fn(r)
	})
	t.client = &http.Client{
		Transport:     t.transport,
		Timeout:       t.timeout,
		CheckRedirect: t.checkRedirect,
	}
	return t
}

func (tr *trackedHTTPClient) assertUnmutated(t *testing.T) {
	t.Helper()
	if tr.client.Timeout != tr.timeout {
		t.Fatalf("caller HTTPClient.Timeout mutated: got %s, want %s", tr.client.Timeout, tr.timeout)
	}
	if reflect.ValueOf(tr.client.Transport).Pointer() != reflect.ValueOf(tr.transport).Pointer() {
		t.Fatalf("caller HTTPClient.Transport mutated")
	}
	if tr.client.CheckRedirect == nil || reflect.ValueOf(tr.client.CheckRedirect).Pointer() != reflect.ValueOf(tr.checkRedirect).Pointer() {
		t.Fatalf("caller HTTPClient.CheckRedirect mutated")
	}
}

func jsonHTTPResponse(req *http.Request, status int, body string, extraHeaders map[string]string) *http.Response {
	h := http.Header{"Content-Type": {"application/json"}}
	for k, v := range extraHeaders {
		h.Set(k, v)
	}
	return &http.Response{
		StatusCode: status,
		Status:     fmt.Sprintf("%d %s", status, http.StatusText(status)),
		Header:     h,
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    req,
	}
}

func base64Float32Vector(vals ...float32) string {
	buf := make([]byte, len(vals)*4)
	for i, v := range vals {
		binary.LittleEndian.PutUint32(buf[i*4:], math.Float32bits(v))
	}
	return base64.StdEncoding.EncodeToString(buf)
}

func minimalWAVBytes() []byte {
	var buf bytes.Buffer
	buf.WriteString("RIFF")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(36+4))
	buf.WriteString("WAVEfmt ")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(16))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(16000))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(32000))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(2))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(16))
	buf.WriteString("data")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(4))
	buf.Write([]byte{0, 0, 0, 0})
	return buf.Bytes()
}

func minimalPNGBytes() []byte {
	// Valid 1x1 PNG bytes.
	b, _ := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=")
	return b
}

func TestConfigHTTPClientRoutesAllChatProviders(t *testing.T) {
	poisonDefaultHTTP(t)

	// Set OPENAI_* env vars to also verify Ark ignores them while honouring Config.HTTPClient.
	t.Setenv("OPENAI_CUSTOM_HEADERS", "X-Env-Leak: leaked")
	t.Setenv("OPENAI_ORG_ID", "org-leak")

	openAIChatBody := `{"id":"chatcmpl-1","object":"chat.completion","created":1,"model":"m","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"ok"}}],"usage":{"prompt_tokens":3,"completion_tokens":1,"total_tokens":4}}`
	openAIRespBody := `{"id":"resp_1","object":"response","status":"completed","model":"m","output":[{"id":"msg_1","type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"ok","annotations":[]}]}],"usage":{"input_tokens":3,"output_tokens":1,"total_tokens":4}}`
	anthropicBody := `{"id":"msg_1","model":"m","stop_reason":"end_turn","content":[{"type":"text","text":"ok"}],"usage":{"input_tokens":3,"output_tokens":1}}`
	geminiBody := `{"candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":1,"totalTokenCount":4}}`
	bedrockBody := `{"content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":3,"output_tokens":1}}`
	cloudflareBody := `{"success":true,"result":{"response":"ok"}}`

	cases := []struct {
		name     string
		provider string
		model    string
		body     string
		wantPath string
		checkReq func(*testing.T, *http.Request)
	}{
		{
			name:     "openai",
			provider: "openai",
			model:    "gpt-5.2",
			body:     openAIChatBody,
			wantPath: "/v1/chat/completions",
		},
		{
			name:     "ark",
			provider: "ark",
			model:    "doubao-seed-2-1-lite-260915",
			body:     openAIChatBody,
			wantPath: "/api/v3/chat/completions",
			checkReq: func(t *testing.T, r *http.Request) {
				if r.Header.Get("X-Env-Leak") != "" || r.Header.Get("OpenAI-Organization") != "" {
					t.Errorf("ark leaked OPENAI_* environment headers: %v", r.Header)
				}
			},
		},
		{
			name:     "openai_resp",
			provider: "openai_resp",
			model:    "gpt-5.4",
			body:     openAIRespBody,
			wantPath: "/v1/responses",
		},
		{
			name:     "openai_codex_apikey",
			provider: "openai_codex",
			model:    "gpt-5.4",
			body:     openAIRespBody,
			wantPath: "/v1/responses",
		},
		{
			name:     "sakana",
			provider: "sakana",
			model:    "sakana-1",
			body:     openAIRespBody,
			wantPath: "/v1/responses",
		},
		{
			name:     "anthropic",
			provider: "anthropic",
			model:    "claude-sonnet-4-6",
			body:     anthropicBody,
			wantPath: "/v1/messages",
		},
		{
			name:     "minimax",
			provider: "minimax",
			model:    "MiniMax-M4",
			body:     anthropicBody,
			wantPath: "/anthropic/v1/messages",
		},
		{
			name:     "gemini",
			provider: "gemini",
			model:    "gemini-3.8-flash",
			body:     geminiBody,
			wantPath: "/v1beta/models/gemini-3.8-flash:generateContent",
		},
		{
			name:     "azure",
			provider: "azure",
			model:    "dep-model",
			body:     openAIChatBody,
			wantPath: "/openai/deployments/dep-model/chat/completions",
		},
		{
			name:     "bedrock",
			provider: "bedrock",
			model:    "anthropic.claude-sonnet-4-6",
			body:     bedrockBody,
			wantPath: "/model/anthropic.claude-sonnet-4-6/invoke",
		},
		{
			name:     "cloudflare",
			provider: "cloudflare",
			model:    "@cf/meta/llama-3.1-8b-instruct",
			body:     cloudflareBody,
			wantPath: "/client/v4/accounts/cf-acct/ai/run/@cf/meta/llama-3.1-8b-instruct",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tracked := newTrackedHTTPClient(func(r *http.Request) (*http.Response, error) {
				if r.URL.Path != tc.wantPath {
					t.Errorf("path = %q, want %q", r.URL.Path, tc.wantPath)
				}
				if tc.checkReq != nil {
					tc.checkReq(t, r)
				}
				return jsonHTTPResponse(r, http.StatusOK, tc.body, nil), nil
			})

			c := New(Config{
				Provider:            tc.provider,
				HTTPClient:          tracked.client,
				Pricing:             &PricingCatalog{},
				OpenAIAPIKey:        "oai-key",
				OpenAIModel:         tc.model,
				AnthropicAPIKey:     "ant-key",
				AnthropicModel:      tc.model,
				MiniMaxAPIKey:       "mm-key",
				MiniMaxModel:        tc.model,
				GeminiAPIKey:        "gem-key",
				GeminiModel:         tc.model,
				AzureOpenAIAPIKey:   "az-key",
				AzureOpenAIEndpoint: "https://azure.example",
				AzureOpenAIModel:    tc.model,
				AwsKey:              "AKIAEXAMPLE",
				AwsSecret:           "secret",
				AwsRegion:           "us-east-1",
				AwsBedrockModelArn:  tc.model,
				CloudflareAccountID: "cf-acct",
				CloudflareAPIToken:  "cf-tok",
			})

			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()

			res, err := c.Chat(ctx, chat.WithModel(tc.model), chat.WithMessages(chat.User("hello")))
			if err != nil {
				t.Fatalf("Chat(%s): %v", tc.provider, err)
			}
			if res.Text != "ok" {
				t.Fatalf("Chat(%s) text = %q, want ok", tc.provider, res.Text)
			}
			if tracked.calls.Load() != 1 {
				t.Fatalf("Chat(%s) calls = %d, want 1", tc.provider, tracked.calls.Load())
			}
			tracked.assertUnmutated(t)
		})
	}
}

func TestConfigHTTPClientRoutesAllCountTokensProviders(t *testing.T) {
	poisonDefaultHTTP(t)

	cases := []struct {
		provider string
		model    string
		body     string
		wantPath string
	}{
		{"anthropic", "claude-sonnet-5-5", `{"input_tokens":42}`, "/v1/messages/count_tokens"},
		{"gemini", "gemini-3.8-flash", `{"totalTokens":42}`, "/v1beta/models/gemini-3.8-flash:countTokens"},
		{"openai_resp", "gpt-6-sol", `{"input_tokens":42}`, "/v1/responses/input_tokens"},
		{"openai_codex", "gpt-5.4", `{"input_tokens":42}`, "/v1/responses/input_tokens"},
		{"bedrock", "anthropic.claude-sonnet-5-5", `{"inputTokens":42}`, "/model/anthropic.claude-sonnet-5-5/count-tokens"},
	}

	for _, tc := range cases {
		t.Run(tc.provider, func(t *testing.T) {
			tracked := newTrackedHTTPClient(func(r *http.Request) (*http.Response, error) {
				if r.URL.Path != tc.wantPath {
					t.Errorf("path = %q, want %q", r.URL.Path, tc.wantPath)
				}
				return jsonHTTPResponse(r, http.StatusOK, tc.body, nil), nil
			})

			c := New(Config{
				Provider:           tc.provider,
				HTTPClient:         tracked.client,
				AnthropicAPIKey:    "ant-key",
				AnthropicModel:     tc.model,
				GeminiAPIKey:       "gem-key",
				GeminiModel:        tc.model,
				OpenAIAPIKey:       "oai-key",
				OpenAIModel:        tc.model,
				AwsKey:             "AKIAEXAMPLE",
				AwsSecret:          "secret",
				AwsRegion:          "us-east-1",
				AwsBedrockModelArn: tc.model,
			})

			got, err := c.CountTokens(context.Background(), chat.WithMessages(chat.User("hello")))
			if err != nil {
				t.Fatalf("CountTokens(%s): %v", tc.provider, err)
			}
			if got.InputTokens != 42 {
				t.Fatalf("CountTokens(%s) = %d, want 42", tc.provider, got.InputTokens)
			}
			if tracked.calls.Load() != 1 {
				t.Fatalf("CountTokens(%s) calls = %d, want 1", tc.provider, tracked.calls.Load())
			}
			tracked.assertUnmutated(t)
		})
	}
}

func TestConfigHTTPClientPrecedenceAndNilFallback(t *testing.T) {
	t.Run("ListModels", func(t *testing.T) {
		modelsClient := newTrackedHTTPClient(func(r *http.Request) (*http.Response, error) {
			return jsonHTTPResponse(r, http.StatusOK, `{"data":[{"id":"m-override"}]}`, nil), nil
		})
		sharedClient := newTrackedHTTPClient(func(r *http.Request) (*http.Response, error) {
			return jsonHTTPResponse(r, http.StatusOK, `{"data":[{"id":"m-shared"}]}`, nil), nil
		})
		defaultCalls := 0
		origDefault := httputil.DefaultClient
		httputil.DefaultClient = &http.Client{Transport: rootRoundTripFunc(func(r *http.Request) (*http.Response, error) {
			defaultCalls++
			return jsonHTTPResponse(r, http.StatusOK, `{"data":[{"id":"m-default"}]}`, nil), nil
		})}
		t.Cleanup(func() { httputil.DefaultClient = origDefault })

		// 1. ModelsHTTPClient > HTTPClient
		got, err := New(Config{
			OpenAIAPIKey:     "k",
			HTTPClient:       sharedClient.client,
			ModelsHTTPClient: modelsClient.client,
		}).ListModels(context.Background(), "openai")
		if err != nil || len(got) != 1 || got[0].ID != "m-override" {
			t.Fatalf("override result = %+v, %v", got, err)
		}
		if modelsClient.calls.Load() != 1 || sharedClient.calls.Load() != 0 || defaultCalls != 0 {
			t.Fatalf("calls: models=%d shared=%d default=%d", modelsClient.calls.Load(), sharedClient.calls.Load(), defaultCalls)
		}
		modelsClient.assertUnmutated(t)

		// 2. ModelsHTTPClient nil -> HTTPClient
		got, err = New(Config{
			OpenAIAPIKey: "k",
			HTTPClient:   sharedClient.client,
		}).ListModels(context.Background(), "openai")
		if err != nil || len(got) != 1 || got[0].ID != "m-shared" {
			t.Fatalf("fallback result = %+v, %v", got, err)
		}
		if sharedClient.calls.Load() != 1 || defaultCalls != 0 {
			t.Fatalf("calls: shared=%d default=%d", sharedClient.calls.Load(), defaultCalls)
		}
		sharedClient.assertUnmutated(t)

		// 3. Both nil -> default
		got, err = New(Config{OpenAIAPIKey: "k"}).ListModels(context.Background(), "openai")
		if err != nil || len(got) != 1 || got[0].ID != "m-default" || defaultCalls != 1 {
			t.Fatalf("default result = %+v, %v (calls=%d)", got, err, defaultCalls)
		}
	})

	t.Run("NativeEvaluate", func(t *testing.T) {
		providers := []struct {
			provider string
			model    string
			body     string
		}{
			{"typesafe", "jev-1.13.0", `{"model":"jev-1.13.0","answers":{"refund":{"type":"noul","noul":0.8}},"usage":{"input_tokens":10,"output_tokens":1}}`},
			{"openai", "gpt-6-luna", `{"model":"gpt-6-luna","answers":[{"name":"refund","type":"predicate","probability":0.8}],"usage":{"input_tokens":10,"output_tokens":1,"total_tokens":11}}`},
			{"gemini", "gemini-decision-2", `{"answers":{"refund":{"type":"noul","noul":0.8,"confidence":0.8}},"usage":{"total_input_tokens":10,"total_output_tokens":0,"total_tokens":10}}`},
		}
		for _, p := range providers {
			t.Run(p.provider, func(t *testing.T) {
				evalClient := newTrackedHTTPClient(func(r *http.Request) (*http.Response, error) {
					return jsonHTTPResponse(r, http.StatusOK, p.body, nil), nil
				})
				sharedClient := newTrackedHTTPClient(func(r *http.Request) (*http.Response, error) {
					return jsonHTTPResponse(r, http.StatusOK, p.body, nil), nil
				})
				defaultCalls := 0
				origDefault := httputil.DefaultClient
				httputil.DefaultClient = &http.Client{Transport: rootRoundTripFunc(func(r *http.Request) (*http.Response, error) {
					defaultCalls++
					return jsonHTTPResponse(r, http.StatusOK, p.body, nil), nil
				})}
				t.Cleanup(func() { httputil.DefaultClient = origDefault })

				baseCfg := Config{
					EvaluateProvider: p.provider,
					EvaluateModel:    p.model,
					TypeSafeAPIKey:   "ts-key",
					OpenAIAPIKey:     "oai-key",
					GeminiAPIKey:     "gem-key",
					Pricing:          &PricingCatalog{},
				}

				// 1. EvaluateHTTPClient > HTTPClient
				cfg1 := baseCfg
				cfg1.HTTPClient = sharedClient.client
				cfg1.EvaluateHTTPClient = evalClient.client
				if _, err := New(cfg1).Evaluate(context.Background(), evalRequest()); err != nil {
					t.Fatalf("override Evaluate(%s): %v", p.provider, err)
				}
				if evalClient.calls.Load() != 1 || sharedClient.calls.Load() != 0 || defaultCalls != 0 {
					t.Fatalf("calls: eval=%d shared=%d default=%d", evalClient.calls.Load(), sharedClient.calls.Load(), defaultCalls)
				}
				evalClient.assertUnmutated(t)

				// 2. EvaluateHTTPClient nil -> HTTPClient
				cfg2 := baseCfg
				cfg2.HTTPClient = sharedClient.client
				if _, err := New(cfg2).Evaluate(context.Background(), evalRequest()); err != nil {
					t.Fatalf("fallback Evaluate(%s): %v", p.provider, err)
				}
				if sharedClient.calls.Load() != 1 || defaultCalls != 0 {
					t.Fatalf("calls: shared=%d default=%d", sharedClient.calls.Load(), defaultCalls)
				}
				sharedClient.assertUnmutated(t)

				// 3. Both nil -> default
				if _, err := New(baseCfg).Evaluate(context.Background(), evalRequest()); err != nil {
					t.Fatalf("default Evaluate(%s): %v", p.provider, err)
				}
				if defaultCalls != 1 {
					t.Fatalf("default calls = %d, want 1", defaultCalls)
				}
			})
		}
	})

	t.Run("Subscriptions", func(t *testing.T) {
		sseResp := func(model string) string {
			data, _ := json.Marshal(map[string]any{
				"type": "response.completed", "sequence_number": 1, "response": rootResponse(model),
			})
			return fmt.Sprintf("data: %s\n\n", data)
		}
		providers := []struct {
			provider    string
			model       string
			contentType string
			body        string
		}{
			{"openai_codex", "gpt-5.4", "text/event-stream", sseResp("gpt-5.4")},
			{"xai_oauth", "grok-4.5", "text/event-stream", sseResp("grok-4.5")},
			{"claude_oauth", "claude-sonnet-4-6", "application/json", `{"model":"claude-sonnet-4-6","stop_reason":"end_turn","content":[{"type":"text","text":"ok"}],"usage":{"input_tokens":2,"output_tokens":1}}`},
		}

		for _, p := range providers {
			t.Run(p.provider, func(t *testing.T) {
				mkResp := func(r *http.Request) (*http.Response, error) {
					return jsonHTTPResponse(r, http.StatusOK, p.body, map[string]string{"Content-Type": p.contentType}), nil
				}
				subClient := newTrackedHTTPClient(mkResp)
				sharedClient := newTrackedHTTPClient(mkResp)

				var defaultCalls atomic.Int32
				origHttputil := httputil.DefaultClient
				origTransport := http.DefaultTransport
				defaultRT := rootRoundTripFunc(func(r *http.Request) (*http.Response, error) {
					defaultCalls.Add(1)
					return mkResp(r)
				})
				httputil.DefaultClient = &http.Client{Transport: defaultRT}
				http.DefaultTransport = defaultRT
				t.Cleanup(func() {
					httputil.DefaultClient = origHttputil
					http.DefaultTransport = origTransport
				})

				src := &rootCredentialSource{credential: subscription.Credential{AccessToken: "tok-1", AccountID: "acct-1"}}
				baseCfg := Config{
					Provider:           p.provider,
					OpenAIModel:        p.model,
					AnthropicModel:     p.model,
					CodexSubscription:  src,
					XAISubscription:    src,
					ClaudeSubscription: src,
					Pricing:            &PricingCatalog{},
				}
				msgs := chat.WithMessages(chat.System("rules"), chat.User("hello"))

				// 1. SubscriptionHTTPClient > HTTPClient
				cfg1 := baseCfg
				cfg1.HTTPClient = sharedClient.client
				cfg1.SubscriptionHTTPClient = subClient.client
				if _, err := New(cfg1).Chat(context.Background(), msgs); err != nil {
					t.Fatalf("override Chat(%s): %v", p.provider, err)
				}
				if subClient.calls.Load() != 1 || sharedClient.calls.Load() != 0 || defaultCalls.Load() != 0 {
					t.Fatalf("calls: sub=%d shared=%d default=%d", subClient.calls.Load(), sharedClient.calls.Load(), defaultCalls.Load())
				}
				subClient.assertUnmutated(t)

				// 2. SubscriptionHTTPClient nil -> HTTPClient
				cfg2 := baseCfg
				cfg2.HTTPClient = sharedClient.client
				if _, err := New(cfg2).Chat(context.Background(), msgs); err != nil {
					t.Fatalf("fallback Chat(%s): %v", p.provider, err)
				}
				if sharedClient.calls.Load() != 1 || defaultCalls.Load() != 0 {
					t.Fatalf("calls: shared=%d default=%d", sharedClient.calls.Load(), defaultCalls.Load())
				}
				sharedClient.assertUnmutated(t)

				// 3. Both nil -> default
				if _, err := New(baseCfg).Chat(context.Background(), msgs); err != nil {
					t.Fatalf("default Chat(%s): %v", p.provider, err)
				}
				if defaultCalls.Load() != 1 {
					t.Fatalf("default calls = %d, want 1", defaultCalls.Load())
				}
			})
		}
	})
}

func TestConfigHTTPClientRoutesAllFeatureClients(t *testing.T) {
	poisonDefaultHTTP(t)

	vecB64 := base64Float32Vector(0.25, -0.5)
	pngBytes := minimalPNGBytes()
	pngB64 := base64.StdEncoding.EncodeToString(pngBytes)
	wavBytes := minimalWAVBytes()

	t.Run("Embedding", func(t *testing.T) {
		cases := []struct {
			provider string
			model    string
			body     string
		}{
			{"openai", "text-embedding-3-small", fmt.Sprintf(`{"object":"list","model":"text-embedding-3-small","data":[{"object":"embedding","index":0,"embedding":%q}]}`, vecB64)},
			{"jina", "jina-embeddings-v3", fmt.Sprintf(`{"object":"list","model":"jina-embeddings-v3","data":[{"object":"embedding","index":0,"embedding":%q}]}`, vecB64)},
			{"gemini", "gemini-embedding-001", `{"embeddings":[{"values":[0.25,-0.5]}]}`},
			{"cloudflare", "@cf/baai/bge-base-en-v1.5", `{"success":true,"result":{"data":[[0.25,-0.5]]}}`},
		}
		for _, tc := range cases {
			t.Run(tc.provider, func(t *testing.T) {
				tracked := newTrackedHTTPClient(func(r *http.Request) (*http.Response, error) {
					return jsonHTTPResponse(r, http.StatusOK, tc.body, nil), nil
				})
				c := New(Config{
					HTTPClient:          tracked.client,
					OpenAIAPIKey:        "k",
					JinaAPIKey:          "k",
					GeminiAPIKey:        "k",
					CloudflareAccountID: "acct",
					CloudflareAPIToken:  "k",
				})
				res, err := c.Embedding(context.Background(), embedding.WithProvider(tc.provider), embedding.Embedding(tc.model, "hello"))
				if err != nil || len(res.Data) != 1 {
					t.Fatalf("Embedding(%s) = %+v, %v", tc.provider, res, err)
				}
				if tracked.calls.Load() != 1 {
					t.Fatalf("calls = %d, want 1", tracked.calls.Load())
				}
				tracked.assertUnmutated(t)
			})
		}
	})

	t.Run("ImageAndEditImage", func(t *testing.T) {
		// OpenAI Image + EditImage
		t.Run("openai", func(t *testing.T) {
			tracked := newTrackedHTTPClient(func(r *http.Request) (*http.Response, error) {
				return jsonHTTPResponse(r, http.StatusOK, fmt.Sprintf(`{"created":1,"data":[{"b64_json":%q}]}`, pngB64), nil), nil
			})
			c := New(Config{HTTPClient: tracked.client, OpenAIAPIKey: "k", Pricing: &PricingCatalog{}})
			if _, err := c.Image(context.Background(), image.Image("gpt-image-2", "cat")); err != nil {
				t.Fatalf("Image(openai): %v", err)
			}
			if _, err := c.EditImage(context.Background(), image.ImageEdit("gpt-image-2", "hat", image.InputImage{Filename: "a.png", MIMEType: "image/png", Data: pngBytes})); err != nil {
				t.Fatalf("EditImage(openai): %v", err)
			}
			if tracked.calls.Load() != 2 {
				t.Fatalf("calls = %d, want 2", tracked.calls.Load())
			}
			tracked.assertUnmutated(t)
		})

		// Gemini Imagen + NanoBanana (with fileUri download) + EditImage
		t.Run("gemini", func(t *testing.T) {
			tracked := newTrackedHTTPClient(func(r *http.Request) (*http.Response, error) {
				switch {
				case strings.HasSuffix(r.URL.Path, ":predict"):
					return jsonHTTPResponse(r, http.StatusOK, fmt.Sprintf(`{"predictions":[{"bytesBase64Encoded":%q,"mimeType":"image/png"}]}`, pngB64), nil), nil
				case r.URL.Host == "files.example":
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": {"image/png"}},
						Body:       io.NopCloser(bytes.NewReader(pngBytes)),
						Request:    r,
					}, nil
				default:
					return jsonHTTPResponse(r, http.StatusOK, `{"candidates":[{"content":{"parts":[{"fileData":{"mimeType":"image/png","fileUri":"https://files.example/generated.png"}}]}}]}`, nil), nil
				}
			})
			c := New(Config{HTTPClient: tracked.client, GeminiAPIKey: "k", Pricing: &PricingCatalog{}})
			if _, err := c.Image(context.Background(), image.Image("imagen-3.0-generate-002", "cat")); err != nil {
				t.Fatalf("Image(gemini imagen): %v", err)
			}
			if _, err := c.Image(context.Background(), image.Image("gemini-3.1-flash-image", "cat")); err != nil {
				t.Fatalf("Image(gemini nano banana): %v", err)
			}
			if _, err := c.EditImage(context.Background(), image.ImageEdit("gemini-3.1-flash-image", "hat", image.InputImage{Filename: "a.png", MIMEType: "image/png", Data: pngBytes})); err != nil {
				t.Fatalf("EditImage(gemini): %v", err)
			}
			// 1 (:predict) + 2 (:generateContent + fileUri download) + 2 (:generateContent + fileUri download) = 5
			if tracked.calls.Load() != 5 {
				t.Fatalf("calls = %d, want 5", tracked.calls.Load())
			}
			tracked.assertUnmutated(t)
		})

		// Cloudflare Image
		t.Run("cloudflare", func(t *testing.T) {
			tracked := newTrackedHTTPClient(func(r *http.Request) (*http.Response, error) {
				return jsonHTTPResponse(r, http.StatusOK, fmt.Sprintf(`{"success":true,"result":{"image":%q}}`, pngB64), nil), nil
			})
			c := New(Config{HTTPClient: tracked.client, CloudflareAccountID: "acct", CloudflareAPIToken: "k", Pricing: &PricingCatalog{}})
			if _, err := c.Image(context.Background(), image.Image("@cf/black-forest-labs/flux-1-schnell", "cat")); err != nil {
				t.Fatalf("Image(cloudflare): %v", err)
			}
			if tracked.calls.Load() != 1 {
				t.Fatalf("calls = %d, want 1", tracked.calls.Load())
			}
			tracked.assertUnmutated(t)
		})
	})

	t.Run("RerankAndClassify", func(t *testing.T) {
		tracked := newTrackedHTTPClient(func(r *http.Request) (*http.Response, error) {
			if strings.HasSuffix(r.URL.Path, "/v1/rerank") {
				return jsonHTTPResponse(r, http.StatusOK, `{"model":"jina-reranker-v2-base-multilingual","results":[{"index":0,"relevance_score":0.95}]}`, nil), nil
			}
			return jsonHTTPResponse(r, http.StatusOK, `{"data":[{"index":0,"prediction":"billing","score":0.9}]}`, nil), nil
		})
		c := New(Config{HTTPClient: tracked.client, JinaAPIKey: "k"})
		if _, err := c.Rerank(context.Background(), rerank.Rerank("jina-reranker-v2-base-multilingual", "q", rerank.Input{Text: "doc"})); err != nil {
			t.Fatalf("Rerank: %v", err)
		}
		if _, err := c.Classify(context.Background(), classify.Classify("jina-embeddings-v3", []string{"billing", "support"}, classify.Input{Text: "refund"})); err != nil {
			t.Fatalf("Classify: %v", err)
		}
		if tracked.calls.Load() != 2 {
			t.Fatalf("calls = %d, want 2", tracked.calls.Load())
		}
		tracked.assertUnmutated(t)
	})

	t.Run("AudioAndAudioTask", func(t *testing.T) {
		var doubaoPolls atomic.Int32
		tracked := newTrackedHTTPClient(func(r *http.Request) (*http.Response, error) {
			// Drain streaming multipart request bodies so io.Pipe writers exit cleanly.
			if r.Body != nil {
				_, _ = io.Copy(io.Discard, r.Body)
				_ = r.Body.Close()
			}
			switch {
			case strings.HasSuffix(r.URL.Path, "/audio/transcriptions"):
				return jsonHTTPResponse(r, http.StatusOK, `{"text":"hello openai"}`, nil), nil
			case strings.Contains(r.URL.Path, "/ai/run/@cf/openai/whisper"):
				return jsonHTTPResponse(r, http.StatusOK, `{"success":true,"result":{"text":"hello cf"}}`, nil), nil
			case strings.HasSuffix(r.URL.Path, "/recognize/flash"):
				return jsonHTTPResponse(r, http.StatusOK, `{"audio_info":{"duration":1000},"result":{"text":"hello doubao turbo"}}`, map[string]string{"X-Api-Status-Code": "20000000"}), nil
			case strings.HasSuffix(r.URL.Path, "/submit"):
				return jsonHTTPResponse(r, http.StatusOK, `{}`, map[string]string{"X-Api-Status-Code": "20000000"}), nil
			case strings.HasSuffix(r.URL.Path, "/query"):
				doubaoPolls.Add(1)
				return jsonHTTPResponse(r, http.StatusOK, `{"audio_info":{"duration":1000},"result":{"text":"hello doubao task"}}`, map[string]string{"X-Api-Status-Code": "20000000"}), nil
			case strings.HasSuffix(r.URL.Path, "/v1/speech_to_text"):
				return jsonHTTPResponse(r, http.StatusOK, `{"text":"hello minimax","duration":1.0,"base_resp":{"status_code":0}}`, nil), nil
			default:
				return nil, fmt.Errorf("unexpected path %s", r.URL.Path)
			}
		})

		c := New(Config{
			HTTPClient:          tracked.client,
			Pricing:             &PricingCatalog{},
			OpenAIAPIKey:        "k",
			CloudflareAccountID: "acct",
			CloudflareAPIToken:  "k",
			DoubaoSpeechAPIKey:  "k",
			MiniMaxAPIKey:       "k",
		})
		// Speed up Doubao Task polling in test.
		c.audioClient = audio.New(audio.Config{
			OpenAIAPIKey:             "k",
			OpenAIAPIBase:            DefaultOpenAIAPIBase,
			CloudflareAccountID:      "acct",
			CloudflareAPIToken:       "k",
			CloudflareAPIBase:        DefaultCloudflareAPIBase,
			DoubaoSpeechAPIKey:       "k",
			DoubaoSpeechPollInterval: time.Millisecond,
			MiniMaxAPIKey:            "k",
			HTTPClient:               tracked.client,
		})

		// OpenAI buffered + reader
		if res, err := c.Audio(context.Background(), audio.WithModel("whisper-1"), audio.WithAudioFile(wavBytes, "a.wav", "audio/wav")); err != nil || res.Text != "hello openai" {
			t.Fatalf("Audio(openai bytes) = %+v, %v", res, err)
		}
		if res, err := c.Audio(context.Background(), audio.WithModel("whisper-1"), audio.WithAudioReader(bytes.NewReader(wavBytes), "a.wav", "audio/wav")); err != nil || res.Text != "hello openai" {
			t.Fatalf("Audio(openai reader) = %+v, %v", res, err)
		}
		// Cloudflare
		if res, err := c.Audio(context.Background(), audio.Audio("@cf/openai/whisper", base64.StdEncoding.EncodeToString(wavBytes))); err != nil || res.Text != "hello cf" {
			t.Fatalf("Audio(cloudflare) = %+v, %v", res, err)
		}
		// Doubao Speech turbo
		if res, err := c.Audio(context.Background(), audio.WithProvider("doubao_speech"), audio.WithAudioFile(wavBytes, "a.wav", "audio/wav")); err != nil || res.Text != "hello doubao turbo" {
			t.Fatalf("Audio(doubao_speech) = %+v, %v", res, err)
		}
		// Doubao Speech AudioTask (submit + query)
		if res, err := c.AudioTask(context.Background(), audio.WithAudioURL("https://example.com/a.wav")); err != nil || res.Text != "hello doubao task" || doubaoPolls.Load() != 1 {
			t.Fatalf("AudioTask(doubao_speech) = %+v, %v (polls=%d)", res, err, doubaoPolls.Load())
		}
		// MiniMax buffered + reader + AudioTask
		if res, err := c.Audio(context.Background(), audio.WithProvider("minimax"), audio.WithAudioFile(wavBytes, "a.wav", "audio/wav")); err != nil || res.Text != "hello minimax" {
			t.Fatalf("Audio(minimax bytes) = %+v, %v", res, err)
		}
		if res, err := c.Audio(context.Background(), audio.WithProvider("minimax"), audio.WithAudioReader(bytes.NewReader(wavBytes), "a.wav", "audio/wav")); err != nil || res.Text != "hello minimax" {
			t.Fatalf("Audio(minimax reader) = %+v, %v", res, err)
		}
		if res, err := c.AudioTask(context.Background(), audio.WithProvider("minimax"), audio.WithAudioFile(wavBytes, "a.wav", "audio/wav")); err != nil || res.Text != "hello minimax" {
			t.Fatalf("AudioTask(minimax) = %+v, %v", res, err)
		}

		// Total calls: 2 (openai) + 1 (cf) + 1 (doubao flash) + 2 (doubao submit+query) + 3 (minimax) = 9
		if tracked.calls.Load() != 9 {
			t.Fatalf("calls = %d, want 9", tracked.calls.Load())
		}
		tracked.assertUnmutated(t)
	})

	t.Run("SpeechDoubaoAndMiniMax", func(t *testing.T) {
		doubaoStream := strings.Join([]string{
			`{"event":"ready","session_id":"s1"}`,
			fmt.Sprintf(`{"event":"audio","audio":%q}`, base64.StdEncoding.EncodeToString([]byte("db-mp3"))),
			`{"event":"final","is_final":true,"reason":"TTS_STREAM_FINAL_REASON_CLOSED"}`,
		}, "\n") + "\n"
		minimaxStream := fmt.Sprintf(
			`{"data":{"audio":%q,"status":1},"base_resp":{"status_code":0}}`+"\n"+
				`{"data":{"status":2},"extra_info":{"usage_characters":5,"audio_length":500},"base_resp":{"status_code":0}}`+"\n",
			hex.EncodeToString([]byte("mm-mp3")),
		)

		tracked := newTrackedHTTPClient(func(r *http.Request) (*http.Response, error) {
			switch {
			case strings.Contains(r.URL.Path, "/api/v3/text-to-speech/"):
				return jsonHTTPResponse(r, http.StatusOK, doubaoStream, nil), nil
			case strings.HasSuffix(r.URL.Path, "/v1/t2a_v2"):
				return jsonHTTPResponse(r, http.StatusOK, minimaxStream, nil), nil
			default:
				return nil, fmt.Errorf("unexpected speech path %s", r.URL.Path)
			}
		})

		c := New(Config{
			HTTPClient:         tracked.client,
			Pricing:            &PricingCatalog{},
			DoubaoSpeechAPIKey: "db-key",
			MiniMaxAPIKey:      "mm-key",
		})

		dbRes, err := c.Speech(context.Background(),
			audio.WithSpeechProvider("doubao_speech"),
			audio.WithSpeechVoice("voice_v3"),
			audio.WithSpeechInput("hello"),
		)
		if err != nil {
			t.Fatalf("Speech(doubao_speech): %v", err)
		}
		dbBytes, err := dbRes.Bytes()
		if err != nil || string(dbBytes) != "db-mp3" {
			t.Fatalf("doubao bytes = %q, %v", dbBytes, err)
		}

		mmRes, err := c.Speech(context.Background(),
			audio.WithSpeechProvider("minimax"),
			audio.WithSpeechVoice("English_expressive_narrator"),
			audio.WithSpeechInput("hello"),
		)
		if err != nil {
			t.Fatalf("Speech(minimax): %v", err)
		}
		mmBytes, err := mmRes.Bytes()
		if err != nil || string(mmBytes) != "mm-mp3" {
			t.Fatalf("minimax bytes = %q, %v", mmBytes, err)
		}

		if tracked.calls.Load() != 2 {
			t.Fatalf("calls = %d, want 2", tracked.calls.Load())
		}
		tracked.assertUnmutated(t)
	})
}

func TestClientSpeechRealtimeHTTP1UpgradeAlongsideHTTP2Chat(t *testing.T) {
	poisonDefaultHTTP(t)

	var chatProtos []int
	var wsProtos []int

	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/chat/completions":
			chatProtos = append(chatProtos, r.ProtoMajor)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"c1","object":"chat.completion","created":1,"model":"gpt-5.2","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"chat-ok"}}]}`))
		case "/v1/realtime":
			wsProtos = append(wsProtos, r.ProtoMajor)
			conn, err := websocket.Accept(w, r, nil)
			if err != nil {
				t.Errorf("websocket.Accept: %v", err)
				return
			}
			defer conn.CloseNow()
			ctx := r.Context()
			send := func(ev map[string]any) {
				b, _ := json.Marshal(ev)
				_ = conn.Write(ctx, websocket.MessageText, b)
			}
			recv := func() bool {
				_, _, err := conn.Read(ctx)
				return err == nil
			}
			send(map[string]any{"type": "session.created", "session": map[string]any{"model": "gpt-realtime-2.1-mini"}})
			_ = recv()
			send(map[string]any{"type": "session.updated"})
			_ = recv()
			_ = recv()
			send(map[string]any{"type": "response.output_audio.delta", "delta": base64.StdEncoding.EncodeToString([]byte("pcm-bytes"))})
			send(map[string]any{"type": "response.done", "response": map[string]any{"status": "completed"}})
			for recv() {
			}
		default:
			http.NotFound(w, r)
		}
	}))
	server.EnableHTTP2 = true
	server.StartTLS()
	defer server.Close()

	pool := x509.NewCertPool()
	pool.AddCert(server.Certificate())
	callerTLS := &tls.Config{
		RootCAs:    pool,
		NextProtos: []string{"h2", "http/1.1"},
	}
	callerTransport := &http.Transport{
		ForceAttemptHTTP2: true,
		TLSClientConfig:   callerTLS,
	}
	defer callerTransport.CloseIdleConnections()

	checkRedirect := func(*http.Request, []*http.Request) error { return nil }
	callerClient := &http.Client{
		Transport:     callerTransport,
		Timeout:       30 * time.Second,
		CheckRedirect: checkRedirect,
	}

	c := New(Config{
		Provider:      "openai",
		OpenAIAPIKey:  "test-key",
		OpenAIAPIBase: server.URL + "/v1",
		OpenAIModel:   "gpt-5.2",
		HTTPClient:    callerClient,
		Pricing:       &PricingCatalog{},
	})

	// 1. Chat before Speech -> HTTP/2
	res1, err := c.Chat(context.Background(), chat.WithMessages(chat.User("ping")))
	if err != nil || res1.Text != "chat-ok" {
		t.Fatalf("Chat before Speech = %+v, %v", res1, err)
	}

	// 2. Speech over Realtime WebSocket -> HTTP/1.1 101 Switching Protocols
	speechRes, err := c.Speech(context.Background(),
		audio.WithSpeechModel("gpt-realtime-2.1-mini"),
		audio.WithSpeechInput("hello"),
		audio.WithSpeechFormat(audio.SpeechFormatPCM),
	)
	if err != nil {
		t.Fatalf("Speech: %v", err)
	}
	pcm, err := speechRes.Bytes()
	if err != nil || string(pcm) != "pcm-bytes" {
		t.Fatalf("Speech bytes = %q, %v", pcm, err)
	}

	// 3. Chat after Speech -> still HTTP/2
	res2, err := c.Chat(context.Background(), chat.WithMessages(chat.User("pong")))
	if err != nil || res2.Text != "chat-ok" {
		t.Fatalf("Chat after Speech = %+v, %v", res2, err)
	}

	if !reflect.DeepEqual(chatProtos, []int{2, 2}) {
		t.Fatalf("chat ProtoMajor = %v, want [2 2]", chatProtos)
	}
	if !reflect.DeepEqual(wsProtos, []int{1}) {
		t.Fatalf("websocket ProtoMajor = %v, want [1]", wsProtos)
	}
	if callerClient.Transport != callerTransport || callerClient.Timeout != 30*time.Second ||
		reflect.ValueOf(callerClient.CheckRedirect).Pointer() != reflect.ValueOf(checkRedirect).Pointer() {
		t.Fatalf("caller HTTPClient struct was mutated")
	}
	if !callerTransport.ForceAttemptHTTP2 || callerTransport.TLSNextProto["h2"] == nil ||
		callerTransport.Protocols != nil || callerTransport.TLSClientConfig != callerTLS ||
		!reflect.DeepEqual(callerTLS.NextProtos, []string{"h2", "http/1.1"}) {
		t.Fatalf("caller Transport or TLSClientConfig was mutated: ForceAttemptHTTP2=%v TLSNextProto=%v Protocols=%v NextProtos=%v",
			callerTransport.ForceAttemptHTTP2, callerTransport.TLSNextProto, callerTransport.Protocols, callerTLS.NextProtos)
	}
}

func TestConfigMaxRetriesAcrossSDKProviders(t *testing.T) {
	poisonDefaultHTTP(t)

	routes := []struct {
		name     string
		provider string
		model    string
	}{
		{"openai", "openai", "gpt-5.2"},
		{"ark", "ark", "doubao-seed-2-1-lite-260915"},
		{"openai_resp", "openai_resp", "gpt-5.4"},
		{"azure", "azure", "dep-model"},
		{"codex_subscription", "openai_codex", "gpt-5.4"},
		{"xai_oauth", "xai_oauth", "grok-4.5"},
		{"bedrock", "bedrock", "anthropic.claude-sonnet-4-6"},
	}

	policies := []struct {
		name         string
		maxRetries   *int
		status       int
		wantAttempts int
	}{
		{"zero_on_429", intPtr(0), http.StatusTooManyRequests, 1},
		{"zero_on_500", intPtr(0), http.StatusInternalServerError, 1},
		{"negative_clamped_on_500", intPtr(-2), http.StatusInternalServerError, 1},
		{"positive_one_on_429", intPtr(1), http.StatusTooManyRequests, 2},
		{"nil_preserves_sdk_default_on_500", nil, http.StatusInternalServerError, 3},
	}

	for _, route := range routes {
		for _, pol := range policies {
			t.Run(route.name+"/"+pol.name, func(t *testing.T) {
				var attempts atomic.Int32
				httpClient := &http.Client{
					Transport: rootRoundTripFunc(func(r *http.Request) (*http.Response, error) {
						attempts.Add(1)
						if r.Body != nil {
							_, _ = io.Copy(io.Discard, r.Body)
							_ = r.Body.Close()
						}
						headers := map[string]string{
							"Retry-After-Ms": "1",
							"Retry-After":    "0",
						}
						if route.provider == "bedrock" {
							if pol.status == http.StatusTooManyRequests {
								headers["X-Amzn-ErrorType"] = "ThrottlingException"
							} else {
								headers["X-Amzn-ErrorType"] = "InternalServerException"
							}
						}
						return jsonHTTPResponse(r, pol.status, `{"error":{"message":"transient failure"},"message":"transient failure"}`, headers), nil
					}),
				}

				src := &rootCredentialSource{credential: subscription.Credential{AccessToken: "sub-tok", AccountID: "acct-1"}}
				var maxRetriesCopy *int
				if pol.maxRetries != nil {
					v := *pol.maxRetries
					maxRetriesCopy = &v
				}
				c := New(Config{
					Provider:            route.provider,
					HTTPClient:          httpClient,
					MaxRetries:          maxRetriesCopy,
					Pricing:             &PricingCatalog{},
					OpenAIAPIKey:        "oai-key",
					OpenAIModel:         route.model,
					AzureOpenAIAPIKey:   "az-key",
					AzureOpenAIEndpoint: "https://azure.example",
					AzureOpenAIModel:    route.model,
					CodexSubscription:   src,
					XAISubscription:     src,
					AwsKey:              "AKIAEXAMPLE",
					AwsSecret:           "secret",
					AwsRegion:           "us-east-1",
					AwsBedrockModelArn:  route.model,
				})
				if maxRetriesCopy != nil {
					// Mutating caller's int after New must not change client behaviour.
					*maxRetriesCopy = 5
				}

				_, err := c.Chat(context.Background(),
					chat.WithModel(route.model),
					chat.WithMessages(chat.System("rules"), chat.User("hello")),
				)
				if err == nil {
					t.Fatalf("expected error on HTTP %d", pol.status)
				}
				if got := int(attempts.Load()); got != pol.wantAttempts {
					t.Fatalf("attempts = %d, want %d (err=%v)", got, pol.wantAttempts, err)
				}
			})
		}
	}
}

func TestCountTokensMaxRetriesBehaviour(t *testing.T) {
	poisonDefaultHTTP(t)

	// openai_resp CountTokens stays pinned to WithMaxRetries(0) even when MaxRetries > 0 or nil.
	for _, mr := range []*int{nil, intPtr(0), intPtr(2)} {
		var attempts atomic.Int32
		httpClient := &http.Client{
			Transport: rootRoundTripFunc(func(r *http.Request) (*http.Response, error) {
				attempts.Add(1)
				return jsonHTTPResponse(r, http.StatusInternalServerError, `{"error":{"message":"boom"}}`, map[string]string{"Retry-After-Ms": "1"}), nil
			}),
		}
		c := New(Config{
			Provider:     "openai_resp",
			OpenAIAPIKey: "k",
			OpenAIModel:  "gpt-6-sol",
			HTTPClient:   httpClient,
			MaxRetries:   mr,
		})
		if _, err := c.CountTokens(context.Background(), chat.WithMessages(chat.User("hi"))); err == nil {
			t.Fatal("expected CountTokens error")
		}
		if got := attempts.Load(); got != 1 {
			t.Fatalf("openai_resp CountTokens attempts = %d, want 1 (MaxRetries=%v)", got, mr)
		}
	}

	// bedrock CountTokens honours MaxRetries=0 (single attempt) and MaxRetries=1 (2 attempts).
	for _, tc := range []struct {
		maxRetries   *int
		wantAttempts int32
	}{
		{intPtr(0), 1},
		{intPtr(1), 2},
	} {
		var attempts atomic.Int32
		httpClient := &http.Client{
			Transport: rootRoundTripFunc(func(r *http.Request) (*http.Response, error) {
				attempts.Add(1)
				return jsonHTTPResponse(r, http.StatusInternalServerError, `{"message":"boom"}`, map[string]string{"X-Amzn-ErrorType": "InternalServerException"}), nil
			}),
		}
		c := New(Config{
			Provider:           "bedrock",
			AwsKey:             "AKIAEXAMPLE",
			AwsSecret:          "secret",
			AwsRegion:          "us-east-1",
			AwsBedrockModelArn: "anthropic.claude-sonnet-5-5",
			HTTPClient:         httpClient,
			MaxRetries:         tc.maxRetries,
		})
		if _, err := c.CountTokens(context.Background(), chat.WithMessages(chat.User("hi"))); err == nil {
			t.Fatal("expected bedrock CountTokens error")
		}
		if got := attempts.Load(); got != tc.wantAttempts {
			t.Fatalf("bedrock CountTokens attempts = %d, want %d", got, tc.wantAttempts)
		}
	}
}

type refreshingCredentialSource struct {
	initial   subscription.Credential
	refreshed subscription.Credential
	refreshes int
}

func (s *refreshingCredentialSource) Credential(context.Context) (subscription.Credential, error) {
	return s.initial, nil
}

func (s *refreshingCredentialSource) RefreshRejected(_ context.Context, rejected string) (subscription.Credential, error) {
	s.refreshes++
	if rejected != s.initial.AccessToken {
		return subscription.Credential{}, fmt.Errorf("unexpected rejected token %q", rejected)
	}
	return s.refreshed, nil
}

func TestSubscriptionOAuth401RefreshRunsOnceEvenWithMaxRetriesZero(t *testing.T) {
	poisonDefaultHTTP(t)

	sseResp := func(model string) string {
		data, _ := json.Marshal(map[string]any{
			"type": "response.completed", "sequence_number": 1, "response": rootResponse(model),
		})
		return fmt.Sprintf("data: %s\n\n", data)
	}

	cases := []struct {
		provider    string
		model       string
		contentType string
		okBody      string
	}{
		{"openai_codex", "gpt-5.4", "text/event-stream", sseResp("gpt-5.4")},
		{"xai_oauth", "grok-4.5", "text/event-stream", sseResp("grok-4.5")},
		{"claude_oauth", "claude-sonnet-4-6", "application/json", `{"model":"claude-sonnet-4-6","stop_reason":"end_turn","content":[{"type":"text","text":"ok"}],"usage":{"input_tokens":2,"output_tokens":1}}`},
	}

	for _, tc := range cases {
		t.Run(tc.provider, func(t *testing.T) {
			src := &refreshingCredentialSource{
				initial:   subscription.Credential{AccessToken: "expired-tok", AccountID: "acct-1"},
				refreshed: subscription.Credential{AccessToken: "fresh-tok", AccountID: "acct-1"},
			}
			var attempts atomic.Int32
			httpClient := &http.Client{
				Transport: rootRoundTripFunc(func(r *http.Request) (*http.Response, error) {
					n := attempts.Add(1)
					auth := r.Header.Get("Authorization")
					if n == 1 {
						if auth != "Bearer expired-tok" {
							t.Errorf("attempt 1 Authorization = %q, want Bearer expired-tok", auth)
						}
						return jsonHTTPResponse(r, http.StatusUnauthorized, `{"error":{"message":"expired"}}`, nil), nil
					}
					if auth != "Bearer fresh-tok" {
						t.Errorf("attempt %d Authorization = %q, want Bearer fresh-tok", n, auth)
					}
					return jsonHTTPResponse(r, http.StatusOK, tc.okBody, map[string]string{"Content-Type": tc.contentType}), nil
				}),
			}

			c := New(Config{
				Provider:           tc.provider,
				OpenAIModel:        tc.model,
				AnthropicModel:     tc.model,
				CodexSubscription:  src,
				XAISubscription:    src,
				ClaudeSubscription: src,
				HTTPClient:         httpClient,
				MaxRetries:         intPtr(0),
				Pricing:            &PricingCatalog{},
			})

			res, err := c.Chat(context.Background(), chat.WithMessages(chat.System("rules"), chat.User("hello")))
			if err != nil {
				t.Fatalf("Chat(%s) after 401 refresh: %v", tc.provider, err)
			}
			if res.Text != "ok" {
				t.Fatalf("Chat(%s) text = %q, want ok", tc.provider, res.Text)
			}
			if attempts.Load() != 2 || src.refreshes != 1 {
				t.Fatalf("attempts=%d refreshes=%d, want attempts=2 refreshes=1", attempts.Load(), src.refreshes)
			}
		})
	}
}
