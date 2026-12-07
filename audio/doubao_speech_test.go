package audio

import (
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
	"sync/atomic"
	"testing"
	"time"

	"github.com/lyricat/goutils/structs"
)

// doubaoRequest is what the fake Doubao Speech server received.
type doubaoRequest struct {
	Method, Path, APIKey, RequestID, ContentType string
	Body                                         map[string]any
}

// doubaoSpeechServer answers each request with status and the JSON lines of
// events, written in small chunks so that lines span HTTP chunks. When gate is
// set, the server stops after the first audio event until gate is closed.
type doubaoSpeechServer struct {
	*httptest.Server
	requests atomic.Int32

	mu   sync.Mutex
	last doubaoRequest
}

func (s *doubaoSpeechServer) lastRequest() doubaoRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.last
}

func newDoubaoSpeechServer(t *testing.T, status int, events []map[string]any, gate <-chan struct{}) *doubaoSpeechServer {
	t.Helper()
	s := &doubaoSpeechServer{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.requests.Add(1)
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("request body: %v", err)
		}
		s.mu.Lock()
		s.last = doubaoRequest{
			Method:      r.Method,
			Path:        r.URL.EscapedPath(),
			APIKey:      r.Header.Get("X-Api-Key"),
			RequestID:   r.Header.Get("X-Request-Id"),
			ContentType: r.Header.Get("Content-Type"),
			Body:        body,
		}
		s.mu.Unlock()

		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(status)
		flusher := w.(http.Flusher)
		for _, ev := range events {
			line, _ := json.Marshal(ev)
			line = append(line, '\n')
			for len(line) > 0 {
				n := min(7, len(line))
				if _, err := w.Write(line[:n]); err != nil {
					return
				}
				flusher.Flush()
				line = line[n:]
			}
			if gate != nil && ev["event"] == "audio" {
				select {
				case <-gate:
				case <-r.Context().Done():
					return
				}
				gate = nil
			}
		}
	}))
	t.Cleanup(s.Close)
	return s
}

func audioEvent(data []byte) map[string]any {
	return map[string]any{"event": "audio", "audio": base64.StdEncoding.EncodeToString(data)}
}

func doubaoEvents(chunks ...[]byte) []map[string]any {
	events := []map[string]any{{"event": "ready", "session_id": "sess-1"}}
	for _, chunk := range chunks {
		events = append(events, audioEvent(chunk))
	}
	events = append(events,
		map[string]any{"event": "alignment", "text": "hi", "words": []any{}, "phonemes": []any{}},
		map[string]any{"event": "final", "is_final": true, "reason": "TTS_STREAM_FINAL_REASON_CLOSED"},
	)
	return events
}

var uuidPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func TestClientSpeechDoubaoMapping(t *testing.T) {
	audio1, audio2 := []byte("ID3\x04first-"), []byte("second")
	gate := make(chan struct{})
	server := newDoubaoSpeechServer(t, http.StatusOK, doubaoEvents(audio1, audio2), gate)

	options := structs.JSONMap{
		"language_code":  "zh-CN",
		"output_format":  map[string]any{"bit_rate": 160000},
		"voice_settings": map[string]any{"volume": 1.5, "pitch": 3},
	}
	original, _ := json.Marshal(options)

	client := New(Config{DoubaoSpeechAPIKey: "doubao-key", DoubaoSpeechAPIBase: server.URL + "/"})
	// The server holds the stream after the first audio until gate closes, so
	// a Speech that waited for the whole clip would time out here.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	resp, err := client.Speech(ctx,
		WithSpeechProvider("doubao_speech"),
		WithSpeechInput("你好, uniai"),
		WithSpeechVoice("multi_female_tuanzi_v3_uranus_bigtts"),
		WithSpeechSpeed(1.2),
		WithSpeechInstructions(" 温柔自然 "),
		WithSpeechOptions(SpeechOptions{Doubao: options}),
	)
	if err != nil {
		t.Fatalf("Speech: %v", err)
	}
	// Speech returned while the server still holds the rest of the stream.
	close(gate)

	if resp.Format != SpeechFormatMP3 || resp.MIMEType != "audio/mpeg" || resp.SampleRate != 24000 ||
		resp.Model != "doubao-seed-tts-3.0" || resp.InputCharacters != 9 {
		t.Fatalf("result = %+v", resp)
	}
	data, err := resp.Bytes()
	if err != nil {
		t.Fatalf("Bytes: %v", err)
	}
	if want := string(audio1) + string(audio2); string(data) != want {
		t.Fatalf("audio = %q, want %q", data, want)
	}
	if resp.Usage() != nil || resp.Transcript() != "" {
		t.Errorf("usage = %+v, transcript = %q", resp.Usage(), resp.Transcript())
	}

	got := server.lastRequest()
	if got.Method != http.MethodPost || got.Path != "/api/v3/text-to-speech/multi_female_tuanzi_v3_uranus_bigtts/streaming" {
		t.Errorf("request = %s %s", got.Method, got.Path)
	}
	if got.APIKey != "doubao-key" || got.ContentType != "application/json" || !uuidPattern.MatchString(got.RequestID) {
		t.Errorf("headers: key %q, content type %q, request id %q", got.APIKey, got.ContentType, got.RequestID)
	}
	want := map[string]any{
		"text":          "你好, uniai",
		"model_id":      "doubao-seed-tts-3.0",
		"language_code": "zh-CN",
		"output_format": map[string]any{"format": "mp3", "bit_rate": float64(160000)},
		"voice_settings": map[string]any{
			"speed":        1.2,
			"instructions": []any{"温柔自然"},
			"volume":       1.5,
			"pitch":        float64(3),
		},
	}
	if !reflect.DeepEqual(got.Body, want) {
		t.Errorf("body = %#v\nwant %#v", got.Body, want)
	}
	if after, _ := json.Marshal(options); string(after) != string(original) {
		t.Errorf("caller options changed: %s, was %s", after, original)
	}
}

func TestClientSpeechDoubaoMinimalBody(t *testing.T) {
	server := newDoubaoSpeechServer(t, http.StatusOK, doubaoEvents([]byte{1}), nil)
	client := New(Config{DoubaoSpeechAPIKey: "k", DoubaoSpeechAPIBase: server.URL})
	resp, err := client.Speech(context.Background(),
		WithSpeechProvider("doubao_speech"),
		WithSpeechModel("doubao-seed-tts-3.0-custom"),
		WithSpeechInput("hi"),
		WithSpeechVoice("voice/with space"),
	)
	if err != nil {
		t.Fatalf("Speech: %v", err)
	}
	if _, err := resp.Bytes(); err != nil {
		t.Fatalf("Bytes: %v", err)
	}
	got := server.lastRequest()
	if got.Path != "/api/v3/text-to-speech/voice%2Fwith%20space/streaming" {
		t.Errorf("path = %s", got.Path)
	}
	want := map[string]any{
		"text":          "hi",
		"model_id":      "doubao-seed-tts-3.0-custom",
		"output_format": map[string]any{"format": "mp3"},
	}
	if !reflect.DeepEqual(got.Body, want) {
		t.Errorf("body = %#v", got.Body)
	}
	if resp.Model != "doubao-seed-tts-3.0-custom" {
		t.Errorf("model = %q", resp.Model)
	}
}

