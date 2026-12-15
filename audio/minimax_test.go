package audio

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/quailyquaily/uniai/chat"
)

func TestClientMiniMaxSpeechRoutingAndPricing(t *testing.T) {
	// Include a non-44-byte WAV payload to prove Bytes() does NOT rewrite MiniMax's WAV header.
	rawWAV := []byte("RIFF\x99\x99\x99\x99WAVEJUNK\x04\x00\x00\x00abcddata\x08\x00\x00\x001234567890123456")

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/t2a_v2" {
			t.Errorf("path = %s", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer mm-key" {
			t.Errorf("auth = %q", r.Header.Get("Authorization"))
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		as, _ := body["audio_setting"].(map[string]any)
		if as["format"] != "wav" || as["sample_rate"] != float64(32000) {
			t.Errorf("audio_setting = %#v", as)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data":      map[string]any{"audio": hex.EncodeToString(rawWAV[:20]), "status": 1},
			"base_resp": map[string]any{"status_code": 0, "status_msg": "success"},
			"trace_id":  "t-1",
		})
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": map[string]any{"audio": hex.EncodeToString(rawWAV[20:]), "status": 2},
			"extra_info": map[string]any{
				"usage_characters": 2000,
				"audio_length":     3500,
			},
			"base_resp": map[string]any{"status_code": 0, "status_msg": "success"},
			"trace_id":  "t-1",
		})
	}))
	defer server.Close()

	var (
		pricedProvider string
		pricedModel    string
		pricedUsage    Usage
	)
	client := New(Config{
		MiniMaxAPIKey:  "mm-key",
		MiniMaxAPIBase: server.URL,
		EstimateCost: func(provider, model string, usage Usage) (*chat.UsageCost, bool) {
			pricedProvider = provider
			pricedModel = model
			pricedUsage = usage
			return &chat.UsageCost{Currency: "USD", Estimated: true, Input: 0.2, Total: 0.2}, true
		},
	})

	resp, err := client.Speech(context.Background(),
		WithSpeechProvider("minimax"),
		WithSpeechModel("speech-2.8-hd"),
		WithSpeechInput("hello minimax"),
		WithSpeechVoice("English_expressive_narrator"),
		WithSpeechFormat(SpeechFormatWAV),
	)
	if err != nil {
		t.Fatalf("Speech: %v", err)
	}
	if resp.Format != SpeechFormatWAV || resp.MIMEType != "audio/wav" || resp.SampleRate != 32000 || resp.Model != "speech-2.8-hd" {
		t.Fatalf("result = %+v", resp)
	}
	if resp.InputCharacters != 13 {
		t.Errorf("InputCharacters = %d, want 13", resp.InputCharacters)
	}

	gotBytes, err := resp.Bytes()
	if err != nil {
		t.Fatalf("Bytes: %v", err)
	}
	if !bytes.Equal(gotBytes, rawWAV) {
		t.Fatalf("WAV bytes were modified: got %x, want %x", gotBytes, rawWAV)
	}

	usage := resp.Usage()
	if usage == nil || usage.Type != "characters" || usage.Characters != 2000 || usage.Seconds != 3.5 {
		t.Fatalf("usage = %+v", usage)
	}
	if usage.Cost == nil || usage.Cost.Total != 0.2 {
		t.Fatalf("cost = %+v", usage.Cost)
	}
	if pricedProvider != "minimax" || pricedModel != "speech-2.8-hd" || pricedUsage.Characters != 2000 {
		t.Fatalf("EstimateCost args = (%q, %q, %+v)", pricedProvider, pricedModel, pricedUsage)
	}
	if resp.Transcript() != "" {
		t.Errorf("Transcript = %q, want empty", resp.Transcript())
	}
}

