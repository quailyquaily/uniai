package minimax

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/quailyquaily/uniai/jsonmap"
)

func chunkJSON(audio []byte, status int, statusCode int, statusMsg, traceID string, extra map[string]any) map[string]any {
	m := map[string]any{
		"data": map[string]any{
			"audio":  hex.EncodeToString(audio),
			"status": status,
		},
		"base_resp": map[string]any{
			"status_code": statusCode,
			"status_msg":  statusMsg,
		},
	}
	if traceID != "" {
		m["trace_id"] = traceID
	}
	if extra != nil {
		m["extra_info"] = extra
	}
	return m
}

func TestSpeakHexDecodeOrderAndStreaming(t *testing.T) {
	part1 := []byte("ID3\x04hello-")
	part2 := []byte("minimax-")
	part3 := []byte("speech!")

	for _, mode := range []string{"ndjson", "sse"} {
		t.Run(mode, func(t *testing.T) {
			gate := make(chan struct{})
			var (
				gotAuth string
				gotPath string
				gotBody map[string]any
				mu      sync.Mutex
			)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Errorf("decode request body: %v", err)
				}
				mu.Lock()
				gotAuth = r.Header.Get("Authorization")
				gotPath = r.URL.Path
				gotBody = body
				mu.Unlock()

				w.Header().Set("Content-Type", "text/event-stream")
				flusher := w.(http.Flusher)

				chunks := []map[string]any{
					chunkJSON(part1, 1, 0, "success", "trace-1", nil),
					chunkJSON(part2, 1, 0, "success", "trace-1", nil),
					chunkJSON(part3, 2, 0, "success", "trace-1", map[string]any{
						"usage_characters": 42,
						"audio_length":     2500,
					}),
				}
				for i, ch := range chunks {
					b, _ := json.Marshal(ch)
					var frame []byte
					if mode == "sse" {
						frame = append([]byte("data: "), b...)
						frame = append(frame, '\n', '\n')
					} else {
						frame = append(b, '\n')
					}
					// Write in small HTTP chunks to verify multi-read parsing.
					for len(frame) > 0 {
						n := min(11, len(frame))
						if _, err := w.Write(frame[:n]); err != nil {
							return
						}
						flusher.Flush()
						frame = frame[n:]
					}
					if i == 0 {
						select {
						case <-gate:
						case <-r.Context().Done():
							return
						}
					}
				}
			}))
			defer server.Close()

			opts := jsonmap.JSONMap{
				"language_boost": "Chinese",
				"voice_setting":  map[string]any{"vol": 1.2, "pitch": 1},
				"audio_setting":  map[string]any{"sample_rate": 24000, "bitrate": 128000},
			}
			origOpts, _ := json.Marshal(opts)

			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()

			// Speak must return after part1 arrives even though gate is still open.
			stream, err := Speak(ctx, "mm-key", server.URL+"/", SpeechParams{
				Model:   "speech-2.8-turbo",
				Input:   "hello world",
				Voice:   "English_expressive_narrator",
				Format:  SpeechFormatMP3,
				Speed:   1.1,
				Options: opts,
			})
			if err != nil {
				t.Fatalf("Speak: %v", err)
			}
			// Before stream finishes, Usage() is nil.
			if stream.Usage() != nil {
				t.Fatalf("usage before done = %+v, want nil", stream.Usage())
			}
			close(gate)

			got, err := io.ReadAll(stream.Audio)
			if err != nil {
				t.Fatalf("ReadAll: %v", err)
			}
			if err := stream.Wait(); err != nil {
				t.Fatalf("Wait: %v", err)
			}
			wantAudio := string(part1) + string(part2) + string(part3)
			if string(got) != wantAudio {
				t.Fatalf("audio = %q, want %q", got, wantAudio)
			}
			if stream.Model != "speech-2.8-turbo" || stream.SampleRate != 24000 || stream.TraceID != "trace-1" {
				t.Fatalf("stream metadata = model:%q rate:%d trace:%q", stream.Model, stream.SampleRate, stream.TraceID)
			}
			u := stream.Usage()
			if u == nil || u.Characters != 42 || u.Seconds != 2.5 {
				t.Fatalf("usage = %+v, want characters=42 seconds=2.5", u)
			}

			mu.Lock()
			defer mu.Unlock()
			if gotAuth != "Bearer mm-key" || gotPath != "/v1/t2a_v2" {
				t.Fatalf("auth=%q path=%q", gotAuth, gotPath)
			}
			if gotBody["model"] != "speech-2.8-turbo" || gotBody["text"] != "hello world" || gotBody["stream"] != true {
				t.Fatalf("body = %#v", gotBody)
			}
			vs, _ := gotBody["voice_setting"].(map[string]any)
			if vs["voice_id"] != "English_expressive_narrator" || vs["speed"] != 1.1 || vs["vol"] != 1.2 {
				t.Fatalf("voice_setting = %#v", vs)
			}
			as, _ := gotBody["audio_setting"].(map[string]any)
			if as["format"] != "mp3" || as["sample_rate"] != float64(24000) || as["bitrate"] != float64(128000) {
				t.Fatalf("audio_setting = %#v", as)
			}
			so, _ := gotBody["stream_options"].(map[string]any)
			if so["exclude_aggregated_audio"] != true {
				t.Fatalf("stream_options = %#v", so)
			}
			afterOpts, _ := json.Marshal(opts)
			if string(origOpts) != string(afterOpts) {
				t.Fatalf("caller options mutated: %s -> %s", origOpts, afterOpts)
			}
		})
	}
}

