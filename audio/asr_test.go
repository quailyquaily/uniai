package audio

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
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
		"bytes":           {opts: []Option{WithAudioFile([]byte("x"), "v.mp3", "")}, want: "Task takes a URL"},
		"reader":          {opts: []Option{WithAudioReader(strings.NewReader("x"), "v.mp3", "")}, want: "Task takes a URL"},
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

var testWAV = append([]byte("RIFF\x24\x00\x00\x00WAVEfmt "), make([]byte, 24)...)

func TestClientCreateDoubaoSpeech(t *testing.T) {
	cases := map[string]Option{
		"file":   WithAudioFile(testWAV, "voice.wav", "audio/wav"),
		"reader": WithAudioReader(bytes.NewReader(testWAV), "voice.wav", ""),
		"base64": WithAudio(base64.StdEncoding.EncodeToString(testWAV)),
	}
	for name, input := range cases {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/v3/auc/bigmodel/recognize/flash" {
					t.Errorf("path = %s", r.URL.Path)
				}
				for header, want := range map[string]string{
					"X-Api-Key":         "doubao-key",
					"X-Api-Resource-Id": DoubaoResourceTurbo,
					"X-Api-Sequence":    "-1",
				} {
					if got := r.Header.Get(header); got != want {
						t.Errorf("%s = %q, want %q", header, got, want)
					}
				}
				var body struct {
					Audio   map[string]any `json:"audio"`
					Request map[string]any `json:"request"`
				}
				data, _ := io.ReadAll(r.Body)
				if err := json.Unmarshal(data, &body); err != nil {
					t.Errorf("decode body: %v", err)
				}
				want := map[string]any{"data": base64.StdEncoding.EncodeToString(testWAV)}
				if !reflect.DeepEqual(body.Audio, want) {
					t.Errorf("audio = %#v", body.Audio)
				}
				if body.Request["enable_itn"] != true || body.Request["model_name"] != "bigmodel" || body.Request["show_utterances"] != true {
					t.Errorf("request = %#v", body.Request)
				}
				w.Header().Set("X-Api-Status-Code", "20000000")
				_, _ = io.WriteString(w, `{"audio_info":{"duration":61000},"result":{"text":"hello","utterances":[{"start_time":0,"end_time":1500,"text":"hello"}]}}`)
			}))
			defer server.Close()

			var priced []string
			client := New(Config{
				DoubaoSpeechAPIKey:  "doubao-key",
				DoubaoSpeechAPIBase: server.URL,
				EstimateCost: func(provider, model string, usage Usage) (*chat.UsageCost, bool) {
					priced = append(priced, provider+"/"+model)
					return nil, false
				},
			})
			result, err := client.Create(context.Background(),
				WithProvider("doubao_speech"),
				input,
				WithOptions(Options{Doubao: map[string]any{"enable_itn": true}}),
			)
			if err != nil {
				t.Fatalf("create: %v", err)
			}
			if result.Text != "hello" || result.Duration != 61 || len(result.Segments) != 1 || result.Segments[0].End != 1.5 || result.Raw == nil {
				t.Errorf("result = %+v", result)
			}
			if result.Usage == nil || result.Usage.Type != "duration" || result.Usage.Seconds != 61 {
				t.Errorf("usage = %+v", result.Usage)
			}
			if len(priced) != 1 || priced[0] != "doubao_speech/"+DoubaoResourceTurbo {
				t.Errorf("priced = %v", priced)
			}
		})
	}
}

func TestClientCreateDoubaoSpeechStatusError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Api-Status-Code", "45000002")
		w.Header().Set("X-Api-Message", "empty audio")
	}))
	defer server.Close()
	client := New(Config{DoubaoSpeechAPIBase: server.URL})
	_, err := client.Create(context.Background(), WithProvider("doubao_speech"), WithAudioFile(testWAV, "", ""))
	var statusErr *DoubaoStatusError
	if !errors.As(err, &statusErr) || statusErr.Code != "45000002" || !strings.Contains(err.Error(), "empty audio") {
		t.Fatalf("err = %v", err)
	}
}

func TestClientCreateDoubaoSpeechRejects(t *testing.T) {
	official := New(Config{DoubaoSpeechAPIKey: "k"})
	cases := map[string]struct {
		client *Client
		opts   []Option
		want   string
		is     error
	}{
		"url":             {opts: []Option{WithAudioURL("https://x/v.mp3")}, want: "transcribe a URL with Task"},
		"standard mode":   {opts: []Option{WithAudioFile(testWAV, "", ""), WithDoubaoMode(DoubaoModeStandard)}, want: "only the turbo API accepts audio bytes"},
		"no audio":        {opts: nil, want: "audio is required"},
		"bad base64":      {opts: []Option{WithAudio("!!")}, want: "decode base64 audio"},
		"flac":            {client: official, opts: []Option{WithAudioFile([]byte("fLaC\x00\x00"), "v.flac", "")}, is: ErrUnsupportedAudioFormat},
		"standard model":  {client: official, opts: []Option{WithModel(DoubaoResourceStandard), WithAudioFile(testWAV, "", "")}, want: "is for the standard API"},
		"missing api key": {client: New(Config{}), opts: []Option{WithAudioFile(testWAV, "", "")}, is: ErrDoubaoAPIKeyRequired},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			client := tc.client
			if client == nil {
				client = New(Config{DoubaoSpeechAPIBase: "http://127.0.0.1:1"})
			}
			_, err := client.Create(context.Background(), append([]Option{WithProvider("doubao_speech")}, tc.opts...)...)
			if tc.is != nil {
				if !errors.Is(err, tc.is) {
					t.Fatalf("err = %v, want %v", err, tc.is)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}