func TestClientMiniMaxSpeechFormatsAndUnsupported(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data":      map[string]any{"audio": hex.EncodeToString([]byte("abc")), "status": 2},
			"base_resp": map[string]any{"status_code": 0},
		})
	}))
	defer server.Close()

	client := New(Config{MiniMaxAPIKey: "k", MiniMaxAPIBase: server.URL})

	for format, wantMIME := range map[string]string{
		"":               "audio/mpeg",
		SpeechFormatMP3:  "audio/mpeg",
		SpeechFormatPCM:  "audio/pcm",
		SpeechFormatWAV:  "audio/wav",
		SpeechFormatFLAC: "audio/flac",
	} {
		resp, err := client.Speech(context.Background(),
			WithSpeechProvider("minimax"),
			WithSpeechInput("hi"),
			WithSpeechFormat(format),
		)
		if err != nil {
			t.Fatalf("format %q: %v", format, err)
		}
		if resp.MIMEType != wantMIME {
			t.Errorf("format %q: mime = %q, want %q", format, resp.MIMEType, wantMIME)
		}
		_, _ = resp.Bytes()
	}

	for _, bad := range []string{SpeechFormatOGGOpus, SpeechFormatPCMU, SpeechFormatPCMA, "aac"} {
		_, err := client.Speech(context.Background(),
			WithSpeechProvider("minimax"),
			WithSpeechInput("hi"),
			WithSpeechFormat(bad),
		)
		if !errors.Is(err, ErrUnsupportedSpeechFormat) {
			t.Errorf("format %q: err = %v, want ErrUnsupportedSpeechFormat", bad, err)
		}
	}
}

func TestClientMiniMaxSpeechErrorAlias(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"trace_id":  "tr-err",
			"base_resp": map[string]any{"status_code": 1004, "status_msg": "bad key"},
		})
	}))
	defer server.Close()

	client := New(Config{MiniMaxAPIKey: "k", MiniMaxAPIBase: server.URL})
	_, err := client.Speech(context.Background(), WithSpeechProvider("minimax"), WithSpeechInput("hi"))
	var se *MiniMaxSpeechError
	if !errors.As(err, &se) || se.StatusCode != 1004 || se.TraceID != "tr-err" {
		t.Fatalf("err = %#v, want *MiniMaxSpeechError", err)
	}
}

func TestClientMiniMaxCreateAndTaskRouting(t *testing.T) {
	wav := append([]byte("RIFF\x24\x00\x00\x00WAVEfmt "), make([]byte, 24)...)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/speech_to_text" {
			t.Errorf("path = %s", r.URL.Path)
		}
		_, _ = io.Copy(io.Discard, r.Body)
		_, _ = io.WriteString(w, `{
			"text": "hello minimax",
			"duration": 60,
			"segments": [{"id": 0, "start": 0, "end": 60, "speaker": "spk_0", "text": "hello minimax"}]
		}`)
	}))
	defer server.Close()

	var priced []string
	client := New(Config{
		MiniMaxAPIKey:  "mm-key",
		MiniMaxAPIBase: server.URL,
		EstimateCost: func(provider, model string, usage Usage) (*chat.UsageCost, bool) {
			priced = append(priced, provider+"/"+model)
			return &chat.UsageCost{Currency: "USD", Estimated: true, Input: 0.006333, Total: 0.006333}, true
		},
	})

	for _, call := range []struct {
		name string
		fn   func(context.Context, ...Option) (*Result, error)
	}{
		{"Create", client.Create},
		{"Task", client.Task},
	} {
		t.Run(call.name, func(t *testing.T) {
			res, err := call.fn(context.Background(),
				WithProvider("minimax"),
				WithAudioFile(wav, "voice.wav", "audio/wav"),
				WithOptions(Options{MiniMax: map[string]any{"language": "en"}}),
			)
			if err != nil {
				t.Fatalf("%s: %v", call.name, err)
			}
			if res.Text != "hello minimax" || res.Duration != 60 || len(res.Segments) != 1 || res.Segments[0].Speaker != "spk_0" {
				t.Fatalf("result = %+v", res)
			}
			if res.Usage == nil || res.Usage.Type != "duration" || res.Usage.Seconds != 60 || res.Usage.Cost == nil {
				t.Fatalf("usage = %+v", res.Usage)
			}
		})
	}
	if len(priced) != 2 || priced[0] != "minimax/asr-1.0" || priced[1] != "minimax/asr-1.0" {
		t.Fatalf("priced = %v", priced)
	}

	// URL-only input without audio bytes/reader is rejected clearly.
	if _, err := client.Task(context.Background(), WithProvider("minimax"), WithAudioURL("https://example.com/a.wav")); err == nil || !strings.Contains(err.Error(), "URL transcription is not supported") {
		t.Fatalf("URL-only err = %v", err)
	}

	// Unsupported format matches audio.ErrUnsupportedAudioFormat.
	if _, err := client.Create(context.Background(), WithProvider("minimax"), WithAudioFile([]byte("garbage"), "", "")); !errors.Is(err, ErrUnsupportedAudioFormat) {
		t.Fatalf("format err = %v, want ErrUnsupportedAudioFormat", err)
	}
}
