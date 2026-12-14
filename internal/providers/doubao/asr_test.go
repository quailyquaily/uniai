package doubao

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
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/quailyquaily/uniai/jsonmap"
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
		switch {
		case r.URL.Path == submitPath:
			// The submit API reports in headers; its body may be empty.
		case status == StatusSuccess:
			_, _ = io.WriteString(w, doneBody)
		default:
			_, _ = io.WriteString(w, "{}")
		}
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
	options := jsonmap.JSONMap{"enable_itn": false, "corpus": map[string]any{"context": "uniai"}, "rate": 8000, "language": "zh-CN"}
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
			// The turbo body has no format field; uniai does not add one.
			if audio := req.body["audio"].(map[string]any); !reflect.DeepEqual(audio, map[string]any{"url": "https://example.com/voice.wav"}) {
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

func TestTranscribeContextEndsDuringQuery(t *testing.T) {
	queryStarted, release := make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		if r.URL.Path == submitPath {
			w.Header().Set("X-Api-Status-Code", StatusSuccess)
			return
		}
		close(queryStarted)
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer server.Close()
	defer close(release)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		<-queryStarted
		cancel()
	}()
	_, err := Transcribe(ctx, Params{
		Base:         server.URL,
		AudioURL:     "https://example.com/voice.mp3",
		RequestID:    "req-slow",
		PollInterval: time.Millisecond,
	})
	if !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "task req-slow not finished") {
		t.Fatalf("err = %v, want the request ID and context.Canceled", err)
	}
}

func TestTranscribeContextEndsBetweenQueries(t *testing.T) {
	f := newFakeServer(t, StatusSuccess, StatusProcessing)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		for {
			f.mu.Lock()
			n := len(f.requests)
			f.mu.Unlock()
			if n >= 2 {
				cancel()
				return
			}
			time.Sleep(time.Millisecond)
		}
	}()
	_, err := Transcribe(ctx, Params{
		Base:         f.server.URL,
		AudioURL:     "https://example.com/voice.mp3",
		RequestID:    "req-wait",
		PollInterval: 20 * time.Millisecond,
	})
	if !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "req-wait") {
		t.Fatalf("err = %v", err)
	}
}

