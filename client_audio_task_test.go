package uniai

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestClientAudioTaskDoubaoSpeechTurbo(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v3/auc/bigmodel/recognize/flash" {
			t.Errorf("path = %s", r.URL.Path)
		}
		if r.Header.Get("X-Api-Key") != "k" || r.Header.Get("X-Api-Resource-Id") != DoubaoResourceTurbo {
			t.Errorf("headers = %v", r.Header)
		}
		w.Header().Set("X-Api-Status-Code", "20000000")
		_, _ = io.WriteString(w, `{"audio_info":{"duration":3000},"result":{"text":"ok"}}`)
	}))
	defer server.Close()

	client := New(Config{DoubaoSpeechAPIKey: "k", DoubaoSpeechAPIBase: server.URL})
	resp, err := client.AudioTask(context.Background(),
		WithAudioURL("https://example.com/v.wav"),
		WithDoubaoMode(DoubaoModeTurbo),
	)
	if err != nil {
		t.Fatalf("audio task: %v", err)
	}
	if resp.Text != "ok" || resp.Usage == nil || resp.Usage.Seconds != 3 {
		t.Fatalf("resp = %+v usage %+v", resp, resp.Usage)
	}
	// Doubao Speech ASR is priced in CNY at 4.50 CNY/hour for volc.bigasr.auc_turbo
	// (3s / 3600s * 4.50 = 0.00375 CNY).
	if resp.Usage.Cost == nil || resp.Usage.Cost.Currency != "CNY" || !resp.Usage.Cost.Estimated ||
		resp.Usage.Cost.Total < 0.003749 || resp.Usage.Cost.Total > 0.003751 {
		t.Errorf("cost = %+v, want 0.00375 CNY", resp.Usage.Cost)
	}
}

func TestClientAudioTaskDoubaoSpeechCustomPricing(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Api-Status-Code", "20000000")
		_, _ = io.WriteString(w, `{"audio_info":{"duration":120000},"result":{"text":"ok"}}`)
	}))
	defer server.Close()

	perMinute := 0.01
	client := New(Config{
		DoubaoSpeechAPIBase: server.URL,
		Pricing: &PricingCatalog{Audio: []AudioPricingRule{{
			InferenceProvider: "doubao_speech",
			Model:             DoubaoResourceTurbo,
			USDPerMinute:      &perMinute,
		}}},
	})
	resp, err := client.AudioTask(context.Background(),
		WithAudioURL("https://example.com/v.wav"),
		WithDoubaoMode(DoubaoModeTurbo),
	)
	if err != nil {
		t.Fatalf("audio task: %v", err)
	}
	if resp.Usage == nil || resp.Usage.Cost == nil || resp.Usage.Cost.Total < 0.0199 || resp.Usage.Cost.Total > 0.0201 {
		t.Fatalf("usage = %+v", resp.Usage)
	}
}

func TestClientAudioDoubaoSpeechFile(t *testing.T) {
	wav := append([]byte("RIFF\x24\x00\x00\x00WAVEfmt "), make([]byte, 24)...)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v3/auc/bigmodel/recognize/flash" {
			t.Errorf("path = %s", r.URL.Path)
		}
		var body struct {
			Audio map[string]any `json:"audio"`
		}
		data, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(data, &body); err != nil || body.Audio["data"] != base64.StdEncoding.EncodeToString(wav) {
			t.Errorf("audio = %#v (%v)", body.Audio, err)
		}
		w.Header().Set("X-Api-Status-Code", "20000000")
		_, _ = io.WriteString(w, `{"audio_info":{"duration":120000},"result":{"text":"ok"}}`)
	}))
	defer server.Close()

	perMinute := 0.01
	client := New(Config{
		DoubaoSpeechAPIKey:  "k",
		DoubaoSpeechAPIBase: server.URL,
		Pricing: &PricingCatalog{Audio: []AudioPricingRule{{
			InferenceProvider: "doubao_speech",
			Model:             DoubaoResourceTurbo,
			USDPerMinute:      &perMinute,
		}}},
	})
	resp, err := client.Audio(context.Background(),
		WithAudioProvider("doubao_speech"),
		WithAudioFile(wav, "voice.wav", ""),
	)
	if err != nil {
		t.Fatalf("audio: %v", err)
	}
	if resp.Text != "ok" || resp.Usage == nil || resp.Usage.Cost == nil || resp.Usage.Cost.Total < 0.0199 || resp.Usage.Cost.Total > 0.0201 {
		t.Fatalf("resp = %+v usage %+v", resp, resp.Usage)
	}
}