func TestSpeakFirstFrameBaseRespError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"trace_id": "trace-first-err",
			"base_resp": map[string]any{
				"status_code": 1004,
				"status_msg":  "invalid api key",
			},
		})
	}))
	defer server.Close()

	_, err := Speak(context.Background(), "k", server.URL, SpeechParams{Input: "hi"})
	var se *SpeechError
	if !errors.As(err, &se) {
		t.Fatalf("err = %T (%v), want *SpeechError", err, err)
	}
	if se.StatusCode != 1004 || se.TraceID != "trace-first-err" || se.Message != "invalid api key" {
		t.Fatalf("SpeechError = %+v", se)
	}
	if !strings.Contains(se.Error(), "1004") || !strings.Contains(se.Error(), "trace-first-err") {
		t.Errorf("Error() = %q", se.Error())
	}
}

func TestSpeakHTTPError(t *testing.T) {
	t.Run("json body", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"trace_id":  "t-401",
				"base_resp": map[string]any{"status_code": 1004, "status_msg": "unauthorized"},
			})
		}))
		defer server.Close()

		_, err := Speak(context.Background(), "k", server.URL, SpeechParams{Input: "hi"})
		var se *SpeechError
		if !errors.As(err, &se) || se.HTTPStatus != 401 || se.StatusCode != 1004 || se.TraceID != "t-401" || se.Message != "unauthorized" {
			t.Fatalf("err = %#v", err)
		}
	})

	t.Run("plain body", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Trace-Id", "hdr-500")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, "upstream failure")
		}))
		defer server.Close()

		_, err := Speak(context.Background(), "k", server.URL, SpeechParams{Input: "hi"})
		var se *SpeechError
		if !errors.As(err, &se) || se.HTTPStatus != 500 || se.StatusCode != 500 || se.TraceID != "hdr-500" || se.Message != "upstream failure" {
			t.Fatalf("err = %#v", err)
		}
	})
}

func TestSpeakMidStreamBaseRespError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		flusher := w.(http.Flusher)
		_ = json.NewEncoder(w).Encode(chunkJSON([]byte("chunk1"), 1, 0, "success", "t-mid", nil))
		flusher.Flush()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"trace_id": "t-mid",
			"base_resp": map[string]any{
				"status_code": 1008,
				"status_msg":  "insufficient balance",
			},
		})
		flusher.Flush()
	}))
	defer server.Close()

	stream, err := Speak(context.Background(), "k", server.URL, SpeechParams{Input: "hi"})
	if err != nil {
		t.Fatalf("Speak: %v", err)
	}
	data, readErr := io.ReadAll(stream.Audio)
	if string(data) != "chunk1" {
		t.Errorf("data = %q, want chunk1", data)
	}
	var se *SpeechError
	if !errors.As(readErr, &se) || se.StatusCode != 1008 || se.TraceID != "t-mid" || se.Message != "insufficient balance" {
		t.Fatalf("readErr = %#v, want *SpeechError 1008", readErr)
	}
	waitErr := stream.Wait()
	if !errors.As(waitErr, &se) || se.StatusCode != 1008 {
		t.Fatalf("waitErr = %#v, want same *SpeechError", waitErr)
	}
}

