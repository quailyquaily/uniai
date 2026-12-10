package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/quailyquaily/uniai"
	"github.com/quailyquaily/uniai/evaluate"
)

func TestCLIGeminiDecisionsRouting(t *testing.T) {
	getenv := env(map[string]string{"GEMINI_API_KEY": "gemini-secret", "GEMINI_API_BASE": "https://gateway.example", "GEMINI_MODEL": "gemini-decision-1", "OPENAI_API_KEY": "openai-secret", "OPENAI_MODEL": "wrong"})
	// A Decisions model is native: off by default, and fallback also stays native.
	for _, args := range [][]string{{"--provider", "gemini"}, {"--provider", "gemini", "--mode", "off"}, {"--provider", "gemini", "--mode", "fallback", "--model", "gemini-decision-1"}} {
		o, err := parseOptions(args, getenv, &bytes.Buffer{})
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		want := evaluate.EmulationOff
		if len(args) > 3 && args[3] == "fallback" {
			want = evaluate.EmulationFallback
		}
		if o.request.Provider != "gemini" || o.request.Model != "gemini-decision-1" || o.request.EmulationMode != want || o.request.EmulationOptions != nil {
			t.Fatalf("%v: %+v", args, o.request)
		}
		cfg, err := clientConfig(o, getenv)
		if err != nil || cfg.GeminiAPIKey != "gemini-secret" || cfg.GeminiAPIBase != "https://gateway.example" || cfg.OpenAIAPIKey != "" {
			t.Fatalf("cfg=%+v err=%v", cfg, err)
		}
	}
	// The Decisions model has no Chat path and takes no Chat controls.
	for _, args := range [][]string{
		{"--provider", "gemini", "--mode", "force"},
		{"--provider", "gemini", "--max-tokens", "64"},
		{"--provider", "gemini", "--reasoning-effort", "low"},
		{"--provider", "gemini", "--inference-provider", "google"},
		{"--preset", "gemini-decision-1", "--mode", "force"},
	} {
		if _, err := parseOptions(args, getenv, &bytes.Buffer{}); err == nil {
			t.Fatalf("accepted %v", args)
		}
	}
	// Any other Gemini model is still Chat only: force by default, off refused.
	o, err := parseOptions([]string{"--provider", "gemini", "--model", "gemini-4-flash", "--max-tokens", "64"}, getenv, &bytes.Buffer{})
	if err != nil || o.request.EmulationMode != evaluate.EmulationForce || *o.request.EmulationOptions.MaxTokens != 64 {
		t.Fatalf("%+v %v", o.request, err)
	}
	for _, model := range []string{"gemini-4-flash", "models/gemini-decision-1"} {
		if _, err := parseOptions([]string{"--provider", "gemini", "--model", model, "--mode", "off"}, getenv, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "no native Evaluate path") {
			t.Fatalf("%s: %v", model, err)
		}
	}
	if _, err := clientConfig(o, env(map[string]string{"OPENAI_API_KEY": "openai-secret"})); err == nil || !strings.Contains(err.Error(), "GEMINI_API_KEY") {
		t.Fatal(err)
	}
}

func TestCLIGeminiDecisionsRunAndReport(t *testing.T) {
	dir := t.TempDir()
	casePath := filepath.Join(dir, "input.jsonl")
	output := filepath.Join(dir, "report.json")
	data := `{"id":"team-1","category":"smoke","domain":"general","language":"en","state":"I was charged twice.","questions":{"answer":{"kind":"choice","instructions":"Which team?","options":{"billing":"Payments","support":null}}},"expected":{"answer":"billing"}}`
	if err := os.WriteFile(casePath, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		body, _ := io.ReadAll(r.Body)
		if r.URL.Path != "/v1beta/decisions" || r.Header.Get("x-goog-api-key") != "test-secret" || r.URL.RawQuery != "" {
			t.Errorf("wrong native target/credentials: %s", r.URL)
		}
		if want := `{"model":"gemini-decision-1","input":"I was charged twice.","questions":{"answer":{"type":"choice","instructions":"Which team?","criteria":{"billing":"Payments","support":""}}}}`; string(body) != want {
			t.Errorf("body %s", body)
		}
		fmt.Fprint(w, `{"answers":{"answer":{"type":"choice","choice":"billing","probabilities":{"billing":0.9,"support":0.1},"confidence":0.9}},"usage":{"total_input_tokens":40,"total_output_tokens":0,"total_tokens":40}}`)
	}))
	defer server.Close()
	var stdout, stderr bytes.Buffer
	err := run(context.Background(), []string{"--preset", "gemini-decision-1", "--cases", casePath, "--output", output}, env(map[string]string{"GEMINI_API_KEY": "test-secret", "GEMINI_API_BASE": server.URL}), &stdout, &stderr)
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 || !strings.Contains(stdout.String(), "api_pattern=evaluate provider=gemini model=gemini-decision-1 mode=off") || strings.Contains(stdout.String(), "test-secret") {
		t.Fatal(stdout.String())
	}
	var report benchmarkReport
	encoded, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(encoded, &report); err != nil {
		t.Fatal(err)
	}
	result := report.Attempts[0].Result
	if report.Summary.MatchedJudgments != 1 || report.Provider != "gemini" || result.Emulated || result.Answers["answer"].Selected != "billing" || result.Usage.Cost == nil || result.Usage.Cost.Total != 0.000004 {
		t.Fatalf("%s", encoded)
	}
	if strings.Contains(string(encoded), "test-secret") {
		t.Fatal("report leaked credentials")
	}
}

// The gemini-decision-1 preset runs the built-in dataset against the official
// host, where the adapter enforces Google's documented key and count limits
// before sending. Every built-in case must pass them.
func TestBuiltinCasesFitGeminiDecisionsLimits(t *testing.T) {
	cases, err := loadCases(strings.NewReader(builtinCases))
	if err != nil {
		t.Fatal(err)
	}
	sent := 0
	client := uniai.New(uniai.Config{GeminiAPIKey: "k", EvaluateProvider: "gemini", EvaluateModel: "gemini-decision-1", EvaluateHTTPClient: &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		sent++
		if r.URL.String() != "https://generativelanguage.googleapis.com/v1beta/decisions" {
			t.Fatalf("target %s", r.URL)
		}
		return &http.Response{StatusCode: 503, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
	})}})
	for _, c := range cases {
		if _, err := client.Evaluate(context.Background(), evaluate.Request{State: c.State, Questions: c.Questions}); errors.Is(err, evaluate.ErrInvalidRequest) {
			t.Fatalf("case %s: %v", c.ID, err)
		}
	}
	if sent != len(cases) || sent == 0 {
		t.Fatalf("sent %d of %d", sent, len(cases))
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
