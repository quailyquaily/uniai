package minimax

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/quailyquaily/uniai/jsonmap"
)

func TestTranscribeMultipartAndVerboseJSON(t *testing.T) {
	wav := append([]byte("RIFF\x24\x00\x00\x00WAVEfmt "), make([]byte, 24)...)

	var (
		gotAuth           string
		gotPath           string
		gotModel          string
		gotResponseFormat string
		gotStream         string
		gotLanguage       string
		gotTimestampLevel string
		gotFilename       string
		gotContentType    string
		gotFileBytes      []byte
	)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotPath = r.URL.Path

		mr, err := r.MultipartReader()
		if err != nil {
			t.Errorf("MultipartReader: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		for {
			part, err := mr.NextPart()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				t.Errorf("NextPart: %v", err)
				break
			}
			data, _ := io.ReadAll(part)
			switch part.FormName() {
			case "model":
				gotModel = string(data)
			case "response_format":
				gotResponseFormat = string(data)
			case "stream":
				gotStream = string(data)
			case "language":
				gotLanguage = string(data)
			case "timestamp_level":
				gotTimestampLevel = string(data)
			case "file":
				gotFilename = part.FileName()
				gotContentType = part.Header.Get("Content-Type")
				gotFileBytes = data
			}
		}

		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{
			"text": "Hello world. Second line.",
			"language": "en",
			"duration": 12.5,
			"n_speakers": 2,
			"segments": [
				{"id": 0, "start": 0.0, "end": 5.2, "speaker": "speaker_0", "text": "Hello world."},
				{"id": 1, "start": 5.2, "end": 12.5, "speaker": "speaker_1", "text": "Second line."}
			],
			"trace_id": "asr-trace-1"
		}`)
	}))
	defer server.Close()

	opts := jsonmap.JSONMap{
		"language":        "en",
		"timestamp_level": "word",
	}
	origOpts, _ := json.Marshal(opts)

	// Test streamed reader upload with sniffed wav format (no filename/MIME supplied).
	respBytes, err := Transcribe(context.Background(), "mm-asr-key", server.URL, "", InputAudio{
		Reader: bytes.NewReader(wav),
	}, opts)
	if err != nil {
		t.Fatalf("Transcribe: %v", err)
	}

	if gotAuth != "Bearer mm-asr-key" || gotPath != "/v1/speech_to_text" {
		t.Fatalf("auth=%q path=%q", gotAuth, gotPath)
	}
	if gotModel != "asr-1.0" || gotResponseFormat != "verbose_json" || gotStream != "false" {
		t.Fatalf("fields: model=%q response_format=%q stream=%q", gotModel, gotResponseFormat, gotStream)
	}
	if gotLanguage != "en" || gotTimestampLevel != "word" {
		t.Fatalf("passthrough fields: language=%q timestamp_level=%q", gotLanguage, gotTimestampLevel)
	}
	if gotFilename != "audio.wav" || gotContentType != "audio/wav" || !bytes.Equal(gotFileBytes, wav) {
		t.Fatalf("file part: name=%q ct=%q len=%d", gotFilename, gotContentType, len(gotFileBytes))
	}

	var out asrResult
	if err := json.Unmarshal(respBytes, &out); err != nil {
		t.Fatalf("unmarshal result: %v", err)
	}
	if out.Text != "Hello world. Second line." || out.Language != "en" || out.Duration != 12.5 {
		t.Fatalf("result = %+v", out)
	}
	if len(out.Segments) != 2 ||
		out.Segments[0].ID != 0 || out.Segments[0].Speaker != "speaker_0" || out.Segments[0].End != 5.2 ||
		out.Segments[1].ID != 1 || out.Segments[1].Speaker != "speaker_1" || out.Segments[1].Text != "Second line." {
		t.Fatalf("segments = %+v", out.Segments)
	}
	if out.Usage == nil || out.Usage.Type != "duration" || out.Usage.Seconds != 12.5 {
		t.Fatalf("usage = %+v", out.Usage)
	}
	if out.Raw == nil {
		t.Fatal("raw is nil")
	}

	afterOpts, _ := json.Marshal(opts)
	if string(origOpts) != string(afterOpts) {
		t.Fatalf("caller options mutated: %s -> %s", origOpts, afterOpts)
	}
}

func TestTranscribeErrorsAndEmptyResponse(t *testing.T) {
	wav := append([]byte("RIFF\x24\x00\x00\x00WAVEfmt "), make([]byte, 24)...)

	t.Run("400 base_resp json", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"base_resp":{"status_code":2013,"status_msg":"invalid parameter"},"trace_id":"t-400"}`)
		}))
		defer server.Close()

		_, err := Transcribe(context.Background(), "k", server.URL, "", InputAudio{Data: wav, Filename: "a.wav"}, nil)
		var te *TranscriptionError
		if !errors.As(err, &te) || te.HTTPStatus != 400 || te.StatusCode != 2013 || te.Message != "invalid parameter" || te.TraceID != "t-400" {
			t.Fatalf("err = %#v", err)
		}
	})

	t.Run("413 json error", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Trace-Id", "t-413")
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			_, _ = io.WriteString(w, `{"error":{"message":"audio file too large"}}`)
		}))
		defer server.Close()

		_, err := Transcribe(context.Background(), "k", server.URL, "", InputAudio{Data: wav, Filename: "a.wav"}, nil)
		var te *TranscriptionError
		if !errors.As(err, &te) || te.HTTPStatus != 413 || te.StatusCode != 413 || te.Message != "audio file too large" || te.TraceID != "t-413" {
			t.Fatalf("err = %#v", err)
		}
	})

	t.Run("502 non-json body keeps status text", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = io.WriteString(w, `<html><body>502 Bad Gateway</body></html>`)
		}))
		defer server.Close()

		_, err := Transcribe(context.Background(), "k", server.URL, "", InputAudio{Data: wav, Filename: "a.wav"}, nil)
		var te *TranscriptionError
		if !errors.As(err, &te) || te.HTTPStatus != 502 || te.StatusCode != 502 || te.Message != http.StatusText(http.StatusBadGateway) {
			t.Fatalf("err = %#v, want status text %q", err, http.StatusText(http.StatusBadGateway))
		}
	})

	t.Run("200 with non-zero base_resp", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, `{"base_resp":{"status_code":1008,"status_msg":"insufficient balance"},"trace_id":"t-bal"}`)
		}))
		defer server.Close()

		_, err := Transcribe(context.Background(), "k", server.URL, "", InputAudio{Data: wav, Filename: "a.wav"}, nil)
		var te *TranscriptionError
		if !errors.As(err, &te) || te.StatusCode != 1008 || te.TraceID != "t-bal" || te.Message != "insufficient balance" {
			t.Fatalf("err = %#v", err)
		}
	})

	t.Run("200 empty response returns empty result", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		defer server.Close()

		respBytes, err := Transcribe(context.Background(), "k", server.URL, "", InputAudio{Data: wav, Filename: "a.wav"}, nil)
		if err != nil {
			t.Fatalf("Transcribe: %v", err)
		}
		var out asrResult
		if err := json.Unmarshal(respBytes, &out); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if out.Text != "" || out.Duration != 0 || len(out.Segments) != 0 || out.Usage != nil {
			t.Fatalf("expected empty result, got %+v", out)
		}
	})
}

