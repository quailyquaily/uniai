package uniai

import (
	"context"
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
	// Doubao Speech is billed in CNY and has no catalog entry.
	if resp.Usage.Cost != nil {
		t.Errorf("cost = %+v, want unpriced", resp.Usage.Cost)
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