func TestSpeakTruncatedStream(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(chunkJSON([]byte("partial"), 1, 0, "success", "t-trunc", nil))
		// Close without status == 2.
	}))
	defer server.Close()

	stream, err := Speak(context.Background(), "k", server.URL, SpeechParams{Input: "hi"})
	if err != nil {
		t.Fatalf("Speak: %v", err)
	}
	data, readErr := io.ReadAll(stream.Audio)
	if string(data) != "partial" {
		t.Errorf("data = %q", data)
	}
	if !errors.Is(readErr, io.ErrUnexpectedEOF) {
		t.Fatalf("readErr = %v, want io.ErrUnexpectedEOF", readErr)
	}
	if !errors.Is(stream.Wait(), io.ErrUnexpectedEOF) {
		t.Fatalf("waitErr = %v, want io.ErrUnexpectedEOF", stream.Wait())
	}
}

func TestSpeakCancelAndCloseEarly(t *testing.T) {
	t.Run("close early", func(t *testing.T) {
		block := make(chan struct{})
		defer close(block)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			flusher := w.(http.Flusher)
			_ = json.NewEncoder(w).Encode(chunkJSON([]byte("first"), 1, 0, "success", "", nil))
			flusher.Flush()
			select {
			case <-block:
			case <-r.Context().Done():
			}
		}))
		defer server.Close()

		stream, err := Speak(context.Background(), "k", server.URL, SpeechParams{Input: "hi"})
		if err != nil {
			t.Fatalf("Speak: %v", err)
		}
		if err := stream.Audio.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		select {
		case <-stream.Done():
		case <-time.After(3 * time.Second):
			t.Fatal("stream did not finish after Audio.Close()")
		}
		if stream.Wait() == nil {
			t.Fatal("expected error after closing stream early")
		}
	})

	t.Run("context cancel", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			flusher := w.(http.Flusher)
			_ = json.NewEncoder(w).Encode(chunkJSON([]byte("first"), 1, 0, "success", "", nil))
			flusher.Flush()
			<-r.Context().Done()
		}))
		defer server.Close()

		ctx, cancel := context.WithCancel(context.Background())
		stream, err := Speak(ctx, "k", server.URL, SpeechParams{Input: "hi"})
		if err != nil {
			t.Fatalf("Speak: %v", err)
		}
		buf := make([]byte, 5)
		if _, err := io.ReadFull(stream.Audio, buf); err != nil {
			t.Fatalf("ReadFull: %v", err)
		}
		cancel()
		_, readErr := io.ReadAll(stream.Audio)
		if !errors.Is(readErr, context.Canceled) {
			t.Fatalf("readErr = %v, want context.Canceled", readErr)
		}
		if !errors.Is(stream.Wait(), context.Canceled) {
			t.Fatalf("waitErr = %v, want context.Canceled", stream.Wait())
		}
	})
}