func TestTranscribe50MBCapOfficialHostOnly(t *testing.T) {
	orig := maxAudioBytes
	maxAudioBytes = 128
	t.Cleanup(func() { maxAudioBytes = orig })

	bigWav := append([]byte("RIFF\x24\x00\x00\x00WAVEfmt "), make([]byte, 200)...)

	// Official hosts (empty default and all three official hosts across bare,
	// /anthropic, /anthropic/v1, and /v1 in any case) reject > maxAudioBytes
	// before upload.
	officialBases := []string{""}
	for _, host := range []string{"api.minimax.io", "api.minimaxi.com", "api.minimax.cn"} {
		for _, suffix := range []string{
			"", "/",
			"/anthropic", "/ANTHROPIC", "/Anthropic/",
			"/anthropic/v1", "/ANTHROPIC/V1", "/Anthropic/v1/",
			"/v1", "/V1", "/V1/",
		} {
			officialBases = append(officialBases, "https://"+host+suffix)
		}
	}
	for _, base := range officialBases {
		if _, err := Transcribe(context.Background(), "k", base, "", InputAudio{Data: bigWav, Filename: "a.wav"}, nil); !errors.Is(err, ErrAudioTooLarge) {
			t.Errorf("official base %q bytes err = %v, want ErrAudioTooLarge", base, err)
		}
	}

	// Custom proxy host (bare or with custom paths) is NOT capped locally, and
	// proxy paths are never rewritten.
	var wantPath string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != wantPath {
			t.Errorf("unexpected path %s, want %s", r.URL.Path, wantPath)
		}
		_, _ = io.Copy(io.Discard, r.Body)
		_, _ = io.WriteString(w, `{"text":"ok","duration":1.0}`)
	}))
	defer server.Close()

	for _, tc := range []struct {
		suffix   string
		wantPath string
	}{
		{"", "/v1/speech_to_text"},
		{"/anthropic", "/anthropic/v1/speech_to_text"},
		{"/custom/anthropic", "/custom/anthropic/v1/speech_to_text"},
	} {
		wantPath = tc.wantPath
		base := server.URL + tc.suffix
		if _, err := Transcribe(context.Background(), "k", base, "", InputAudio{Data: bigWav, Filename: "a.wav"}, nil); err != nil {
			t.Fatalf("proxy base %q bytes: %v", base, err)
		}
		if _, err := Transcribe(context.Background(), "k", base, "", InputAudio{Reader: bytes.NewReader(bigWav), Filename: "a.wav"}, nil); err != nil {
			t.Fatalf("proxy base %q reader: %v", base, err)
		}
	}

	// Verify maxBytesReader enforces the limit for streamed reads.
	r := &maxBytesReader{r: bytes.NewReader(bigWav), remaining: int64(maxAudioBytes)}
	if _, err := io.ReadAll(r); !errors.Is(err, ErrAudioTooLarge) {
		t.Fatalf("maxBytesReader err = %v, want ErrAudioTooLarge", err)
	}
}

