package uniai

import "testing"

func TestConfigDefaultsIncludeAnthropicAPIBase(t *testing.T) {
	client := New(Config{Provider: "anthropic"})

	cfg := client.GetConfig()
	if cfg.APIBase != DefaultAnthropicAPIBase {
		t.Fatalf("Anthropic API base = %q, want %q", cfg.APIBase, DefaultAnthropicAPIBase)
	}
}

func TestConfigPreservesCustomAnthropicAPIBase(t *testing.T) {
	client := New(Config{
		Provider:         "anthropic",
		AnthropicAPIBase: "https://example.test/anthropic/v1",
	})

	cfg := client.GetConfig()
	if cfg.APIBase != "https://example.test/anthropic/v1" {
		t.Fatalf("Anthropic API base = %q", cfg.APIBase)
	}
}

func TestConfigSakanaUsesBuiltInAPIBase(t *testing.T) {
	client := New(Config{
		Provider:    "sakana",
		OpenAIModel: "fugu-ultra",
	})

	cfg := client.GetConfig()
	if cfg.APIBase != sakanaAPIBase {
		t.Fatalf("Sakana API base = %q, want %q", cfg.APIBase, sakanaAPIBase)
	}
	if cfg.Model != "fugu-ultra" {
		t.Fatalf("Sakana model = %q", cfg.Model)
	}
}

func TestConfigMetaUsesBuiltInAPIBase(t *testing.T) {
	client := New(Config{
		Provider:    "meta",
		OpenAIModel: "muse-spark-1.1",
	})

	cfg := client.GetConfig()
	if cfg.APIBase != metaAPIBase {
		t.Fatalf("Meta API base = %q, want %q", cfg.APIBase, metaAPIBase)
	}
	if cfg.Model != "muse-spark-1.1" {
		t.Fatalf("Meta model = %q", cfg.Model)
	}
}

func TestConfigMetaPreservesCustomOpenAIAPIBase(t *testing.T) {
	client := New(Config{
		Provider:      "meta",
		OpenAIAPIBase: "https://example.test/meta/v1",
		OpenAIModel:   "muse-spark-1.1",
	})

	cfg := client.GetConfig()
	if cfg.APIBase != "https://example.test/meta/v1" {
		t.Fatalf("Meta API base = %q", cfg.APIBase)
	}
}

func TestConfigDoubaoSpeechAPIBase(t *testing.T) {
	// Speech and recognition have different hosts, so the shared base stays
	// empty and each service falls back to its own.
	if got := (Config{}).withDefaults().DoubaoSpeechAPIBase; got != "" {
		t.Fatalf("default DoubaoSpeechAPIBase = %q, want empty", got)
	}
	if DefaultDoubaoSpeechAPIBase != "https://voice.cn-beijing.volces.com" || DefaultDoubaoSpeechRecognitionAPIBase != "https://openspeech.bytedance.com" {
		t.Fatalf("default hosts = %q, %q", DefaultDoubaoSpeechAPIBase, DefaultDoubaoSpeechRecognitionAPIBase)
	}
	custom := "https://example.test/doubao"
	if got := (Config{DoubaoSpeechAPIBase: custom}).withDefaults().DoubaoSpeechAPIBase; got != custom {
		t.Fatalf("custom DoubaoSpeechAPIBase = %q", got)
	}
}
