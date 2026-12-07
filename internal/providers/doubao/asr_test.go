package doubao

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lyricat/goutils/structs"
)

const doneBody = `{"audio_info":{"duration":2499},"result":{"text":"你好世界","utterances":[{"start_time":450,"end_time":1200,"text":"你好"},{"start_time":1300,"end_time":2400,"text":"世界"}]}}`

var uuidPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

type recorded struct {
	path    string
	headers http.Header
	body    map[string]any
}

type fakeServer struct {
	mu       sync.Mutex
	requests []recorded
	// statuses are returned in turn for query (standard) or flash calls.
	statuses []string
	messages map[string]string
	server   *httptest.Server
}

func newFakeServer(t *testing.T, submitStatus string, statuses ...string) *fakeServer {
	t.Helper()
	f := &fakeServer{statuses: statuses, messages: map[string]string{}}
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		var body map[string]any
		if err := json.Unmarshal(data, &body); err != nil {
			t.Errorf("%s: decode body %q: %v", r.URL.Path, data, err)
		}
		f.mu.Lock()
		f.requests = append(f.requests, recorded{path: r.URL.Path, headers: r.Header.Clone(), body: body})
		status := submitStatus
		if r.URL.Path != submitPath {
			status = f.statuses[0]
			if len(f.statuses) > 1 {
				f.statuses = f.statuses[1:]
			}
		}
		f.mu.Unlock()
		w.Header().Set("X-Api-Status-Code", status)
		w.Header().Set("X-Tt-Logid", "log-1")
		if msg, ok := f.messages[status]; ok {
			w.Header().Set("X-Api-Message", msg)
		} else {
			w.Header().Set("X-Api-Message", "OK")
		}
		if status == StatusSuccess && r.URL.Path != submitPath {
			_, _ = io.WriteString(w, doneBody)
			return
		}
		_, _ = io.WriteString(w, "{}")
	}))
	t.Cleanup(f.server.Close)
	return f
}

func decodeResult(t *testing.T, data []byte) result {
	t.Helper()
	var out result
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	return out
}

func checkDoneResult(t *testing.T, out result) {
	t.Helper()
	if out.Text != "你好世界" {
		t.Errorf("text = %q", out.Text)
	}
	if out.Duration != 2.499 {
		t.Errorf("duration = %v", out.Duration)
	}
	want := []segment{{Start: 0.45, End: 1.2, Text: "你好"}, {Start: 1.3, End: 2.4, Text: "世界"}}
	if !reflect.DeepEqual(out.Segments, want) {
		t.Errorf("segments = %+v", out.Segments)
	}
	if out.Usage == nil || out.Usage.Type != "duration" || out.Usage.Seconds != 2.499 {
		t.Errorf("usage = %+v", out.Usage)
	}
	raw, ok := out.Raw.(map[string]any)
	if !ok || raw["result"] == nil || raw["audio_info"] == nil {
		t.Errorf("raw = %#v", out.Raw)
	}
}

func TestTranscribeStandardSubmitThenPoll(t *testing.T) {
	f := newFakeServer(t, StatusSuccess, StatusQueued, StatusProcessing, StatusSuccess)
	options := structs.JSONMap{"enable_itn": false, "corpus": map[string]any{"context": "uniai"}, "rate": 8000, "language": "zh-CN"}
	before, _ := json.Marshal(options)

	data, err := Transcribe(context.Background(), Params{
		APIKey:       "key-1",
		Base:         f.server.URL + "/",
		AudioURL:     "https://example.com/a/voice.MP3?sig=1",
		Options:      options,
		PollInterval: time.Millisecond,
	})
	if err != nil {
		t.Fatalf("transcribe: %v", err)
	}
	checkDoneResult(t, decodeResult(t, data))
	if after, _ := json.Marshal(options); string(after) != string(before) {
		t.Errorf("options mutated: %s", after)
	}

	if len(f.requests) != 4 {
		t.Fatalf("requests = %d, want submit + 3 queries", len(f.requests))
	}
	submit := f.requests[0]
	if submit.path != submitPath {
		t.Errorf("submit path = %s", submit.path)
	}
	requestID := submit.headers.Get("X-Api-Request-Id")
	if !uuidPattern.MatchString(requestID) {
		t.Errorf("request id = %q, want UUID v4", requestID)
	}
	for header, want := range map[string]string{
		"X-Api-Key":         "key-1",
		"X-Api-Resource-Id": ResourceStandard,
		"X-Api-Sequence":    "-1",
		"Content-Type":      "application/json",
	} {
		if got := submit.headers.Get(header); got != want {
			t.Errorf("submit %s = %q, want %q", header, got, want)
		}
	}
	wantBody := map[string]any{
		"audio": map[string]any{
			"url":      "https://example.com/a/voice.MP3?sig=1",
			"format":   "mp3",
			"rate":     float64(8000),
			"language": "zh-CN",
		},
		"request": map[string]any{
			"model_name":      "bigmodel",
			"show_utterances": true,
			"enable_itn":      false,
			"corpus":          map[string]any{"context": "uniai"},
		},
	}
	if !reflect.DeepEqual(submit.body, wantBody) {
		t.Errorf("submit body = %#v\nwant %#v", submit.body, wantBody)
	}
	for _, query := range f.requests[1:] {
		if query.path != queryPath {
			t.Errorf("query path = %s", query.path)
		}
		if got := query.headers.Get("X-Api-Request-Id"); got != requestID {
			t.Errorf("query request id = %q, want %q", got, requestID)
		}
		if got := query.headers.Get("X-Api-Key"); got != "key-1" {
			t.Errorf("query key = %q", got)
		}
		if got := query.headers.Get("X-Api-Resource-Id"); got != ResourceStandard {
			t.Errorf("query resource = %q", got)
		}
		if got := query.headers.Get("X-Api-Sequence"); got != "" {
			t.Errorf("query sequence = %q, want none", got)
		}
		if len(query.body) != 0 {
			t.Errorf("query body = %#v, want {}", query.body)
		}
	}
}

