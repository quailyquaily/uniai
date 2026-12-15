package uniai

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/quailyquaily/uniai/chat"
	"github.com/quailyquaily/uniai/evaluate"
	"github.com/quailyquaily/uniai/jsonmap"
)

func TestConfigMiniMaxDefaultsAndResolution(t *testing.T) {
	if DefaultMiniMaxAPIBase != "https://api.minimax.io/anthropic" {
		t.Fatalf("DefaultMiniMaxAPIBase = %q, want https://api.minimax.io/anthropic", DefaultMiniMaxAPIBase)
	}
	client := New(Config{
		Provider:     "minimax",
		MiniMaxModel: "MiniMax-M4",
	})
	cfg := client.GetConfig()
	if cfg.Provider != "minimax" || cfg.APIBase != DefaultMiniMaxAPIBase || cfg.Model != "MiniMax-M4" {
		t.Fatalf("GetConfig() = %#v", cfg)
	}

	custom := New(Config{
		Provider:       "minimax",
		MiniMaxAPIBase: "https://api.minimaxi.com/anthropic",
		MiniMaxModel:   "MiniMax-M3.1-Flash",
	}).GetConfig()
	if custom.APIBase != "https://api.minimaxi.com/anthropic" || custom.Model != "MiniMax-M3.1-Flash" {
		t.Fatalf("custom GetConfig() = %#v", custom)
	}

	cases := []struct {
		in, want string
	}{
		{"", "https://api.minimax.io/anthropic/v1"},
		{"   ", "https://api.minimax.io/anthropic/v1"},
		// Custom proxy bases (bare host keeps /anthropic/v1 per spec; paths are never stripped).
		{"https://proxy.example", "https://proxy.example/anthropic/v1"},
		{"https://proxy.example/", "https://proxy.example/anthropic/v1"},
		{"https://proxy.example/anthropic", "https://proxy.example/anthropic/v1"},
		{"https://proxy.example/anthropic/", "https://proxy.example/anthropic/v1"},
		{"https://proxy.example/anthropic/v1", "https://proxy.example/anthropic/v1"},
		{"https://proxy.example/custom", "https://proxy.example/custom/v1"},
		{"https://proxy.example/custom/anthropic", "https://proxy.example/custom/anthropic/v1"},
		{"https://proxy.example/custom/anthropic/", "https://proxy.example/custom/anthropic/v1"},
		{"https://proxy.example/custom/v1", "https://proxy.example/custom/v1"},
		{"https://proxy.example/v1", "https://proxy.example/v1"},
		{"https://proxy.example/v1/", "https://proxy.example/v1"},
		// Official host with port, case, trailing dot, and mixed-case paths.
		{"https://API.MINIMAX.CN:443/v1/", "https://API.MINIMAX.CN:443/anthropic/v1"},
		{"https://API.MINIMAX.CN:443/ANTHROPIC/V1/", "https://API.MINIMAX.CN:443/anthropic/v1"},
		{"https://api.minimax.io./v1", "https://api.minimax.io./anthropic/v1"},
		{"https://api.minimax.io./ANTHROPIC/V1", "https://api.minimax.io./anthropic/v1"},
	}
	for _, host := range []string{"api.minimax.io", "api.minimaxi.com", "api.minimax.cn"} {
		want := "https://" + host + "/anthropic/v1"
		for _, suffix := range []string{
			"", "/",
			"/anthropic", "/anthropic/",
			"/ANTHROPIC", "/Anthropic/",
			"/anthropic/v1", "/anthropic/v1/",
			"/ANTHROPIC/V1", "/Anthropic/v1/", "/anthropic/V1",
			"/v1", "/v1/",
			"/V1", "/V1/",
		} {
			cases = append(cases, struct{ in, want string }{
				in:   "https://" + host + suffix,
				want: want,
			})
		}
	}
	for _, tt := range cases {
		if got := resolveMiniMaxAPIBase(tt.in); got != tt.want {
			t.Errorf("resolveMiniMaxAPIBase(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestClientChatRoutesMiniMaxToAnthropicCompatible(t *testing.T) {
	for _, tt := range []struct {
		name       string
		baseSuffix string
		wantPath   string
		reqModel   string
		cfgModel   string
		wantModel  string
	}{
		{
			name:       "bare host base",
			baseSuffix: "",
			wantPath:   "/anthropic/v1/messages",
			reqModel:   "MiniMax-M4",
			cfgModel:   "MiniMax-M3.1-Flash",
			wantModel:  "MiniMax-M4",
		},
		{
			name:       "base without v1 and explicit model",
			baseSuffix: "/anthropic",
			wantPath:   "/anthropic/v1/messages",
			reqModel:   "MiniMax-M4",
			cfgModel:   "MiniMax-M3.1-Flash",
			wantModel:  "MiniMax-M4",
		},
		{
			name:       "base with v1 and default model fallback",
			baseSuffix: "/anthropic/v1",
			wantPath:   "/anthropic/v1/messages",
			reqModel:   "",
			cfgModel:   "MiniMax-M4-Highspeed",
			wantModel:  "MiniMax-M4-Highspeed",
		},
		{
			name:       "custom proxy path ending in /anthropic",
			baseSuffix: "/custom/anthropic",
			wantPath:   "/custom/anthropic/v1/messages",
			reqModel:   "MiniMax-M4",
			cfgModel:   "MiniMax-M3.1-Flash",
			wantModel:  "MiniMax-M4",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != tt.wantPath {
					t.Errorf("request = %s %s, want POST %s", r.Method, r.URL.Path, tt.wantPath)
				}
				if got := r.Header.Get("x-api-key"); got != "minimax-secret" {
					t.Errorf("x-api-key = %q, want minimax-secret", got)
				}
				if got := r.Header.Get("anthropic-version"); got != "2023-06-01" {
					t.Errorf("anthropic-version = %q, want 2023-06-01", got)
				}
				if got := r.Header.Get("X-Custom"); got != "ok" {
					t.Errorf("X-Custom = %q, want ok", got)
				}
				var payload map[string]any
				if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
					t.Errorf("decode request: %v", err)
				}
				if payload["model"] != tt.wantModel {
					t.Errorf("model = %v, want %q", payload["model"], tt.wantModel)
				}

				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"id":          "msg_minimax_1",
					"model":       tt.wantModel,
					"stop_reason": "end_turn",
					"content": []map[string]any{
						{"type": "thinking", "thinking": "step by step"},
						{"type": "text", "text": "hello from minimax"},
					},
					"usage": map[string]any{
						"input_tokens":            800,
						"cache_read_input_tokens": 200,
						"output_tokens":           300,
					},
				})
			}))
			defer server.Close()

			client := New(Config{
				MiniMaxAPIKey:  "minimax-secret",
				MiniMaxAPIBase: server.URL + tt.baseSuffix,
				MiniMaxModel:   tt.cfgModel,
				ChatHeaders:    map[string]string{"X-Custom": "ok"},
			})

			opts := []ChatOption{
				chat.WithProvider("minimax"),
				chat.WithInferenceProvider("minimax"),
				chat.WithMessages(chat.User("hi")),
				chat.WithReasoningDetails(),
			}
			if tt.reqModel != "" {
				opts = append(opts, chat.WithModel(tt.reqModel))
			}

			resp, err := client.Chat(context.Background(), opts...)
			if err != nil {
				t.Fatalf("Chat: %v", err)
			}
			if resp.Text != "hello from minimax" {
				t.Fatalf("Text = %q, want hello from minimax", resp.Text)
			}
			if resp.Reasoning == nil || len(resp.Reasoning.Blocks) != 1 || resp.Reasoning.Blocks[0].Text != "step by step" {
				t.Fatalf("unexpected reasoning: %#v", resp.Reasoning)
			}
			// Anthropic usage normalization adds cache reads into InputTokens: 800 + 200 = 1000.
			if resp.Usage.InputTokens != 1000 || resp.Usage.Cache.CachedInputTokens != 200 || resp.Usage.OutputTokens != 300 {
				t.Fatalf("unexpected usage: %#v", resp.Usage)
			}
			if resp.Usage.Cost == nil {
				t.Fatalf("expected priced Usage.Cost for %q", tt.wantModel)
			}
		})
	}
}