func TestBuildBodyValidation(t *testing.T) {
	wav := wavBytes()
	cases := []struct {
		name     string
		official bool
		mode     string
		params   Params
		wantErr  string
	}{
		{name: "url required", mode: ModeStandard, params: Params{AudioURL: " "}, wantErr: "audio URL is required"},
		{name: "turbo audio required", mode: ModeTurbo, wantErr: "audio is required"},
		{name: "url and data", mode: ModeTurbo, params: Params{AudioURL: "https://x/v.mp3", AudioData: wav}, wantErr: "not both"},
		{name: "standard data", mode: ModeStandard, params: Params{AudioData: wav}, wantErr: "standard API takes only an audio URL"},
		{name: "audio conflict", mode: ModeStandard, params: Params{AudioURL: "https://x/v.mp3", Options: jsonmap.JSONMap{"audio": map[string]any{}}}, wantErr: `option "audio" conflicts`},
		{name: "url conflict", mode: ModeStandard, params: Params{AudioURL: "https://x/v.mp3", Options: jsonmap.JSONMap{"url": "https://y"}}, wantErr: `option "url" conflicts`},
		{name: "data conflict", mode: ModeTurbo, params: Params{AudioData: wav, Options: jsonmap.JSONMap{"data": "AAAA"}}, wantErr: `option "data" conflicts`},
		{name: "model_name conflict", mode: ModeStandard, params: Params{AudioURL: "https://x/v.mp3", Options: jsonmap.JSONMap{"model_name": "other"}}, wantErr: `option "model_name" is set by uniai`},
		{name: "show_utterances conflict", mode: ModeStandard, params: Params{AudioURL: "https://x/v.mp3", Options: jsonmap.JSONMap{"show_utterances": false}}, wantErr: `option "show_utterances" is set by uniai`},
		{name: "reserved field with a map value", mode: ModeStandard, params: Params{AudioURL: "https://x/v.mp3", Options: jsonmap.JSONMap{"model_name": map[string]any{"a": 1}}}, wantErr: `option "model_name" is set by uniai`},
		{name: "same reserved value", mode: ModeStandard, params: Params{AudioURL: "https://x/v.mp3", Options: jsonmap.JSONMap{"model_name": "bigmodel", "show_utterances": true}}},
		{name: "official standard unknown format", official: true, mode: ModeStandard, params: Params{AudioURL: "https://x/stream?id=1"}, wantErr: "audio format is unknown"},
		{name: "official standard bad format", official: true, mode: ModeStandard, params: Params{AudioURL: "https://x/v", Options: jsonmap.JSONMap{"format": "flac"}}, wantErr: `unsupported audio format "flac"`},
		{name: "official standard format option", official: true, mode: ModeStandard, params: Params{AudioURL: "https://x/v", Options: jsonmap.JSONMap{"format": "ogg", "codec": "opus"}}},
		{name: "official standard amr", official: true, mode: ModeStandard, params: Params{AudioURL: "https://x/v.amr"}},
		{name: "official turbo amr url", official: true, mode: ModeTurbo, params: Params{AudioURL: "https://x/v.amr"}, wantErr: `unsupported audio format "amr" for the turbo API`},
		{name: "official turbo signed url without format", official: true, mode: ModeTurbo, params: Params{AudioURL: "https://x/object?sig=abc"}},
		{name: "official turbo format option", official: true, mode: ModeTurbo, params: Params{AudioURL: "https://x/object", Options: jsonmap.JSONMap{"format": "m4a"}}, wantErr: `unsupported audio format "m4a"`},
		{name: "official turbo removed field", official: true, mode: ModeTurbo, params: Params{AudioURL: "https://x/v.mp3", Options: jsonmap.JSONMap{"enable_lid": true}}, wantErr: `option "enable_lid" is not supported by the turbo API`},
		{name: "official turbo wav data", official: true, mode: ModeTurbo, params: Params{AudioData: wav}},
		{name: "official turbo ogg opus data", official: true, mode: ModeTurbo, params: Params{AudioData: oggBytes("OpusHead")}},
		{name: "official turbo ogg vorbis data", official: true, mode: ModeTurbo, params: Params{AudioData: oggBytes("\x01vorbis")}, wantErr: "only with the Opus codec"},
		{name: "official turbo flac data", official: true, mode: ModeTurbo, params: Params{AudioData: []byte("fLaC\x00\x00\x00\x22"), Filename: "v.mp3"}, wantErr: `unsupported audio format "flac"`},
		{name: "official turbo mp3 data", official: true, mode: ModeTurbo, params: Params{AudioData: []byte("ID3\x04\x00")}},
		{name: "official turbo unknown data with filename", official: true, mode: ModeTurbo, params: Params{AudioData: []byte("raw"), Filename: "voice.MP3"}},
		{name: "official turbo unknown data with mime", official: true, mode: ModeTurbo, params: Params{AudioData: []byte("raw"), MIMEType: "audio/wav; codecs=1"}},
		{name: "official turbo unknown data", official: true, mode: ModeTurbo, params: Params{AudioData: []byte("raw")}, wantErr: "cannot identify the audio"},
		{name: "official turbo aac mime", official: true, mode: ModeTurbo, params: Params{AudioData: []byte("raw"), MIMEType: "audio/aac"}, wantErr: `unsupported audio format "aac"`},
		{name: "custom host skips format checks", mode: ModeTurbo, params: Params{AudioData: []byte("raw"), Options: jsonmap.JSONMap{"format": "flac", "enable_lid": true}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var before []byte
			if tc.params.Options != nil {
				before, _ = json.Marshal(tc.params.Options)
			}
			_, err := buildBody(tc.official, tc.mode, tc.params)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want %q", err, tc.wantErr)
			}
			if strings.Contains(tc.wantErr, "unsupported audio format") || strings.Contains(tc.wantErr, "cannot identify") || strings.Contains(tc.wantErr, "Opus") {
				if !errors.Is(err, ErrUnsupportedAudioFormat) {
					t.Errorf("err = %v, want ErrUnsupportedAudioFormat", err)
				}
			}
			if tc.params.Options != nil {
				if after, _ := json.Marshal(tc.params.Options); string(after) != string(before) {
					t.Errorf("options mutated: %s", after)
				}
			}
		})
	}
}