func TestTranscribeTurbo(t *testing.T) {
	for name, params := range map[string]Params{
		"mode":     {Mode: "Turbo"},
		"resource": {ResourceID: ResourceTurbo},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeServer(t, "", StatusSuccess)
			params.APIKey = "key-2"
			params.Base = f.server.URL
			params.AudioURL = "https://example.com/voice.wav"
			params.RequestID = "req-fixed"
			data, err := Transcribe(context.Background(), params)
			if err != nil {
				t.Fatalf("transcribe: %v", err)
			}
			checkDoneResult(t, decodeResult(t, data))
			if len(f.requests) != 1 {
				t.Fatalf("requests = %d, want 1", len(f.requests))
			}
			req := f.requests[0]
			if req.path != flashPath {
				t.Errorf("path = %s", req.path)
			}
			for header, want := range map[string]string{
				"X-Api-Key":         "key-2",
				"X-Api-Resource-Id": ResourceTurbo,
				"X-Api-Request-Id":  "req-fixed",
				"X-Api-Sequence":    "-1",
			} {
				if got := req.headers.Get(header); got != want {
					t.Errorf("%s = %q, want %q", header, got, want)
				}
			}
			if audio := req.body["audio"].(map[string]any); audio["format"] != "wav" {
				t.Errorf("audio = %#v", audio)
			}
		})
	}
}

func TestTranscribeFailedStatus(t *testing.T) {
	cases := []struct {
		name     string
		submit   string
		queries  []string
		code     string
		message  string
		requests int
	}{
		{name: "submit busy", submit: "55000031", queries: []string{StatusSuccess}, code: "55000031", message: "server busy", requests: 1},
		{name: "audio fetch failed", submit: StatusSuccess, queries: []string{StatusProcessing, "45000006"}, code: "45000006", message: "audio download failed", requests: 3},
		{name: "silent audio", submit: StatusSuccess, queries: []string{StatusSilentAudio}, code: StatusSilentAudio, message: "silent audio", requests: 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeServer(t, tc.submit, tc.queries...)
			f.messages[tc.code] = tc.message
			_, err := Transcribe(context.Background(), Params{
				Base:         f.server.URL,
				AudioURL:     "https://example.com/voice.ogg",
				RequestID:    "req-9",
				PollInterval: time.Millisecond,
			})
			var statusErr *StatusError
			if !errors.As(err, &statusErr) {
				t.Fatalf("err = %v, want *StatusError", err)
			}
			if statusErr.Code != tc.code || statusErr.Message != tc.message || statusErr.LogID != "log-1" {
				t.Errorf("status error = %+v", statusErr)
			}
			for _, part := range []string{tc.code, tc.message, "req-9"} {
				if !strings.Contains(err.Error(), part) {
					t.Errorf("error %q does not contain %q", err, part)
				}
			}
			if len(f.requests) != tc.requests {
				t.Errorf("requests = %d, want %d", len(f.requests), tc.requests)
			}
		})
	}
}