func TestSpeakPreflightAndValidation(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_ = json.NewEncoder(w).Encode(chunkJSON([]byte("ok"), 2, 0, "success", "", nil))
	}))
	defer server.Close()

	// Missing API key.
	if _, err := Speak(context.Background(), "  ", server.URL, SpeechParams{Input: "hi"}); !errors.Is(err, ErrMissingAPIKey) {
		t.Fatalf("missing key err = %v, want ErrMissingAPIKey", err)
	}
	// Empty input.
	if _, err := Speak(context.Background(), "k", server.URL, SpeechParams{Input: "   "}); err == nil {
		t.Fatal("empty input accepted")
	}
	// 10,001 characters rejected before any request (multi-byte runes counted as runes).
	tooLong := strings.Repeat("你", maxSpeechTextChars+1)
	if _, err := Speak(context.Background(), "k", server.URL, SpeechParams{Input: tooLong}); err == nil || !strings.Contains(err.Error(), "10000") {
		t.Fatalf("too long err = %v", err)
	}
	if hits.Load() != 0 {
		t.Fatalf("preflight failures sent %d HTTP requests", hits.Load())
	}

	// Exactly 10,000 characters is allowed.
	exact := strings.Repeat("你", maxSpeechTextChars)
	stream, err := Speak(context.Background(), "k", server.URL, SpeechParams{Input: exact})
	if err != nil {
		t.Fatalf("exact 10000 chars: %v", err)
	}
	_, _ = io.ReadAll(stream.Audio)
	_ = stream.Wait()
	if hits.Load() != 1 {
		t.Fatalf("hits = %d, want 1", hits.Load())
	}
}

func TestSpeakFormatTableAndOptionsConflicts(t *testing.T) {
	for _, format := range []string{"", SpeechFormatMP3, SpeechFormatPCM, SpeechFormatWAV, SpeechFormatFLAC} {
		body, model, rate, err := buildSpeechBody(SpeechParams{Input: "hi", Format: format})
		if err != nil {
			t.Fatalf("format %q: %v", format, err)
		}
		wantFormat := format
		if wantFormat == "" {
			wantFormat = SpeechFormatMP3
		}
		if model != DefaultSpeechModel || rate != DefaultSampleRate {
			t.Errorf("format %q: model=%q rate=%d", format, model, rate)
		}
		as := body["audio_setting"].(map[string]any)
		if as["format"] != wantFormat || as["sample_rate"] != DefaultSampleRate {
			t.Errorf("format %q: audio_setting=%#v", format, as)
		}
	}

	if _, _, _, err := buildSpeechBody(SpeechParams{Input: "hi", Format: "ogg_opus"}); err == nil {
		t.Error("unsupported format ogg_opus accepted")
	}

	conflicts := []jsonmap.JSONMap{
		{"model": "x"},
		{"text": "x"},
		{"stream": false},
		{"output_format": "url"},
		{"voice_setting": map[string]any{"voice_id": "v"}},
		{"voice_setting": map[string]any{"speed": 1.2}},
		{"audio_setting": map[string]any{"format": "wav"}},
		{"audio_setting": map[string]any{"sample_rate": 0}},
		{"audio_setting": map[string]any{"sample_rate": 16000.5}},
		{"voice_setting": "not-an-object"},
	}
	for _, opt := range conflicts {
		if _, _, _, err := buildSpeechBody(SpeechParams{Input: "hi", Options: opt}); err == nil {
			t.Errorf("option %#v accepted, want error", opt)
		}
	}
}

func TestSameOriginClientRedirectPolicy(t *testing.T) {
	origin, _ := url.Parse("https://api.minimax.io:443/v1/t2a_v2")
	redirect := func(client *http.Client, target string, hops int) error {
		next, err := http.NewRequest(http.MethodPost, target, nil)
		if err != nil {
			t.Fatal(err)
		}
		return client.CheckRedirect(next, make([]*http.Request, hops))
	}

	client := sameOriginClient(&http.Client{}, origin)
	for _, bad := range []string{
		"https://evil.example.com:443/v1/t2a_v2",
		"http://api.minimax.io:443/v1/t2a_v2",
		"https://api.minimax.io:8443/v1/t2a_v2",
		"https://user:pass@api.minimax.io:443/v1/t2a_v2",
	} {
		if err := redirect(client, bad, 1); err == nil || !strings.Contains(err.Error(), "configured origin") {
			t.Errorf("%s: err = %v", bad, err)
		}
	}
	if err := redirect(client, "https://API.MINIMAX.IO:443/v1/other", 1); err != nil {
		t.Errorf("same origin redirect failed: %v", err)
	}
	if err := redirect(client, "https://api.minimax.io:443/v1/other", 10); err == nil {
		t.Error("expected redirect limit error")
	}

	// End-to-end redirect test with httptest.
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("request followed cross-origin redirect and leaked credentials")
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/v1/t2a_v2", http.StatusTemporaryRedirect)
	}))
	defer redirector.Close()

	_, err := Speak(context.Background(), "secret-key", redirector.URL, SpeechParams{Input: "hi"})
	if err == nil || !strings.Contains(err.Error(), "configured origin") {
		t.Fatalf("cross-origin redirect err = %v, want origin pinning error", err)
	}
}