func TestTurboAudioSizeLimit(t *testing.T) {
	saved := maxTurboAudioBytes
	maxTurboAudioBytes = 16
	defer func() { maxTurboAudioBytes = saved }()

	big := append(wavBytes(), make([]byte, 16)...)
	if _, err := buildBody(true, ModeTurbo, Params{AudioData: big}); !errors.Is(err, ErrAudioTooLarge) {
		t.Errorf("official err = %v, want ErrAudioTooLarge", err)
	}
	if _, err := buildBody(false, ModeTurbo, Params{AudioData: big}); err != nil {
		t.Errorf("custom host err = %v", err)
	}
	if _, err := ReadAudio(bytes.NewReader(big), DefaultAPIBase); !errors.Is(err, ErrAudioTooLarge) {
		t.Errorf("ReadAudio official err = %v", err)
	}
	if _, err := ReadAudio(bytes.NewReader(big), ""); !errors.Is(err, ErrAudioTooLarge) {
		t.Errorf("ReadAudio default base err = %v", err)
	}
	if data, err := ReadAudio(bytes.NewReader(big), "http://127.0.0.1:1"); err != nil || len(data) != len(big) {
		t.Errorf("ReadAudio custom host = %d, %v", len(data), err)
	}
	if data, err := ReadAudio(bytes.NewReader(big[:16]), DefaultAPIBase); err != nil || len(data) != 16 {
		t.Errorf("ReadAudio at the limit = %d, %v", len(data), err)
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

func wavBytes() []byte {
	return append([]byte("RIFF\x24\x00\x00\x00WAVEfmt "), make([]byte, 24)...)
}

func oggBytes(codec string) []byte {
	page := append([]byte("OggS"), make([]byte, 24)...)
	return append(page, []byte(codec)...)
}

func TestTranscribeTurboAudioData(t *testing.T) {
	f := newFakeServer(t, "", StatusSuccess)
	audio := wavBytes()
	options := jsonmap.JSONMap{"enable_punc": true, "language": "zh-CN"}
	data, err := Transcribe(context.Background(), Params{
		APIKey:    "key-3",
		Base:      f.server.URL,
		AudioData: audio,
		Filename:  "voice.wav",
		Options:   options,
	})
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
		"X-Api-Key":         "key-3",
		"X-Api-Resource-Id": ResourceTurbo,
		"X-Api-Sequence":    "-1",
		"Content-Type":      "application/json",
	} {
		if got := req.headers.Get(header); got != want {
			t.Errorf("%s = %q, want %q", header, got, want)
		}
	}
	if !uuidPattern.MatchString(req.headers.Get("X-Api-Request-Id")) {
		t.Errorf("request id = %q", req.headers.Get("X-Api-Request-Id"))
	}
	wantBody := map[string]any{
		"audio": map[string]any{
			"data":     base64.StdEncoding.EncodeToString(audio),
			"language": "zh-CN",
		},
		"request": map[string]any{
			"model_name":      "bigmodel",
			"show_utterances": true,
			"enable_punc":     true,
		},
	}
	if !reflect.DeepEqual(req.body, wantBody) {
		t.Errorf("body = %#v\nwant %#v", req.body, wantBody)
	}
	if len(options) != 2 {
		t.Errorf("options mutated: %#v", options)
	}
}

func TestTranscribeTurboFailedStatus(t *testing.T) {
	f := newFakeServer(t, "", "45000151")
	f.messages["45000151"] = "invalid audio format"
	_, err := Transcribe(context.Background(), Params{Base: f.server.URL, AudioData: wavBytes(), RequestID: "req-t"})
	var statusErr *StatusError
	if !errors.As(err, &statusErr) || statusErr.Code != "45000151" || statusErr.RequestID != "req-t" || !strings.Contains(err.Error(), "invalid audio format") {
		t.Fatalf("err = %v", err)
	}
}

func TestTranscribeSuccessWithoutResult(t *testing.T) {
	for name, body := range map[string]string{
		"empty":       "",
		"null":        "null",
		"no result":   `{"audio_info":{"duration":1000}}`,
		"null result": `{"result":null}`,
		"not json":    "<html>",
	} {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("X-Api-Status-Code", StatusSuccess)
				if r.URL.Path != submitPath {
					_, _ = io.WriteString(w, body)
				}
			}))
			defer server.Close()
			for _, mode := range []string{ModeTurbo, ModeStandard} {
				_, err := Transcribe(context.Background(), Params{
					Base:         server.URL,
					Mode:         mode,
					AudioURL:     "https://example.com/v.mp3",
					RequestID:    "req-e",
					PollInterval: time.Millisecond,
				})
				if err == nil || !strings.Contains(err.Error(), "req-e") {
					t.Errorf("%s: err = %v", mode, err)
				}
			}
		})
	}
}

