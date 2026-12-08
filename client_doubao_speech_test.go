package uniai

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestClientSpeechPassesDoubaoSpeechConfig(t *testing.T) {
	audio := []byte("mp3-bytes")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Api-Key") != "doubao-key" || r.URL.Path != "/api/v3/text-to-speech/v/streaming" {
			t.Errorf("request: key %q, path %s", r.Header.Get("X-Api-Key"), r.URL.Path)
		}
		fmt.Fprintf(w, "{\"event\":\"ready\"}\n{\"event\":\"audio\",\"audio\":%q}\n{\"event\":\"final\",\"is_final\":true}\n", base64.StdEncoding.EncodeToString(audio))
	}))
	defer server.Close()

	client := New(Config{DoubaoSpeechAPIKey: "doubao-key", DoubaoSpeechAPIBase: server.URL})
	resp, err := client.Speech(context.Background(),
		WithSpeechProvider("doubao_speech"),
		WithSpeechInput("hi"),
		WithSpeechVoice("v"),
		WithSpeechFormat(SpeechFormatMP3),
	)
	if err != nil {
		t.Fatalf("Speech: %v", err)
	}
	data, err := resp.Bytes()
	if err != nil || string(data) != string(audio) {
		t.Fatalf("audio = %q, %v", data, err)
	}
	if resp.InputCharacters != 2 || resp.Usage() != nil {
		t.Errorf("input characters = %d, usage = %+v", resp.InputCharacters, resp.Usage())
	}
}
