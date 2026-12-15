package uniai

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/quailyquaily/uniai/chat"
)

func TestClientMiniMaxSpeechAndAudioConfigWiring(t *testing.T) {
	audioBytes := []byte("ID3\x04minimax-mp3")
	wav := append([]byte("RIFF\x24\x00\x00\x00WAVEfmt "), make([]byte, 24)...)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer mm-secret" {
			t.Errorf("Authorization = %q", r.Header.Get("Authorization"))
		}
		switch r.URL.Path {
		case "/v1/t2a_v2":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data":       map[string]any{"audio": hex.EncodeToString(audioBytes), "status": 2},
				"extra_info": map[string]any{"usage_characters": 1000, "audio_length": 2000},
				"base_resp":  map[string]any{"status_code": 0, "status_msg": "success"},
				"trace_id":   "tr-tts",
			})
		case "/v1/speech_to_text":
			_, _ = io.Copy(io.Discard, r.Body)
			_, _ = io.WriteString(w, `{"text":"transcribed","duration":3600,"segments":[{"id":0,"start":0,"end":3600,"speaker":"speaker_0","text":"transcribed"}]}`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	client := New(Config{
		MiniMaxAPIKey:  "mm-secret",
		MiniMaxAPIBase: server.URL,
	})

	// TTS with default pricing catalog (speech-2.8-hd: $100 / 1M chars -> 1000 chars = $0.10).
	speechResp, err := client.Speech(context.Background(),
		WithSpeechProvider("minimax"),
		WithSpeechModel("speech-2.8-hd"),
		WithSpeechInput("hi"),
		WithSpeechVoice("English_expressive_narrator"),
		WithSpeechFormat(SpeechFormatMP3),
	)
	if err != nil {
		t.Fatalf("Speech: %v", err)
	}
	gotAudio, err := speechResp.Bytes()
	if err != nil || string(gotAudio) != string(audioBytes) {
		t.Fatalf("audio = %q, %v", gotAudio, err)
	}
	u := speechResp.Usage()
	if u == nil || u.Type != "characters" || u.Characters != 1000 || u.Seconds != 2 {
		t.Fatalf("speech usage = %+v", u)
	}
	if u.Cost == nil || math.Abs(u.Cost.Total-0.10) > 1e-9 {
		t.Fatalf("speech cost = %+v, want 0.10", u.Cost)
	}

	// ASR via Client.Audio and Client.AudioTask with default pricing catalog (asr-1.0: $0.38 / hour).
	for _, fn := range []func(context.Context, ...AudioOption) (*AudioResult, error){client.Audio, client.AudioTask} {
		asrResp, err := fn(context.Background(),
			WithAudioProvider("minimax"),
			WithAudioModel("asr-1.0"),
			WithAudioFile(wav, "clip.wav", "audio/wav"),
		)
		if err != nil {
			t.Fatalf("ASR: %v", err)
		}
		if asrResp.Text != "transcribed" || asrResp.Usage == nil || asrResp.Usage.Cost == nil || math.Abs(asrResp.Usage.Cost.Total-0.38) > 1e-9 {
			t.Fatalf("asrResp = %+v usage=%+v", asrResp, asrResp.Usage)
		}
	}
}