func TestTranscribeValidationAndSniffing(t *testing.T) {
	// Missing API key.
	if _, err := Transcribe(context.Background(), "", "http://127.0.0.1:1", "", InputAudio{Data: []byte("abc"), Filename: "a.wav"}, nil); !errors.Is(err, ErrMissingAPIKey) {
		t.Fatalf("missing key err = %v, want ErrMissingAPIKey", err)
	}

	// Option validation.
	for _, bad := range []jsonmap.JSONMap{
		{"file": "x"},
		{"model": "x"},
		{"stream": true},
		{"stream": "true"},
		{"response_format": "srt"},
		{"response_format": "vtt"},
		{"response_format": 123},
	} {
		if _, err := buildASRFields("asr-1.0", bad); err == nil {
			t.Errorf("options %#v accepted, want error", bad)
		}
	}

	// Unsupported format when no filename, MIME, or known magic bytes.
	if _, _, err := resolveAudioFile("", "", []byte("not-audio-magic")); !errors.Is(err, ErrUnsupportedAudioFormat) {
		t.Fatalf("unknown format err = %v, want ErrUnsupportedAudioFormat", err)
	}

	// Magic-byte sniffing table.
	sniffCases := []struct {
		name     string
		head     []byte
		wantName string
		wantMIME string
	}{
		{"wav", []byte("RIFF\x24\x00\x00\x00WAVEfmt "), "audio.wav", "audio/wav"},
		{"mp3 id3", []byte("ID3\x03\x00\x00\x00\x00\x00\x00"), "audio.mp3", "audio/mpeg"},
		{"flac", []byte("fLaC\x00\x00\x00\x22"), "audio.flac", "audio/flac"},
		{"ogg", []byte("OggS\x00\x02\x00\x00"), "audio.ogg", "audio/ogg"},
		{"m4a", []byte("\x00\x00\x00\x20ftypM4A "), "audio.m4a", "audio/mp4"},
		{"aiff", []byte("FORM\x00\x00\x00\x10AIFF"), "audio.aiff", "audio/aiff"},
	}
	for _, tc := range sniffCases {
		t.Run(tc.name, func(t *testing.T) {
			name, mimeType, err := resolveAudioFile("", "", tc.head)
			if err != nil || name != tc.wantName || mimeType != tc.wantMIME {
				t.Fatalf("resolveAudioFile = (%q, %q, %v), want (%q, %q, nil)", name, mimeType, err, tc.wantName, tc.wantMIME)
			}
		})
	}
}

func TestTranscribeRedirectHostPinning(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("ASR request followed cross-origin redirect")
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/v1/speech_to_text", http.StatusTemporaryRedirect)
	}))
	defer redirector.Close()

	_, err := Transcribe(context.Background(), "secret", redirector.URL, "", InputAudio{
		Data:     []byte("RIFF\x24\x00\x00\x00WAVEfmt "),
		Filename: "a.wav",
	}, nil)
	if err == nil || !strings.Contains(err.Error(), "configured origin") {
		t.Fatalf("redirect err = %v", err)
	}
}