func TestTranscribeLanguage(t *testing.T) {
	for name, body := range map[string]string{
		"result additions":    `{"audio_info":{"duration":1000},"result":{"text":"hi","additions":{"lid_lang":"en-US"}}}`,
		"utterance additions": `{"audio_info":{"duration":1000},"result":{"text":"hi","utterances":[{"start_time":0,"end_time":1000,"text":"hi","additions":{"lid_lang":"en-US"}}]}}`,
	} {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("X-Api-Status-Code", StatusSuccess)
				_, _ = io.WriteString(w, body)
			}))
			defer server.Close()
			data, err := Transcribe(context.Background(), Params{Base: server.URL, AudioURL: "https://example.com/v.mp3", Mode: ModeTurbo})
			if err != nil {
				t.Fatal(err)
			}
			if out := decodeResult(t, data); out.Language != "en-US" || out.Text != "hi" {
				t.Errorf("result = %+v", out)
			}
		})
	}
}

func TestTranscribeRefusesCrossOriginRedirect(t *testing.T) {
	var leaked []string
	var mu sync.Mutex
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		leaked = append(leaked, r.Header.Get("X-Api-Key"))
		mu.Unlock()
		w.Header().Set("X-Api-Status-Code", StatusSuccess)
		_, _ = io.WriteString(w, doneBody)
	}))
	defer other.Close()
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	defer api.Close()

	_, err := Transcribe(context.Background(), Params{
		APIKey:   "secret",
		Base:     api.URL,
		Mode:     ModeTurbo,
		AudioURL: "https://example.com/private.mp3",
	})
	if err == nil || !strings.Contains(err.Error(), "redirect") {
		t.Fatalf("err = %v, want a refused redirect", err)
	}
	if len(leaked) != 0 {
		t.Errorf("redirect target received %d requests (keys %q)", len(leaked), leaked)
	}
}

func TestTranscribeFollowsSameOriginRedirect(t *testing.T) {
	var keys []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == flashPath {
			http.Redirect(w, r, "/moved"+flashPath, http.StatusTemporaryRedirect)
			return
		}
		keys = append(keys, r.Header.Get("X-Api-Key"))
		w.Header().Set("X-Api-Status-Code", StatusSuccess)
		_, _ = io.WriteString(w, doneBody)
	}))
	defer server.Close()
	if _, err := Transcribe(context.Background(), Params{APIKey: "k", Base: server.URL, Mode: ModeTurbo, AudioURL: "https://example.com/v.mp3"}); err != nil {
		t.Fatalf("err = %v", err)
	}
	if len(keys) != 1 || keys[0] != "k" {
		t.Errorf("keys = %q", keys)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// officialClient answers requests to the official host without a network.
func officialClient(t *testing.T, calls *[]*http.Request) *http.Client {
	return &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		*calls = append(*calls, r)
		header := http.Header{}
		header.Set("X-Api-Status-Code", StatusSuccess)
		return &http.Response{StatusCode: http.StatusOK, Header: header, Body: io.NopCloser(strings.NewReader(doneBody)), Request: r}, nil
	})}
}