func TestTranscribeMissingStatusHeader(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"error":"invalid key"}`)
	}))
	defer server.Close()
	_, err := Transcribe(context.Background(), Params{Base: server.URL, AudioURL: "https://example.com/v.mp3", Mode: ModeTurbo})
	var statusErr *StatusError
	if !errors.As(err, &statusErr) || statusErr.HTTPStatus != http.StatusUnauthorized || !strings.Contains(err.Error(), "invalid key") {
		t.Fatalf("err = %v", err)
	}
}

func TestTranscribeContextEndsPolling(t *testing.T) {
	f := newFakeServer(t, StatusSuccess, StatusProcessing)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	_, err := Transcribe(ctx, Params{
		Base:         f.server.URL,
		AudioURL:     "https://example.com/voice.mp3",
		RequestID:    "req-slow",
		PollInterval: 5 * time.Millisecond,
	})
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "req-slow") {
		t.Fatalf("err = %v", err)
	}
}

func TestBuildBodyValidation(t *testing.T) {
	cases := []struct {
		name    string
		base    string
		url     string
		options structs.JSONMap
		wantErr string
	}{
		{name: "url required", base: "http://localhost", url: " ", wantErr: "audio URL is required"},
		{name: "audio conflict", base: "http://localhost", url: "https://x/v.mp3", options: structs.JSONMap{"audio": map[string]any{}}, wantErr: `option "audio" conflicts`},
		{name: "url conflict", base: "http://localhost", url: "https://x/v.mp3", options: structs.JSONMap{"url": "https://y"}, wantErr: `option "url" conflicts`},
		{name: "model_name conflict", base: "http://localhost", url: "https://x/v.mp3", options: structs.JSONMap{"model_name": "other"}, wantErr: `option "model_name" is set by uniai`},
		{name: "show_utterances conflict", base: "http://localhost", url: "https://x/v.mp3", options: structs.JSONMap{"show_utterances": false}, wantErr: `option "show_utterances" is set by uniai`},
		{name: "same reserved value", base: "http://localhost", url: "https://x/v.mp3", options: structs.JSONMap{"model_name": "bigmodel", "show_utterances": true}},
		{name: "official unknown format", base: DefaultAPIBase, url: "https://x/stream?id=1", wantErr: "audio format is unknown"},
		{name: "official bad format", base: DefaultAPIBase, url: "https://x/v", options: structs.JSONMap{"format": "flac"}, wantErr: `unsupported audio format "flac"`},
		{name: "official format option", base: DefaultAPIBase, url: "https://x/v", options: structs.JSONMap{"format": "ogg", "codec": "opus"}},
		{name: "official format from url", base: DefaultAPIBase + "/", url: "https://x/v.m4a"},
		{name: "custom host skips format checks", base: "http://localhost", url: "https://x/v", options: structs.JSONMap{"format": "flac"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var before []byte
			if tc.options != nil {
				before, _ = json.Marshal(tc.options)
			}
			_, err := BuildBody(tc.base, tc.url, tc.options)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want %q", err, tc.wantErr)
			}
			if tc.options != nil {
				if after, _ := json.Marshal(tc.options); string(after) != string(before) {
					t.Errorf("options mutated: %s", after)
				}
			}
		})
	}
}

func TestResolveMode(t *testing.T) {
	cases := []struct {
		mode, resource         string
		wantMode, wantResource string
		wantErr                bool
	}{
		{wantMode: ModeStandard, wantResource: ResourceStandard},
		{resource: ResourceStandardV1, wantMode: ModeStandard, wantResource: ResourceStandardV1},
		{mode: "turbo", wantMode: ModeTurbo, wantResource: ResourceTurbo},
		{resource: ResourceTurbo, wantMode: ModeTurbo, wantResource: ResourceTurbo},
		{mode: "standard", resource: "custom.res", wantMode: ModeStandard, wantResource: "custom.res"},
		{mode: "stream", wantErr: true},
	}
	for _, tc := range cases {
		mode, resource, err := ResolveMode(tc.mode, tc.resource)
		if (err != nil) != tc.wantErr || mode != tc.wantMode || resource != tc.wantResource {
			t.Errorf("ResolveMode(%q, %q) = %q, %q, %v", tc.mode, tc.resource, mode, resource, err)
		}
	}
}

func TestIsOfficialBase(t *testing.T) {
	for base, want := range map[string]bool{
		"https://openspeech.bytedance.com":      true,
		"https://OpenSpeech.ByteDance.com/":     true,
		"https://openspeech.bytedance.com:443/": true,
		"http://127.0.0.1:8080":                 false,
		"https://openspeech.example.com":        false,
	} {
		if got := IsOfficialBase(base); got != want {
			t.Errorf("IsOfficialBase(%q) = %v", base, got)
		}
	}
}
