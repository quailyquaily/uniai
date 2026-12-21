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

	"github.com/quailyquaily/uniai/evaluate"
)

const evalGeminiResponse = `{"answers":{"refund":{"type":"noul","noul":0.94,"confidence":0.94}},"usage":{"total_input_tokens":100,"input_tokens_by_modality":[{"modality":"text","tokens":100}],"total_output_tokens":0,"total_tokens":100}}`

func TestEvaluateGeminiDecisionsRoutingAndCost(t *testing.T) {
	for _, model := range []string{"gemini-decision-1", "gemini-decision-2"} {
		for _, mode := range []evaluate.EmulationMode{"", evaluate.EmulationOff, evaluate.EmulationFallback} {
			for _, blocked := range []bool{false, true} {
				calls := 0
				payload := evalGeminiResponse
				if blocked {
					payload = strings.Replace(payload, `"answers":{"refund":{"type":"noul","noul":0.94,"confidence":0.94}}`, `"answers":{},"prompt_feedback":{"block_reason":"safety"}`, 1)
				}
				// Chat defaults, the OpenAI key and Evaluate emulation defaults must not leak into the native call.
				c := New(Config{Provider: "openai", OpenAIModel: "wrong-chat-model", OpenAIAPIKey: "openai-key", GeminiModel: "gemini-chat-model", GeminiAPIKey: "gemini-key", GeminiAPIBase: "https://example.test/v1beta", ChatHeaders: map[string]string{"X-Chat": "1"}, EvaluateProvider: "gemini", EvaluateModel: "gemini-chat-model", EvaluateEmulationOptions: &evaluate.EmulationOptions{MaxTokens: evalPtr(64)}, EvaluateHTTPClient: &http.Client{Transport: evalTransport(func(r *http.Request) (*http.Response, error) {
					calls++
					if r.Method != "POST" || r.URL.String() != "https://example.test/v1beta/decisions" || r.Header.Get("x-goog-api-key") != "gemini-key" || r.Header.Get("Authorization") != "" || r.Header.Get("X-Chat") != "" {
						t.Fatalf("wrong target: %s %s %v", r.Method, r.URL, r.Header)
					}
					data, err := io.ReadAll(r.Body)
					if err != nil {
						t.Fatal(err)
					}
					if want := `{"model":"` + model + `","input":"{\"text\":\"refund\"}","questions":{"refund":{"type":"noul","instructions":"Refund requested?"}}}`; string(data) != want {
						t.Fatalf("body %s", data)
					}
					return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(payload))}, nil
				})}})
				req := evalRequest()
				req.Model = model
				req.EmulationMode = mode
				before, _ := json.Marshal(req)
				out, err := c.Evaluate(context.Background(), req)
				if blocked {
					if !errors.Is(err, evaluate.ErrInvalidResponse) || out == nil || out.Answers != nil {
						t.Fatalf("out=%+v err=%v", out, err)
					}
				} else if err != nil || out == nil || *out.Answers["refund"].ProbabilityTrue != 0.94 || string(out.ProviderMetadata["gemini"]) != `{"answers":{"refund":{"confidence":0.94}}}` {
					t.Fatalf("out=%+v err=%v", out, err)
				}
				if calls != 1 || out.Emulated || out.Provider != "gemini" || out.Model != model || *out.Usage.TotalTokens != 100 || out.Usage.Cost == nil || out.Usage.Cost.Total != 0.00001 || out.Usage.Cost.Input != 0.00001 || out.Usage.Cost.Output != 0 {
					t.Fatalf("out=%+v usage=%+v calls=%d", out, out.Usage, calls)
				}
				if after, _ := json.Marshal(req); string(before) != string(after) {
					t.Fatal("request mutated")
				}
			}
		}
	}
}