func TestClientSpeechDoubaoFormats(t *testing.T) {
	cases := []struct {
		format     string
		options    structs.JSONMap
		wantFormat string
		wantBody   string
		mimeType   string
		sampleRate int
	}{
		{format: "", wantFormat: SpeechFormatMP3, wantBody: "mp3", mimeType: "audio/mpeg", sampleRate: 24000},
		{format: SpeechFormatMP3, wantFormat: SpeechFormatMP3, wantBody: "mp3", mimeType: "audio/mpeg", sampleRate: 24000},
		{format: "OGG_OPUS", wantFormat: SpeechFormatOGGOpus, wantBody: "ogg_opus", mimeType: "audio/ogg", sampleRate: 48000},
		{format: SpeechFormatPCM, wantFormat: SpeechFormatPCM, wantBody: "pcm", mimeType: "audio/pcm", sampleRate: 24000},
		{
			format:     SpeechFormatPCM,
			options:    structs.JSONMap{"output_format": map[string]any{"sample_rate": 16000}},
			wantFormat: SpeechFormatPCM, wantBody: "pcm", mimeType: "audio/pcm", sampleRate: 16000,
		},
	}
	server := newDoubaoSpeechServer(t, http.StatusOK, doubaoEvents([]byte{1, 2}), nil)
	client := New(Config{DoubaoSpeechAPIKey: "k", DoubaoSpeechAPIBase: server.URL})
	for _, tc := range cases {
		resp, err := client.Speech(context.Background(),
			WithSpeechProvider("doubao_speech"),
			WithSpeechInput("hi"),
			WithSpeechVoice("v"),
			WithSpeechFormat(tc.format),
			WithSpeechOptions(SpeechOptions{Doubao: tc.options}),
		)
		if err != nil {
			t.Fatalf("format %q: %v", tc.format, err)
		}
		if _, err := resp.Bytes(); err != nil {
			t.Fatalf("format %q: Bytes: %v", tc.format, err)
		}
		if resp.Format != tc.wantFormat || resp.MIMEType != tc.mimeType || resp.SampleRate != tc.sampleRate {
			t.Errorf("format %q: result = %+v", tc.format, resp)
		}
		outputFormat, _ := server.lastRequest().Body["output_format"].(map[string]any)
		if outputFormat["format"] != tc.wantBody {
			t.Errorf("format %q: output_format = %v", tc.format, outputFormat)
		}
	}

	before := server.requests.Load()
	for _, format := range []string{SpeechFormatWAV, SpeechFormatPCMU, SpeechFormatPCMA, "opus", "aac", "flac"} {
		_, err := client.Speech(context.Background(), WithSpeechProvider("doubao_speech"), WithSpeechInput("hi"), WithSpeechVoice("v"), WithSpeechFormat(format))
		if !errors.Is(err, ErrUnsupportedSpeechFormat) {
			t.Errorf("format %s: err = %v", format, err)
		}
	}
	if server.requests.Load() != before {
		t.Error("an unsupported format reached the server")
	}
}