func TestClientMiniMaxUnifiedBaseAcrossServices(t *testing.T) {
	audioBytes := []byte("ID3\x04minimax-mp3")
	wav := append([]byte("RIFF\x24\x00\x00\x00WAVEfmt "), make([]byte, 24)...)

	var (
		mu   sync.Mutex
		hits map[string]int
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits[r.URL.Path]++
		mu.Unlock()

		switch r.URL.Path {
		case "/anthropic/v1/messages", "/v1/messages", "/custom/anthropic/v1/messages":
			if got := r.Header.Get("x-api-key"); got != "mm-secret" {
				t.Errorf("%s x-api-key = %q, want mm-secret", r.URL.Path, got)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"id":"msg_1","model":"MiniMax-M4","stop_reason":"end_turn","content":[{"type":"text","text":"hello"}],"usage":{"input_tokens":10,"output_tokens":5}}`)
		case "/anthropic/v1/models", "/v1/models", "/custom/anthropic/v1/models":
			if got := r.Header.Get("x-api-key"); got != "mm-secret" {
				t.Errorf("%s x-api-key = %q, want mm-secret", r.URL.Path, got)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"data":[{"id":"MiniMax-M4","display_name":"MiniMax-M4"}],"has_more":false}`)
		case "/v1/t2a_v2", "/anthropic/v1/t2a_v2", "/anthropic/v1/v1/t2a_v2", "/custom/anthropic/v1/t2a_v2", "/v1/v1/t2a_v2":
			if got := r.Header.Get("Authorization"); got != "Bearer mm-secret" {
				t.Errorf("%s Authorization = %q, want Bearer mm-secret", r.URL.Path, got)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data":      map[string]any{"audio": hex.EncodeToString(audioBytes), "status": 2},
				"base_resp": map[string]any{"status_code": 0, "status_msg": "success"},
			})
		case "/v1/speech_to_text", "/anthropic/v1/speech_to_text", "/anthropic/v1/v1/speech_to_text", "/custom/anthropic/v1/speech_to_text", "/v1/v1/speech_to_text":
			if got := r.Header.Get("Authorization"); got != "Bearer mm-secret" {
				t.Errorf("%s Authorization = %q, want Bearer mm-secret", r.URL.Path, got)
			}
			_, _ = io.Copy(io.Discard, r.Body)
			_, _ = io.WriteString(w, `{"text":"transcribed","duration":1.0}`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	// httptest.Server is a custom proxy host (127.0.0.1), so bare host routes
	// Chat/ListModels to /anthropic/v1 and TTS/ASR to /v1, while non-empty
	// custom proxy paths are never stripped or rewritten for TTS/ASR.
	for _, tt := range []struct {
		name           string
		suffix         string
		wantChatPath   string
		wantModelsPath string
		wantTTSPath    string
		wantASRPath    string
	}{
		{"bare", "", "/anthropic/v1/messages", "/anthropic/v1/models", "/v1/t2a_v2", "/v1/speech_to_text"},
		{"trailing_slash", "/", "/anthropic/v1/messages", "/anthropic/v1/models", "/v1/t2a_v2", "/v1/speech_to_text"},
		{"anthropic", "/anthropic", "/anthropic/v1/messages", "/anthropic/v1/models", "/anthropic/v1/t2a_v2", "/anthropic/v1/speech_to_text"},
		{"anthropic_slash", "/anthropic/", "/anthropic/v1/messages", "/anthropic/v1/models", "/anthropic/v1/t2a_v2", "/anthropic/v1/speech_to_text"},
		{"anthropic_v1", "/anthropic/v1", "/anthropic/v1/messages", "/anthropic/v1/models", "/anthropic/v1/v1/t2a_v2", "/anthropic/v1/v1/speech_to_text"},
		{"anthropic_v1_slash", "/anthropic/v1/", "/anthropic/v1/messages", "/anthropic/v1/models", "/anthropic/v1/v1/t2a_v2", "/anthropic/v1/v1/speech_to_text"},
		{"custom_anthropic", "/custom/anthropic", "/custom/anthropic/v1/messages", "/custom/anthropic/v1/models", "/custom/anthropic/v1/t2a_v2", "/custom/anthropic/v1/speech_to_text"},
		{"v1", "/v1", "/v1/messages", "/v1/models", "/v1/v1/t2a_v2", "/v1/v1/speech_to_text"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			mu.Lock()
			hits = map[string]int{}
			mu.Unlock()

			client := New(Config{
				Provider:       "minimax",
				MiniMaxAPIKey:  "mm-secret",
				MiniMaxAPIBase: server.URL + tt.suffix,
				MiniMaxModel:   "MiniMax-M4",
			})

			chatResp, err := client.Chat(context.Background(), chat.WithMessages(chat.User("hi")))
			if err != nil {
				t.Fatalf("Chat: %v", err)
			}
			if chatResp.Text != "hello" {
				t.Fatalf("Chat text = %q, want hello", chatResp.Text)
			}

			models, err := client.ListModels(context.Background(), "minimax")
			if err != nil {
				t.Fatalf("ListModels: %v", err)
			}
			if len(models) != 1 || models[0].ID != "MiniMax-M4" {
				t.Fatalf("ListModels = %+v", models)
			}

			speechResp, err := client.Speech(context.Background(),
				WithSpeechProvider("minimax"),
				WithSpeechInput("hi"),
				WithSpeechFormat(SpeechFormatMP3),
			)
			if err != nil {
				t.Fatalf("Speech: %v", err)
			}
			gotAudio, err := speechResp.Bytes()
			if err != nil || string(gotAudio) != string(audioBytes) {
				t.Fatalf("Speech audio = %q, %v", gotAudio, err)
			}

			asrResp, err := client.Audio(context.Background(),
				WithAudioProvider("minimax"),
				WithAudioFile(wav, "clip.wav", "audio/wav"),
			)
			if err != nil {
				t.Fatalf("Audio: %v", err)
			}
			if asrResp.Text != "transcribed" {
				t.Fatalf("Audio text = %q, want transcribed", asrResp.Text)
			}

			mu.Lock()
			defer mu.Unlock()
			for _, wantPath := range []string{tt.wantChatPath, tt.wantModelsPath, tt.wantTTSPath, tt.wantASRPath} {
				if hits[wantPath] != 1 {
					t.Errorf("hits[%q] = %d, want 1 (all hits: %v)", wantPath, hits[wantPath], hits)
				}
			}
		})
	}
}
