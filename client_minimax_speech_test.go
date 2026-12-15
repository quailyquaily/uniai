package uniai

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"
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