func TestClientChatMiniMaxDropsReasoningDisableFlags(t *testing.T) {
	for _, model := range []string{"MiniMax-M4", "MiniMax-M4-Highspeed", "MiniMax-M3.1-Flash"} {
		for _, tc := range []struct {
			name string
			opts []ChatOption
		}{
			{
				name: "effort_none",
				opts: []ChatOption{chat.WithReasoningEffort(chat.ReasoningEffortNone)},
			},
			{
				name: "thinking_type_disabled",
				opts: []ChatOption{chat.WithAnthropicOptions(jsonmap.JSONMap{"thinking_type": "disabled"})},
			},
			{
				name: "both_disable_flags",
				opts: []ChatOption{
					chat.WithReasoningEffort(chat.ReasoningEffortNone),
					chat.WithAnthropicOptions(jsonmap.JSONMap{"thinking_type": "disabled"}),
				},
			},
		} {
			t.Run(model+"/"+tc.name, func(t *testing.T) {
				var rawBody string
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					data, err := io.ReadAll(r.Body)
					if err != nil {
						t.Errorf("read body: %v", err)
					}
					rawBody = string(data)
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{"id":"msg_1","model":"` + model + `","stop_reason":"end_turn","content":[{"type":"text","text":"ok"}],"usage":{"input_tokens":10,"output_tokens":5}}`))
				}))
				defer server.Close()

				client := New(Config{
					Provider:       "minimax",
					MiniMaxAPIKey:  "minimax-secret",
					MiniMaxAPIBase: server.URL + "/anthropic",
					MiniMaxModel:   model,
				})
				reqOpts := append([]ChatOption{chat.WithMessages(chat.User("hello"))}, tc.opts...)
				resp, err := client.Chat(context.Background(), reqOpts...)
				if err != nil {
					t.Fatalf("Chat: %v", err)
				}
				if resp.Text != "ok" {
					t.Fatalf("Text = %q, want ok", resp.Text)
				}
				var payload map[string]any
				if err := json.Unmarshal([]byte(rawBody), &payload); err != nil {
					t.Fatalf("unmarshal payload: %v", err)
				}
				if _, exists := payload["thinking"]; exists {
					t.Fatalf("thinking must not be serialized for disabled request on %s, got %s", model, rawBody)
				}
				if _, exists := payload["output_config"]; exists {
					t.Fatalf("output_config must not be serialized for disabled request on %s, got %s", model, rawBody)
				}
			})
		}
	}
}

func TestClientChatMiniMaxValidationAndStreaming(t *testing.T) {
	// Missing API key fails locally before any network request.
	if _, err := New(Config{Provider: "minimax", MiniMaxModel: "MiniMax-M4"}).Chat(context.Background(), chat.WithMessages(chat.User("hi"))); err == nil || !strings.Contains(err.Error(), "minimax api key") {
		t.Fatalf("expected missing api key error, got %v", err)
	}
	// Missing model (both request and Config.MiniMaxModel empty) fails locally.
	if _, err := New(Config{Provider: "minimax", MiniMaxAPIKey: "k"}).Chat(context.Background(), chat.WithMessages(chat.User("hi"))); err == nil || !strings.Contains(err.Error(), "model is required") {
		t.Fatalf("expected missing model error, got %v", err)
	}

	// Streaming path with default model fallback and cost annotation on done event.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/anthropic/v1/messages" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, ev := range []string{
			"event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_s1\",\"model\":\"MiniMax-M4\",\"usage\":{\"input_tokens\":800,\"cache_read_input_tokens\":200}}}\n\n",
			"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"thinking\",\"thinking\":\"\"}}\n\n",
			"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"thinking_delta\",\"thinking\":\"plan\"}}\n\n",
			"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n",
			"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":1,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n",
			"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":1,\"delta\":{\"type\":\"text_delta\",\"text\":\"done\"}}\n\n",
			"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":1}\n\n",
			"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":300}}\n\n",
			"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n",
		} {
			_, _ = io.WriteString(w, ev)
		}
	}))
	defer server.Close()

	client := New(Config{
		Provider:       "minimax",
		MiniMaxAPIKey:  "k",
		MiniMaxAPIBase: server.URL + "/anthropic",
		MiniMaxModel:   "MiniMax-M4",
	})
	var doneCost *UsageCost
	var gotThinking string
	resp, err := client.Chat(context.Background(),
		chat.WithMessages(chat.User("hi")),
		chat.WithReasoningDetails(),
		chat.WithOnStream(func(ev StreamEvent) error {
			if ev.ReasoningDelta != nil {
				gotThinking += ev.ReasoningDelta.Delta
			}
			if ev.Done && ev.Usage != nil {
				doneCost = ev.Usage.Cost
			}
			return nil
		}),
	)
	if err != nil {
		t.Fatalf("stream Chat: %v", err)
	}
	if resp.Text != "done" || gotThinking != "plan" {
		t.Fatalf("text=%q thinking=%q", resp.Text, gotThinking)
	}
	if doneCost == nil || resp.Usage.Cost == nil {
		t.Fatalf("expected stream done and result cost: done=%v result=%v", doneCost, resp.Usage.Cost)
	}
	wantTotal := (800*0.80 + 200*0.05 + 300*3.10) / 1_000_000
	assertNearlyEqual(t, doneCost.Total, wantTotal)
}

func TestEvaluateEmulationSupportsMiniMax(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/anthropic/v1/messages" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"id":"msg_eval_1",
			"model":"MiniMax-M3.1-Flash",
			"stop_reason":"end_turn",
			"content":[{"type":"text","text":"{\"refund\":true}"}],
			"usage":{"input_tokens":100,"output_tokens":20}
		}`))
	}))
	defer server.Close()

	client := New(Config{
		MiniMaxAPIKey:  "k",
		MiniMaxAPIBase: server.URL + "/anthropic",
	})
	res, err := client.Evaluate(context.Background(), evaluate.Request{
		Provider:      "minimax",
		Model:         "MiniMax-M3.1-Flash",
		EmulationMode: evaluate.EmulationForce,
		State:         "Please refund my order.",
		Questions: map[string]evaluate.Question{
			"refund": {Kind: evaluate.Boolean, Instructions: "Is a refund requested?"},
		},
	})
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	ans, ok := res.Answers["refund"]
	if !ok || ans.BooleanValue == nil || !*ans.BooleanValue {
		t.Fatalf("unexpected evaluate answer: %#v", res.Answers)
	}
}