func TestClientSpeechDoubaoRejectsRequests(t *testing.T) {
	server := newDoubaoSpeechServer(t, http.StatusOK, doubaoEvents([]byte{1}), nil)
	client := New(Config{DoubaoSpeechAPIKey: "k", DoubaoSpeechAPIBase: server.URL})
	base := []SpeechOption{WithSpeechProvider("doubao_speech"), WithSpeechInput("hi"), WithSpeechVoice("v")}

	conflicts := map[string]structs.JSONMap{
		"text":                        {"text": "other"},
		"ssml":                        {"ssml": "<speak>hi</speak>"},
		"model_id":                    {"model_id": "doubao-seed-tts-3.0"},
		"output_format.format":        {"output_format": map[string]any{"format": "pcm"}},
		"voice_settings.speed":        {"voice_settings": map[string]any{"speed": 1.0}},
		"voice_settings.instructions": {"voice_settings": map[string]any{"instructions": []any{"x"}}},
		"output_format":               {"output_format": "mp3"},
		"voice_settings":              {"voice_settings": []any{1}},
	}
	for name, options := range conflicts {
		original, _ := json.Marshal(options)
		_, err := client.Speech(context.Background(), append(base, WithSpeechOptions(SpeechOptions{Doubao: options}))...)
		if err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%s: err = %v", name, err)
		}
		if after, _ := json.Marshal(options); string(after) != string(original) {
			t.Errorf("%s: caller options changed: %s", name, after)
		}
	}

	if _, err := client.Speech(context.Background(), WithSpeechProvider("doubao_speech"), WithSpeechInput("hi")); err == nil || !strings.Contains(err.Error(), "voice") {
		t.Errorf("empty voice: err = %v", err)
	}
	if _, err := client.Speech(context.Background(), WithSpeechProvider("doubao_speech"), WithSpeechVoice("v"), WithSpeechInput("  ")); err == nil {
		t.Error("empty input accepted")
	}
	if n := server.requests.Load(); n != 0 {
		t.Errorf("%d rejected requests reached the server", n)
	}

	// Documented ranges are enforced for the official host only. These
	// requests fail before any network access.
	official := New(Config{DoubaoSpeechAPIKey: "k"})
	invalid := map[string][]SpeechOption{
		"speed":  {WithSpeechSpeed(2.5)},
		"volume": {WithSpeechOptions(SpeechOptions{Doubao: structs.JSONMap{"voice_settings": map[string]any{"volume": 0.1}}})},
		"pitch":  {WithSpeechOptions(SpeechOptions{Doubao: structs.JSONMap{"voice_settings": map[string]any{"pitch": 13}}})},
		"10000":  {WithSpeechInput(strings.Repeat("字", 10001))},
	}
	for name, opts := range invalid {
		_, err := official.Speech(context.Background(), append(append([]SpeechOption{}, base...), opts...)...)
		if err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("official %s: err = %v", name, err)
		}
	}
	resp, err := client.Speech(context.Background(), append(base, WithSpeechSpeed(2.5))...)
	if err != nil {
		t.Fatalf("custom host speed 2.5: %v", err)
	}
	if _, err := resp.Bytes(); err != nil {
		t.Fatalf("Bytes: %v", err)
	}
}

