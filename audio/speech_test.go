package audio

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/coder/websocket"
	"github.com/quailyquaily/uniai/chat"
)

// realtimeSpeechServer answers one Realtime speech session with pcm.
func realtimeSpeechServer(t *testing.T, pcm []byte) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Errorf("accept: %v", err)
			return
		}
		defer conn.CloseNow()
		ctx := r.Context()
		send := func(ev map[string]any) {
			data, _ := json.Marshal(ev)
			_ = conn.Write(ctx, websocket.MessageText, data)
		}
		recv := func() bool { _, _, err := conn.Read(ctx); return err == nil }

		send(map[string]any{"type": "session.created", "session": map[string]any{"model": "gpt-realtime-2.1-mini"}})
		recv()
		send(map[string]any{"type": "session.updated"})
		recv()
		recv()
		send(map[string]any{"type": "response.output_audio.delta", "delta": base64.StdEncoding.EncodeToString(pcm[:2])})
		send(map[string]any{"type": "response.output_audio.delta", "delta": base64.StdEncoding.EncodeToString(pcm[2:])})
		send(map[string]any{"type": "response.done", "response": map[string]any{
			"status": "completed",
			"usage": map[string]any{
				"input_tokens": 100, "output_tokens": 1000, "total_tokens": 1100,
				"input_token_details":  map[string]any{"text_tokens": 100},
				"output_token_details": map[string]any{"text_tokens": 50, "audio_tokens": 950},
			},
		}})
		for recv() {
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func TestClientSpeechWAV(t *testing.T) {
	pcm := []byte{1, 2, 3, 4, 5, 6}
	server := realtimeSpeechServer(t, pcm)

	var priced []string
	client := New(Config{
		OpenAIAPIKey:  "k",
		OpenAIAPIBase: server.URL,
		EstimateCost: func(provider, model string, usage Usage) (*chat.UsageCost, bool) {
			priced = append(priced, provider+"/"+model)
			if usage.OutputAudioTokens != 950 || usage.InputTextTokens != 100 || usage.Type != "tokens" {
				t.Errorf("usage = %+v", usage)
			}
			return &chat.UsageCost{Currency: "USD", Total: 0.5}, true
		},
	})
	resp, err := client.Speech(context.Background(),
		WithSpeechModel("gpt-realtime-2.1-mini"),
		WithSpeechInput("héllo"),
		WithSpeechVoice("marin"),
	)
	if err != nil {
		t.Fatalf("Speech: %v", err)
	}
	if resp.Format != SpeechFormatWAV || resp.MIMEType != "audio/wav" || resp.SampleRate != 24000 || resp.InputCharacters != 5 || resp.Model != "gpt-realtime-2.1-mini" {
		t.Fatalf("result = %+v", resp)
	}
	if resp.Usage() != nil {
		t.Fatal("usage before the audio was read")
	}
	data, err := resp.Bytes()
	if err != nil {
		t.Fatalf("Bytes: %v", err)
	}
	if len(data) != wavHeaderLen+len(pcm) || string(data[:4]) != "RIFF" || string(data[8:16]) != "WAVEfmt " || string(data[36:40]) != "data" {
		t.Fatalf("wav = %v", data)
	}
	if got := binary.LittleEndian.Uint32(data[4:8]); got != uint32(len(data)-8) {
		t.Errorf("riff size = %d", got)
	}
	if got := binary.LittleEndian.Uint32(data[40:44]); got != uint32(len(pcm)) {
		t.Errorf("data size = %d", got)
	}
	if got := binary.LittleEndian.Uint32(data[24:28]); got != 24000 {
		t.Errorf("sample rate = %d", got)
	}
	if string(data[wavHeaderLen:]) != string(pcm) {
		t.Errorf("pcm = %v", data[wavHeaderLen:])
	}
	usage := resp.Usage()
	if usage == nil || usage.Cost == nil || usage.Cost.Total != 0.5 || usage.OutputAudioTokens != 950 {
		t.Fatalf("usage = %+v", usage)
	}
	resp.Usage()
	if len(priced) != 1 || priced[0] != "openai/gpt-realtime-2.1-mini" {
		t.Errorf("priced = %v", priced)
	}
}

func TestClientSpeechStreamingWAVHeader(t *testing.T) {
	server := realtimeSpeechServer(t, []byte{1, 2, 3, 4})
	client := New(Config{OpenAIAPIKey: "k", OpenAIAPIBase: server.URL})
	resp, err := client.Speech(context.Background(), WithSpeechModel("gpt-realtime-2.1-mini"), WithSpeechInput("hi"))
	if err != nil {
		t.Fatalf("Speech: %v", err)
	}
	defer resp.Audio.Close()
	header := make([]byte, wavHeaderLen)
	if _, err := io.ReadFull(resp.Audio, header); err != nil {
		t.Fatalf("read header: %v", err)
	}
	if binary.LittleEndian.Uint32(header[4:8]) != 0xFFFFFFFF || binary.LittleEndian.Uint32(header[40:44]) != 0xFFFFFFFF {
		t.Errorf("streaming header lengths = %v", header)
	}
	rest, err := io.ReadAll(resp.Audio)
	if err != nil || len(rest) != 4 {
		t.Fatalf("rest = %v, %v", rest, err)
	}
	if err := resp.Wait(); err != nil {
		t.Fatalf("Wait: %v", err)
	}
	if resp.Usage() == nil || resp.Usage().Cost != nil {
		t.Errorf("usage = %+v", resp.Usage())
	}
}

func TestClientSpeechRawPCM(t *testing.T) {
	server := realtimeSpeechServer(t, []byte{9, 8, 7, 6})
	client := New(Config{OpenAIAPIKey: "k", OpenAIAPIBase: server.URL})
	resp, err := client.Speech(context.Background(), WithSpeechModel("gpt-realtime-2.1-mini"), WithSpeechInput("hi"), WithSpeechFormat("PCM"))
	if err != nil {
		t.Fatalf("Speech: %v", err)
	}
	data, err := resp.Bytes()
	if err != nil || string(data) != string([]byte{9, 8, 7, 6}) || resp.MIMEType != "audio/pcm" {
		t.Fatalf("data = %v, mime = %q, err = %v", data, resp.MIMEType, err)
	}
}

func TestClientSpeechRejectsUnsupportedRequests(t *testing.T) {
	client := New(Config{OpenAIAPIKey: "k", OpenAIAPIBase: "http://127.0.0.1:1"})
	for _, format := range []string{"mp3", "ogg_opus", "opus", "aac", "flac"} {
		_, err := client.Speech(context.Background(), WithSpeechModel("gpt-realtime-2.1-mini"), WithSpeechInput("hi"), WithSpeechFormat(format))
		if !errors.Is(err, ErrUnsupportedSpeechFormat) {
			t.Errorf("format %s: err = %v", format, err)
		}
	}
	if _, err := client.Speech(context.Background(), WithSpeechProvider("cloudflare"), WithSpeechModel("m"), WithSpeechInput("hi")); err == nil {
		t.Error("cloudflare speech accepted")
	}
	if _, err := client.Speech(context.Background(), WithSpeechModel("m")); err == nil {
		t.Error("empty input accepted")
	}
}

func TestClientCreateAnnotatesTranscriptionCost(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"text":  "hi",
			"usage": map[string]any{"type": "duration", "seconds": 30},
		})
	}))
	defer server.Close()
	client := New(Config{
		OpenAIAPIKey:  "k",
		OpenAIAPIBase: server.URL,
		EstimateCost: func(provider, model string, usage Usage) (*chat.UsageCost, bool) {
			if provider != "openai" || model != "whisper-1" || usage.Seconds != 30 {
				t.Errorf("EstimateCost(%q, %q, %+v)", provider, model, usage)
			}
			return &chat.UsageCost{Currency: "USD", Total: 0.003}, true
		},
	})
	resp, err := client.Create(context.Background(), WithModel("whisper-1"), WithAudioFile([]byte("RIFF....WAVE"), "a.wav", "audio/wav"))
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if resp.Usage == nil || resp.Usage.Cost == nil || resp.Usage.Cost.Total != 0.003 {
		t.Fatalf("usage = %+v", resp.Usage)
	}
}