func TestMiniMaxPricingCacheWriteUnpriced(t *testing.T) {
	catalog := DefaultPricingCatalog()
	// No cache-write rate is published for MiniMax-M4, M4-Highspeed, or M3.1-Flash,
	// so responses reporting cache-creation tokens must stay unpriced unless overridden.
	for _, model := range []string{"MiniMax-M4", "MiniMax-M4-Highspeed", "MiniMax-M3.1-Flash"} {
		if cost, ok := catalog.EstimateChatCostWithInferenceProvider("minimax", model, Usage{
			InputTokens:  1000,
			OutputTokens: 100,
			TotalTokens:  1100,
			Cache:        UsageCache{CacheCreationInputTokens: 200},
		}); ok || cost != nil {
			t.Errorf("%s: expected unpriced when cache creation tokens present, got %#v", model, cost)
		}
	}
}

func TestMiniMaxSpeechBaseKeepsItsOwnHost(t *testing.T) {
	// FT6's chat base defaults to …/anthropic; TTS and ASR live on the root
	// host. The field the audio client reads must stay exactly as the user
	// set it, so an unset base falls back to DefaultMiniMaxSpeechAPIBase
	// instead of inheriting the chat default.
	c := New(Config{Provider: "minimax", MiniMaxAPIKey: "mm-key", MiniMaxModel: "MiniMax-M4"})
	if c.cfg.MiniMaxAPIBase != "" {
		t.Fatalf("cfg.MiniMaxAPIBase = %q, want empty so speech uses its own default host", c.cfg.MiniMaxAPIBase)
	}
	if got := c.GetConfig().APIBase; got != DefaultMiniMaxAPIBase {
		t.Fatalf("GetConfig().APIBase = %q, want %q", got, DefaultMiniMaxAPIBase)
	}
	custom := New(Config{MiniMaxAPIKey: "k", MiniMaxAPIBase: "https://api.minimaxi.com/anthropic"})
	if custom.cfg.MiniMaxAPIBase != "https://api.minimaxi.com/anthropic" {
		t.Fatalf("custom base = %q, want it passed through unchanged", custom.cfg.MiniMaxAPIBase)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestListModelsMiniMaxBaseNormalization(t *testing.T) {
	type tc struct {
		base    string
		wantURL string
	}
	cases := []tc{
		{"https://proxy.example", "https://proxy.example/anthropic/v1/models"},
		{"https://proxy.example/custom/anthropic", "https://proxy.example/custom/anthropic/v1/models"},
		{"https://proxy.example/v1", "https://proxy.example/v1/models"},
	}
	for _, host := range []string{"api.minimax.io", "api.minimaxi.com", "api.minimax.cn"} {
		wantURL := "https://" + host + "/anthropic/v1/models"
		for _, suffix := range []string{
			"", "/",
			"/anthropic", "/ANTHROPIC", "/Anthropic/",
			"/anthropic/v1", "/ANTHROPIC/V1", "/Anthropic/v1/",
			"/v1", "/V1", "/V1/",
		} {
			cases = append(cases, tc{base: "https://" + host + suffix, wantURL: wantURL})
		}
	}

	for _, c := range cases {
		var gotURL string
		client := New(Config{
			MiniMaxAPIKey:  "mm-secret",
			MiniMaxAPIBase: c.base,
			ModelsHTTPClient: &http.Client{
				Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
					gotURL = req.URL.Scheme + "://" + req.URL.Host + req.URL.Path
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(strings.NewReader(`{"data":[{"id":"MiniMax-M4","display_name":"MiniMax-M4"}],"has_more":false}`)),
					}, nil
				}),
			},
		})
		models, err := client.ListModels(context.Background(), "minimax")
		if err != nil {
			t.Fatalf("ListModels(%q): %v", c.base, err)
		}
		if gotURL != c.wantURL {
			t.Errorf("ListModels(%q) requested %q, want %q", c.base, gotURL, c.wantURL)
		}
		if len(models) != 1 || models[0].ID != "MiniMax-M4" {
			t.Errorf("ListModels(%q) = %+v", c.base, models)
		}
	}
}