func TestIsOfficialBase(t *testing.T) {
	hostCases := map[string]bool{
		"api.minimax.io":           true,
		"api.minimaxi.com":         true,
		"api.minimax.cn":           true,
		"API.MINIMAX.IO":           true,
		"API.MINIMAXI.COM.":        true,
		"api.minimax.cn.":          true,
		"api.minimax.io..":         false,
		"proxy.example.com":        false,
		"api.minimax.io.evil.test": false,
		"":                         false,
	}
	for host, want := range hostCases {
		if got := IsOfficialHost(host); got != want {
			t.Errorf("IsOfficialHost(%q) = %v, want %v", host, got, want)
		}
	}

	cases := map[string]bool{
		"":                                            true,
		"   ":                                         true,
		"https://API.MINIMAX.IO:443/":                 true,
		"https://API.MINIMAX.IO:443/anthropic/":       true,
		"https://API.MINIMAX.IO:443/ANTHROPIC/":       true,
		"https://api.minimax.io.":                     true,
		"https://api.minimaxi.com.:443/v1":            true,
		"https://api.minimaxi.com.:443/V1":            true,
		"https://API.MINIMAX.CN./anthropic/v1/":       true,
		"https://API.MINIMAX.CN./ANTHROPIC/V1/":       true,
		"http://api.minimax.io":                       false,
		"http://api.minimaxi.com":                     false,
		"http://api.minimax.cn":                       false,
		"https://api.minimax.io:8443":                 false,
		"https://api.minimax.cn:8443/anthropic":       false,
		"https://api.minimax.io/proxy":                false,
		"https://api.minimaxi.com/proxy":              false,
		"https://api.minimax.cn/proxy":                false,
		"https://api.minimax.io/Proxy/ANTHROPIC/V1":   false,
		"https://api.minimax.cn/Proxy/ANTHROPIC/V1":   false,
		"https://api.minimax.io/Proxy/ANTHROPIC":      false,
		"https://api.minimax.io/Proxy/V1":             false,
		"https://api.minimax.io/%2F":                  false,
		"https://api.minimax.io/anthropic%2Fv1":       false,
		"https://api.minimax.io/anthropic/v1/extra":   false,
		"https://api.minimaxi.com/anthropic/v1/extra": false,
		"https://api.minimax.cn/anthropic/v1/extra":   false,
		"https://api.minimax.io/anthropic/anthropic":  false,
		"https://api.minimax.io/ANTHROPIC/ANTHROPIC":  false,
		"https://user:pass@api.minimax.io":            false,
		"https://api.minimax.io?a=1":                  false,
		"https://api.minimax.io?":                     false,
		"https://api.minimax.io#frag":                 false,
		"https://proxy.example.com":                   false,
		"https://proxy.example.com/anthropic":         false,
		"https://proxy.example/custom/anthropic":      false,
		"https://proxy.example/tenant%2Fabc":          false,
		"https://api.minimax.io.evil.test":            false,
	}
	for _, host := range []string{"api.minimax.io", "api.minimaxi.com", "api.minimax.cn"} {
		for _, suffix := range []string{
			"", "/",
			"/anthropic", "/anthropic/",
			"/ANTHROPIC", "/Anthropic/",
			"/anthropic/v1", "/anthropic/v1/",
			"/ANTHROPIC/V1", "/Anthropic/v1/", "/anthropic/V1",
			"/v1", "/v1/",
			"/V1", "/V1/",
		} {
			cases["https://"+host+suffix] = true
		}
	}
	for base, want := range cases {
		if got := isOfficialBase(base); got != want {
			t.Errorf("isOfficialBase(%q) = %v, want %v", base, got, want)
		}
	}
}