func TestEvaluateGeminiDecisionsForceEmulationFails(t *testing.T) {
	for _, model := range []string{"gemini-decision-1", "gemini-decision-2"} {
		c := New(Config{GeminiAPIKey: "gemini-key", EvaluateProvider: "gemini", EvaluateModel: model, EvaluateEmulationMode: evaluate.EmulationForce, EvaluateHTTPClient: &http.Client{Transport: evalTransport(func(*http.Request) (*http.Response, error) {
			t.Fatal("request sent")
			return nil, nil
		})}})
		out, err := c.Evaluate(context.Background(), evalRequest())
		if out != nil || !errors.Is(err, evaluate.ErrUnsupported) || !strings.Contains(err.Error(), model) || !strings.Contains(err.Error(), "Decisions") {
			t.Fatalf("%s: out=%v err=%v", model, out, err)
		}
	}
}

func TestEvaluateGeminiDecisionsFailuresDoNotFallback(t *testing.T) {
	for _, status := range []int{400, 401, 429, 500, 200} {
		calls := 0
		c := New(Config{GeminiAPIKey: "key", GeminiAPIBase: "https://example.test", EvaluateProvider: "gemini", EvaluateModel: "gemini-decision-1", EvaluateEmulationMode: evaluate.EmulationFallback, EvaluateHTTPClient: &http.Client{Transport: evalTransport(func(*http.Request) (*http.Response, error) {
			calls++
			return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
		})}})
		out, err := c.Evaluate(context.Background(), evalRequest())
		if out != nil || err == nil || calls != 1 {
			t.Fatalf("out=%v err=%v calls=%d", out, err, calls)
		}
		var apiErr *evaluate.APIError
		if status != 200 && (!errors.As(err, &apiErr) || apiErr.Provider != "gemini" || apiErr.StatusCode != status) {
			t.Fatalf("%d: %v", status, err)
		}
	}
	// The Decisions path uses only the Gemini key; it never borrows the OpenAI key.
	c := New(Config{OpenAIAPIKey: "openai-key", EvaluateProvider: "gemini", EvaluateModel: "gemini-decision-1"})
	if out, err := c.Evaluate(context.Background(), evalRequest()); out != nil || !errors.Is(err, evaluate.ErrInvalidRequest) {
		t.Fatalf("out=%v err=%v", out, err)
	}
}

// Any Gemini model that is not a documented Decisions model keeps the Chat
// emulation path, or is unsupported when emulation is off.
func TestEvaluateGeminiChatModelsUnchanged(t *testing.T) {
	for _, model := range []string{"gemini-4-flash", "gemini-helium", "models/gemini-decision-1", "models/gemini-decision-2", "gemini-decision-1-preview", "gemini-decision-3"} {
		var paths []string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			paths = append(paths, r.URL.Path)
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"candidates":[{"content":{"role":"model","parts":[{"text":"{\"refund\":true}"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":5,"totalTokenCount":15}}`)
		}))
		c := New(Config{GeminiAPIKey: "gemini-key", GeminiAPIBase: server.URL, EvaluateProvider: "gemini", EvaluateModel: model, EvaluateHTTPClient: &http.Client{Transport: evalTransport(func(*http.Request) (*http.Response, error) {
			t.Fatal("native Evaluate client used for a Chat model")
			return nil, nil
		})}})
		req := evalRequest()
		if out, err := c.Evaluate(context.Background(), req); out != nil || !errors.Is(err, evaluate.ErrUnsupported) || len(paths) != 0 {
			t.Fatalf("%s off: out=%v err=%v paths=%v", model, out, err, paths)
		}
		for _, mode := range []evaluate.EmulationMode{evaluate.EmulationFallback, evaluate.EmulationForce} {
			paths = nil
			req.EmulationMode = mode
			out, err := c.Evaluate(context.Background(), req)
			if err != nil || !out.Emulated || out.Provider != "gemini" || out.Answers["refund"].BooleanValue == nil || !*out.Answers["refund"].BooleanValue {
				t.Fatalf("%s %s: out=%+v err=%v", model, mode, out, err)
			}
			if len(paths) != 1 || !strings.HasSuffix(paths[0], ":generateContent") {
				t.Fatalf("%s %s: paths=%v", model, mode, paths)
			}
		}
		server.Close()
	}
}
