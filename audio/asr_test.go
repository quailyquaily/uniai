package audio

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/quailyquaily/uniai/chat"
)

func TestClientTaskDoubaoSpeech(t *testing.T) {
	queries := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("X-Api-Key"); got != "doubao-key" {
			t.Errorf("X-Api-Key = %q", got)
		}
		if got := r.Header.Get("X-Api-Resource-Id"); got != DoubaoResourceStandardV1 {
			t.Errorf("X-Api-Resource-Id = %q", got)
		}
		switch r.URL.Path {
		case "/api/v3/auc/bigmodel/submit":
			var body struct {
				Audio   map[string]any `json:"audio"`
				Request map[string]any `json:"request"`
			}
			data, _ := io.ReadAll(r.Body)
			if err := json.Unmarshal(data, &body); err != nil {
				t.Errorf("decode submit: %v", err)
			}
			if body.Audio["url"] != "https://example.com/voice.ogg" || body.Audio["format"] != "ogg" {
				t.Errorf("audio = %#v", body.Audio)
			}
			if body.Request["enable_punc"] != true || body.Request["model_name"] != "bigmodel" {
				t.Errorf("request = %#v", body.Request)
			}
			w.Header().Set("X-Api-Status-Code", "20000000")
		case "/api/v3/auc/bigmodel/query":
			queries++
			if queries == 1 {
				w.Header().Set("X-Api-Status-Code", "20000001")
				return
			}
			w.Header().Set("X-Api-Status-Code", "20000000")
			_, _ = io.WriteString(w, `{"audio_info":{"duration":61000},"result":{"text":"hello","utterances":[{"start_time":0,"end_time":1500,"text":"hello"}]}}`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	defer server.Close()

	var priced []string
	client := New(Config{
		DoubaoSpeechAPIKey:       "doubao-key",
		DoubaoSpeechAPIBase:      server.URL,
		DoubaoSpeechPollInterval: time.Millisecond,
		EstimateCost: func(provider, model string, usage Usage) (*chat.UsageCost, bool) {
			priced = append(priced, provider+"/"+model)
			return nil, false
		},
	})
	result, err := client.Task(context.Background(),
		WithModel(DoubaoResourceStandardV1),
		WithAudioURL("https://example.com/voice.ogg"),
		WithOptions(Options{Doubao: map[string]any{"enable_punc": true}}),
	)
	if err != nil {
		t.Fatalf("task: %v", err)
	}
	if result.Text != "hello" || result.Duration != 61 || len(result.Segments) != 1 || result.Segments[0].End != 1.5 {
		t.Errorf("result = %+v", result)
	}
	if result.Usage == nil || result.Usage.Type != "duration" || result.Usage.Seconds != 61 || result.Usage.Cost != nil {
		t.Errorf("usage = %+v", result.Usage)
	}
	if result.Raw == nil {
		t.Error("raw is nil")
	}
	if len(priced) != 1 || priced[0] != "doubao_speech/"+DoubaoResourceStandardV1 {
		t.Errorf("priced = %v", priced)
	}
}

func TestClientTaskStatusError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Api-Status-Code", "45000001")
		w.Header().Set("X-Api-Message", "invalid params")
	}))
	defer server.Close()
	client := New(Config{DoubaoSpeechAPIBase: server.URL})
	_, err := client.Task(context.Background(), WithDoubaoMode(DoubaoModeTurbo), WithAudioURL("https://example.com/v.mp3"))
	var statusErr *DoubaoStatusError
	if !errors.As(err, &statusErr) || statusErr.Code != "45000001" || !strings.Contains(err.Error(), "invalid params") {
		t.Fatalf("err = %v", err)
	}
}

func TestClientTaskRejectsUnsupportedInput(t *testing.T) {
	client := New(Config{DoubaoSpeechAPIBase: "http://127.0.0.1:1"})
	cases := map[string]struct {
		opts []Option
		want string
	}{
		"no url":          {opts: nil, want: "audio URL is required"},
		"bytes":           {opts: []Option{WithAudioFile([]byte("x"), "v.mp3", "")}, want: "use WithAudioURL"},
		"reader":          {opts: []Option{WithAudioReader(strings.NewReader("x"), "v.mp3", "")}, want: "use WithAudioURL"},
		"openai provider": {opts: []Option{WithProvider("openai"), WithAudioURL("https://x/v.mp3")}, want: "not supported for provider: openai"},
		"bad mode":        {opts: []Option{WithDoubaoMode("stream"), WithAudioURL("https://x/v.mp3")}, want: "unknown mode"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := client.Task(context.Background(), tc.opts...)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
	if _, err := client.Task(context.Background()); !errors.Is(err, ErrAudioURLRequired) {
		t.Errorf("err = %v, want ErrAudioURLRequired", err)
	}
}

func TestClientCreateDoubaoSpeechPointsToTask(t *testing.T) {
	client := New(Config{})
	_, err := client.Create(context.Background(), WithProvider("doubao_speech"), WithAudioFile([]byte("x"), "v.mp3", ""))
	if err == nil || !strings.Contains(err.Error(), "AudioTask") {
		t.Fatalf("err = %v", err)
	}
}