func TestSpeakNoAudioAndInvalidChunk(t *testing.T) {
	t.Run("no audio", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(chunkJSON(nil, 2, 0, "success", "", nil))
		}))
		defer server.Close()
		if _, err := Speak(context.Background(), "k", server.URL, SpeechParams{Input: "hi"}); !errors.Is(err, errSpeechNoAudio) {
			t.Fatalf("err = %v, want errSpeechNoAudio", err)
		}
	})

	t.Run("missing base_resp", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, `{"data":{"audio":"6162","status":2}}`+"\n")
		}))
		defer server.Close()
		if _, err := Speak(context.Background(), "k", server.URL, SpeechParams{Input: "hi"}); err == nil || !strings.Contains(err.Error(), "base_resp") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("bad hex", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, `{"data":{"audio":"zzzz","status":2},"base_resp":{"status_code":0}}`+"\n")
		}))
		defer server.Close()
		if _, err := Speak(context.Background(), "k", server.URL, SpeechParams{Input: "hi"}); err == nil || !strings.Contains(err.Error(), "hex") {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestEndpointURLNormalization(t *testing.T) {
	type urlCase struct {
		base   string
		origin string // expected prefix before speechPath / asrPath
	}
	valid := []urlCase{
		{"", "https://api.minimax.io"},
		{"   ", "https://api.minimax.io"},
		// Custom proxy paths are never rewritten (only trailing slashes are trimmed).
		{"https://proxy.example", "https://proxy.example"},
		{"https://proxy.example/", "https://proxy.example"},
		{"https://proxy.example/anthropic", "https://proxy.example/anthropic"},
		{"https://proxy.example/custom/anthropic", "https://proxy.example/custom/anthropic"},
		{"https://proxy.example/custom/anthropic/", "https://proxy.example/custom/anthropic"},
		{"https://proxy.example.com/prefix/anthropic", "https://proxy.example.com/prefix/anthropic"},
		{"https://proxy.example.com/prefix/anthropic/", "https://proxy.example.com/prefix/anthropic"},
		{"https://proxy.example.com/prefix/anthropic/v1", "https://proxy.example.com/prefix/anthropic/v1"},
		{"https://proxy.example.com/prefix/v1", "https://proxy.example.com/prefix/v1"},
		{"https://proxy.example.com/myanthropic", "https://proxy.example.com/myanthropic"},
		{"https://proxy.example.com/myanthropic/", "https://proxy.example.com/myanthropic"},
		{"https://proxy.example.com/custom", "https://proxy.example.com/custom"},
		{"https://proxy.example.com/custom/", "https://proxy.example.com/custom"},
		{"https://proxy.example.com/mm/", "https://proxy.example.com/mm"},
		// Custom proxy paths with percent-escapes are preserved unmodified.
		{"https://proxy.example/tenant%2Fabc", "https://proxy.example/tenant%2Fabc"},
		{"https://proxy.example/tenant%2Fabc/", "https://proxy.example/tenant%2Fabc"},
		{"https://proxy.example/tenant%2Fabc/anthropic", "https://proxy.example/tenant%2Fabc/anthropic"},
		{"https://proxy.example/tenant%2F", "https://proxy.example/tenant%2F"},
		// Official host with extra prefix + mixed-case suffix preserves original prefix case (and escapes).
		{"https://api.minimax.io/Proxy/ANTHROPIC/V1", "https://api.minimax.io/Proxy"},
		{"https://api.minimax.cn/Proxy/ANTHROPIC/V1", "https://api.minimax.cn/Proxy"},
		{"https://api.minimax.io/Proxy/ANTHROPIC", "https://api.minimax.io/Proxy"},
		{"https://api.minimax.io/Proxy/V1", "https://api.minimax.io/Proxy"},
		{"https://api.minimax.io/Proxy%2FSub/ANTHROPIC/V1/", "https://api.minimax.io/Proxy%2FSub"},
		{"https://api.minimax.io/tenant%2Fabc", "https://api.minimax.io/tenant%2Fabc"},
		{"https://api.minimax.io/anthropic%2Fv1", "https://api.minimax.io/anthropic%2Fv1"},
	}
	for _, host := range []string{"api.minimax.io", "api.minimaxi.com", "api.minimax.cn"} {
		origin := "https://" + host
		for _, suffix := range []string{
			"", "/",
			"/anthropic", "/anthropic/",
			"/ANTHROPIC", "/Anthropic/",
			"/anthropic/v1", "/anthropic/v1/",
			"/ANTHROPIC/V1", "/Anthropic/v1/", "/anthropic/V1",
			"/v1", "/v1/",
			"/V1", "/V1/",
		} {
			valid = append(valid, urlCase{base: origin + suffix, origin: origin})
		}
	}

	invalid := []string{
		"ftp://api.minimax.io",
		"https://",
		"https://user:pw@api.minimax.io",
		"https://api.minimax.io?a=1",
		"https://api.minimax.io?",
		"https://api.minimax.io#frag",
		"https://api.minimax.io/anthropic?a=1",
		"https://api.minimax.io/anthropic#frag",
	}

	for _, endpointPath := range []string{speechPath, asrPath} {
		for _, tc := range valid {
			got, err := endpointURL(tc.base, endpointPath)
			want := tc.origin + endpointPath
			if err != nil || got != want {
				t.Errorf("endpointURL(%q, %q) = (%q, %v), want (%q, nil)", tc.base, endpointPath, got, err, want)
			}
		}
		for _, bad := range invalid {
			if got, err := endpointURL(bad, endpointPath); err == nil {
				t.Errorf("endpointURL(%q, %q) = %q, want error", bad, endpointPath, got)
			}
		}
	}
}

func TestNormalizeSpeechBasePreservesEscapesAndPrefixCase(t *testing.T) {
	cases := []struct {
		base        string
		wantURL     string
		wantRawPath string
		official    bool
	}{
		{
			base:        "https://proxy.example/tenant%2Fabc",
			wantURL:     "https://proxy.example/tenant%2Fabc",
			wantRawPath: "/tenant%2Fabc",
			official:    false,
		},
		{
			base:        "https://proxy.example/tenant%2Fabc/",
			wantURL:     "https://proxy.example/tenant%2Fabc",
			wantRawPath: "/tenant%2Fabc",
			official:    false,
		},
		{
			base:        "https://proxy.example/tenant%2F",
			wantURL:     "https://proxy.example/tenant%2F",
			wantRawPath: "/tenant%2F",
			official:    false,
		},
		{
			base:        "https://api.minimax.io/Proxy/ANTHROPIC/V1",
			wantURL:     "https://api.minimax.io/Proxy",
			wantRawPath: "",
			official:    false,
		},
		{
			base:        "https://api.minimax.io/Proxy%2FSub/ANTHROPIC/V1",
			wantURL:     "https://api.minimax.io/Proxy%2FSub",
			wantRawPath: "/Proxy%2FSub",
			official:    false,
		},
	}
	for _, tc := range cases {
		u, err := normalizeSpeechBase(tc.base)
		if err != nil {
			t.Fatalf("normalizeSpeechBase(%q): %v", tc.base, err)
		}
		if got := u.String(); got != tc.wantURL {
			t.Errorf("normalizeSpeechBase(%q).String() = %q, want %q", tc.base, got, tc.wantURL)
		}
		if u.RawPath != tc.wantRawPath {
			t.Errorf("normalizeSpeechBase(%q).RawPath = %q, want %q", tc.base, u.RawPath, tc.wantRawPath)
		}
		if got := isOfficialBase(tc.base); got != tc.official {
			t.Errorf("isOfficialBase(%q) = %v, want %v", tc.base, got, tc.official)
		}
	}
}

func TestSpeakEndpointURLValidation(t *testing.T) {
	for _, bad := range []string{"ftp://api.minimax.io", "https://", "https://user:pw@api.minimax.io", "https://api.minimax.io?a=1", "https://api.minimax.io#frag"} {
		if _, err := endpointURL(bad, speechPath); err == nil {
			t.Errorf("endpointURL(%q) accepted", bad)
		}
	}
	got, err := endpointURL("https://proxy.example.com/mm/", speechPath)
	if err != nil || got != fmt.Sprintf("https://proxy.example.com/mm%s", speechPath) {
		t.Fatalf("got=%q err=%v", got, err)
	}
}