func TestTranscribeOfficialHostChecks(t *testing.T) {
	cases := []struct {
		name    string
		params  Params
		wantErr string
		is      error
	}{
		{name: "missing key", params: Params{AudioURL: "https://x/v.mp3"}, is: ErrAPIKeyRequired},
		{name: "blank key turbo data", params: Params{APIKey: " ", AudioData: wavBytes()}, is: ErrAPIKeyRequired},
		{name: "turbo with standard resource", params: Params{APIKey: "k", Mode: ModeTurbo, ResourceID: ResourceStandard, AudioURL: "https://x/v.mp3"}, wantErr: "is for the standard API"},
		{name: "data with standard v1 resource", params: Params{APIKey: "k", ResourceID: ResourceStandardV1, AudioData: wavBytes()}, wantErr: "is for the standard API"},
		{name: "standard with turbo resource", params: Params{APIKey: "k", Mode: ModeStandard, ResourceID: ResourceTurbo, AudioURL: "https://x/v.mp3"}, wantErr: "is for the turbo API"},
		{name: "turbo ok", params: Params{APIKey: "k", AudioData: wavBytes()}},
		{name: "standard ok", params: Params{APIKey: "k", AudioURL: "https://x/v.mp3", PollInterval: time.Millisecond}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var calls []*http.Request
			tc.params.HTTPClient = officialClient(t, &calls)
			_, err := Transcribe(context.Background(), tc.params)
			switch {
			case tc.is != nil:
				if !errors.Is(err, tc.is) {
					t.Fatalf("err = %v, want %v", err, tc.is)
				}
			case tc.wantErr != "":
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want %q", err, tc.wantErr)
				}
			default:
				if err != nil {
					t.Fatalf("err = %v", err)
				}
				if len(calls) == 0 || calls[0].URL.Host != "openspeech.bytedance.com" {
					t.Errorf("calls = %v", calls)
				}
				return
			}
			if len(calls) != 0 {
				t.Errorf("sent %d requests before failing", len(calls))
			}
		})
	}
}

func TestTranscribeCustomHostAllowsAnyResource(t *testing.T) {
	f := newFakeServer(t, "", StatusSuccess)
	if _, err := Transcribe(context.Background(), Params{Base: f.server.URL, Mode: ModeTurbo, ResourceID: ResourceStandard, AudioURL: "https://x/v.amr"}); err != nil {
		t.Fatalf("err = %v", err)
	}
	if got := f.requests[0].headers.Get("X-Api-Resource-Id"); got != ResourceStandard {
		t.Errorf("resource = %q", got)
	}
}

func TestTranscribeInvalidBase(t *testing.T) {
	for _, base := range []string{"ftp://openspeech.bytedance.com", "https://user:pw@openspeech.bytedance.com", "openspeech.bytedance.com"} {
		if _, err := Transcribe(context.Background(), Params{APIKey: "k", Base: base, AudioURL: "https://x/v.mp3"}); err == nil || !strings.Contains(err.Error(), "invalid API base") {
			t.Errorf("%s: err = %v", base, err)
		}
	}
}

func TestResolveParams(t *testing.T) {
	cases := []struct {
		params                 Params
		wantMode, wantResource string
	}{
		{params: Params{AudioURL: "u"}, wantMode: ModeStandard, wantResource: ResourceStandard},
		{params: Params{AudioData: []byte("x")}, wantMode: ModeTurbo, wantResource: ResourceTurbo},
		{params: Params{AudioData: []byte("x"), ResourceID: ResourceStandard}, wantMode: ModeTurbo, wantResource: ResourceStandard},
		{params: Params{AudioData: []byte("x"), Mode: "standard"}, wantMode: ModeStandard, wantResource: ResourceStandard},
	}
	for _, tc := range cases {
		mode, resource, err := ResolveParams(tc.params)
		if err != nil || mode != tc.wantMode || resource != tc.wantResource {
			t.Errorf("ResolveParams(%+v) = %q, %q, %v", tc.params, mode, resource, err)
		}
	}
}