func TestClientSpeechDoubaoErrorsBeforeAudio(t *testing.T) {
	cases := map[string]struct {
		status int
		events []map[string]any
		check  func(t *testing.T, err *DoubaoSpeechError)
	}{
		"http error": {
			status: http.StatusUnauthorized,
			events: []map[string]any{{"event": "error", "error": map[string]any{
				"type": "authentication_error", "code": "invalid_api_key", "message": "bad key", "param": nil, "request_id": "req-1",
			}}},
			check: func(t *testing.T, err *DoubaoSpeechError) {
				if err.StatusCode != 401 || err.Type != "authentication_error" || err.Code != "invalid_api_key" || err.Message != "bad key" || err.RequestID != "req-1" {
					t.Errorf("err = %+v", err)
				}
			},
		},
		"validation error": {
			status: http.StatusBadRequest,
			events: []map[string]any{{"event": "error", "error": map[string]any{
				"type": "validation_error", "code": "invalid_voice_settings", "message": "bad", "param": "voice_settings.volume",
			}}},
			check: func(t *testing.T, err *DoubaoSpeechError) {
				if err.StatusCode != 400 || err.Param != "voice_settings.volume" || !uuidPattern.MatchString(err.RequestID) {
					t.Errorf("err = %+v", err)
				}
			},
		},
		"error event in stream": {
			status: http.StatusOK,
			events: []map[string]any{
				{"event": "ready", "session_id": "s"},
				{"event": "error", "error": map[string]any{"type": "internal_error", "code": "internal_error", "message": "boom"}},
			},
			check: func(t *testing.T, err *DoubaoSpeechError) {
				if err.StatusCode != 200 || err.Code != "internal_error" {
					t.Errorf("err = %+v", err)
				}
			},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			server := newDoubaoSpeechServer(t, tc.status, tc.events, nil)
			client := New(Config{DoubaoSpeechAPIKey: "k", DoubaoSpeechAPIBase: server.URL})
			resp, err := client.Speech(context.Background(), WithSpeechProvider("doubao_speech"), WithSpeechInput("hi"), WithSpeechVoice("v"))
			if resp != nil {
				t.Fatalf("resp = %+v", resp)
			}
			var speechErr *DoubaoSpeechError
			if !errors.As(err, &speechErr) {
				t.Fatalf("err = %v (%T)", err, err)
			}
			tc.check(t, speechErr)
		})
	}

	t.Run("plain error body", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "upstream unavailable", http.StatusBadGateway)
		}))
		defer server.Close()
		client := New(Config{DoubaoSpeechAPIKey: "k", DoubaoSpeechAPIBase: server.URL})
		_, err := client.Speech(context.Background(), WithSpeechProvider("doubao_speech"), WithSpeechInput("hi"), WithSpeechVoice("v"))
		var speechErr *DoubaoSpeechError
		if !errors.As(err, &speechErr) || speechErr.StatusCode != 502 || !strings.Contains(err.Error(), "upstream unavailable") {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestClientSpeechDoubaoErrorMidStream(t *testing.T) {
	first := []byte("first-audio")
	server := newDoubaoSpeechServer(t, http.StatusOK, []map[string]any{
		{"event": "ready", "session_id": "s"},
		audioEvent(first),
		{"event": "error", "error": map[string]any{"type": "internal_error", "code": "internal_error", "message": "boom"}},
	}, nil)
	client := New(Config{DoubaoSpeechAPIKey: "k", DoubaoSpeechAPIBase: server.URL})
	resp, err := client.Speech(context.Background(), WithSpeechProvider("doubao_speech"), WithSpeechInput("hi"), WithSpeechVoice("v"))
	if err != nil {
		t.Fatalf("Speech: %v", err)
	}
	data, err := io.ReadAll(resp.Audio)
	var speechErr *DoubaoSpeechError
	if !errors.As(err, &speechErr) || speechErr.Code != "internal_error" {
		t.Fatalf("read err = %v", err)
	}
	if string(data) != string(first) {
		t.Errorf("audio before the error = %q", data)
	}
	if err := resp.Wait(); !errors.As(err, &speechErr) {
		t.Errorf("Wait = %v", err)
	}
	if _, err := resp.Bytes(); err == nil {
		t.Error("Bytes succeeded after a failed stream")
	}
}

func TestClientSpeechDoubaoTruncatedStream(t *testing.T) {
	server := newDoubaoSpeechServer(t, http.StatusOK, []map[string]any{
		{"event": "ready", "session_id": "s"},
		audioEvent([]byte{1, 2, 3}),
	}, nil)
	client := New(Config{DoubaoSpeechAPIKey: "k", DoubaoSpeechAPIBase: server.URL})
	resp, err := client.Speech(context.Background(), WithSpeechProvider("doubao_speech"), WithSpeechInput("hi"), WithSpeechVoice("v"))
	if err != nil {
		t.Fatalf("Speech: %v", err)
	}
	if _, err := resp.Bytes(); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("Bytes err = %v", err)
	}
}

func TestClientSpeechDoubaoCloseEarly(t *testing.T) {
	gate := make(chan struct{})
	defer close(gate)
	server := newDoubaoSpeechServer(t, http.StatusOK, doubaoEvents([]byte{1}, []byte{2}), gate)
	client := New(Config{DoubaoSpeechAPIKey: "k", DoubaoSpeechAPIBase: server.URL})
	resp, err := client.Speech(context.Background(), WithSpeechProvider("doubao_speech"), WithSpeechInput("hi"), WithSpeechVoice("v"))
	if err != nil {
		t.Fatalf("Speech: %v", err)
	}
	buf := make([]byte, 1)
	if _, err := io.ReadFull(resp.Audio, buf); err != nil || buf[0] != 1 {
		t.Fatalf("first byte = %v, %v", buf, err)
	}
	if err := resp.Audio.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := resp.Wait(); err == nil {
		t.Error("Wait = nil after closing early")
	}
}
