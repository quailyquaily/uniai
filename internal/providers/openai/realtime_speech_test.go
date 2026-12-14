package openai

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/quailyquaily/uniai/jsonmap"
)

// fakeRealtime runs script against each connection. The script receives the
// client events through recv and sends server events through send.
func fakeRealtime(t *testing.T, script func(r *http.Request, recv func() map[string]any, send func(map[string]any))) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Errorf("accept: %v", err)
			return
		}
		defer conn.CloseNow()
		ctx := r.Context()
		recv := func() map[string]any {
			_, data, err := conn.Read(ctx)
			if err != nil {
				return nil
			}
			var ev map[string]any
			if err := json.Unmarshal(data, &ev); err != nil {
				t.Errorf("client event is not JSON: %s", data)
			}
			return ev
		}
		send := func(ev map[string]any) {
			data, _ := json.Marshal(ev)
			_ = conn.Write(ctx, websocket.MessageText, data)
		}
		script(r, recv, send)
		// Wait for the client to close.
		for recv() != nil {
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func audioDelta(data []byte) map[string]any {
	return map[string]any{"type": "response.output_audio.delta", "delta": base64.StdEncoding.EncodeToString(data)}
}

func responseDone(status string, details map[string]any) map[string]any {
	resp := map[string]any{
		"status": status,
		"usage": map[string]any{
			"input_tokens": 120, "output_tokens": 300, "total_tokens": 420,
			"input_token_details": map[string]any{
				"text_tokens": 120, "audio_tokens": 0, "cached_tokens": 64,
				"cached_tokens_details": map[string]any{"text_tokens": 64, "audio_tokens": 0},
			},
			"output_token_details": map[string]any{"text_tokens": 20, "audio_tokens": 280},
		},
	}
	if details != nil {
		resp["status_details"] = details
	}
	return map[string]any{"type": "response.done", "response": resp}
}

func TestSpeakStreamsRealtimeAudio(t *testing.T) {
	var events []map[string]any
	server := fakeRealtime(t, func(r *http.Request, recv func() map[string]any, send func(map[string]any)) {
		if r.URL.Path != "/v1/realtime" || r.URL.Query().Get("model") != "gpt-realtime-2.1-mini" {
			t.Errorf("url = %s", r.URL)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer test-key" {
			t.Errorf("authorization = %q", got)
		}
		send(map[string]any{"type": "session.created", "session": map[string]any{"model": "gpt-realtime-2.1-mini"}})
		events = append(events, recv())
		send(map[string]any{"type": "session.updated"})
		events = append(events, recv(), recv())
		send(map[string]any{"type": "response.created"})
		send(audioDelta([]byte("abc")))
		send(map[string]any{"type": "response.output_audio_transcript.delta", "delta": "Hello "})
		send(audioDelta([]byte("def")))
		send(map[string]any{"type": "response.output_audio_transcript.done", "transcript": "Hello from uniai."})
		send(responseDone("completed", nil))
	})

	options := jsonmap.JSONMap{"max_output_tokens": 2048}
	stream, err := Speak(context.Background(), "test-key", server.URL, SpeechParams{
		Model:        "gpt-realtime-2.1-mini",
		Input:        "Hello from uniai.",
		Voice:        "marin",
		Instructions: "Speak calmly.",
		Format:       RealtimeAudioPCM,
		Speed:        1.25,
		Options:      options,
	})
	if err != nil {
		t.Fatalf("Speak: %v", err)
	}
	if stream.Usage() != nil {
		t.Fatalf("usage before the stream ended")
	}
	data, err := io.ReadAll(stream.Audio)
	if err != nil {
		t.Fatalf("read audio: %v", err)
	}
	if string(data) != "abcdef" {
		t.Fatalf("audio = %q", data)
	}
	if err := stream.Wait(); err != nil {
		t.Fatalf("Wait: %v", err)
	}
	if stream.Model != "gpt-realtime-2.1-mini" {
		t.Errorf("model = %q", stream.Model)
	}
	if got := stream.Transcript(); got != "Hello from uniai." {
		t.Errorf("transcript = %q", got)
	}
	usage := stream.Usage()
	if usage == nil || usage.InputTokens != 120 || usage.OutputTokenDetails.AudioTokens != 280 || usage.InputTokenDetails.CachedTokensDetails.TextTokens != 64 {
		t.Fatalf("usage = %+v", usage)
	}
	if !reflect.DeepEqual(options, jsonmap.JSONMap{"max_output_tokens": 2048}) {
		t.Errorf("caller options changed: %v", options)
	}

	if len(events) != 3 {
		t.Fatalf("client events = %v", events)
	}
	update := events[0]
	if update["type"] != "session.update" {
		t.Fatalf("first event = %v", update)
	}
	session := update["session"].(map[string]any)
	if session["type"] != "realtime" || session["max_output_tokens"] != float64(2048) {
		t.Errorf("session = %v", session)
	}
	if !reflect.DeepEqual(session["output_modalities"], []any{"audio"}) {
		t.Errorf("output_modalities = %v", session["output_modalities"])
	}
	instructions, _ := session["instructions"].(string)
	if !strings.HasPrefix(instructions, realtimeSpeechInstructions) || !strings.HasSuffix(instructions, "Speak calmly.") {
		t.Errorf("instructions = %q", instructions)
	}
	audio := session["audio"].(map[string]any)
	output := audio["output"].(map[string]any)
	if !reflect.DeepEqual(output["format"], map[string]any{"type": "audio/pcm", "rate": float64(24000)}) || output["voice"] != "marin" || output["speed"] != 1.25 {
		t.Errorf("audio.output = %v", output)
	}
	input := audio["input"].(map[string]any)
	if td, ok := input["turn_detection"]; !ok || td != nil {
		t.Errorf("turn_detection = %v (present %v)", td, ok)
	}
	item := events[1]["item"].(map[string]any)
	content := item["content"].([]any)[0].(map[string]any)
	if events[1]["type"] != "conversation.item.create" || item["role"] != "user" || content["type"] != "input_text" || content["text"] != "Hello from uniai." {
		t.Errorf("item event = %v", events[1])
	}
	if events[2]["type"] != "response.create" || !reflect.DeepEqual(events[2]["response"], map[string]any{"output_modalities": []any{"audio"}}) {
		t.Errorf("response event = %v", events[2])
	}
}

func TestSpeakReturnsSetupErrors(t *testing.T) {
	server := fakeRealtime(t, func(r *http.Request, recv func() map[string]any, send func(map[string]any)) {
		send(map[string]any{"type": "session.created", "session": map[string]any{}})
		recv()
		send(map[string]any{"type": "error", "error": map[string]any{"type": "invalid_request_error", "code": "invalid_value", "message": "bad voice", "param": "session.audio.output.voice"}})
	})
	_, err := Speak(context.Background(), "k", server.URL, SpeechParams{Model: "gpt-realtime-2.1-mini", Input: "hi", Voice: "nope"})
	var rtErr *RealtimeError
	if !errors.As(err, &rtErr) || rtErr.Code != "invalid_value" || rtErr.Param != "session.audio.output.voice" {
		t.Fatalf("err = %v", err)
	}
}

func TestSpeakReportsFailedResponseBeforeAudio(t *testing.T) {
	server := fakeRealtime(t, func(r *http.Request, recv func() map[string]any, send func(map[string]any)) {
		send(map[string]any{"type": "session.created"})
		recv()
		send(map[string]any{"type": "session.updated"})
		recv()
		recv()
		send(responseDone("failed", map[string]any{"type": "failed", "error": map[string]any{"type": "server_error", "code": "boom", "message": "upstream"}}))
	})
	_, err := Speak(context.Background(), "k", server.URL, SpeechParams{Model: "m", Input: "hi"})
	var rtErr *RealtimeError
	if !errors.As(err, &rtErr) || rtErr.Status != "failed" || rtErr.Code != "boom" {
		t.Fatalf("err = %v", err)
	}
	if rtErr.Usage == nil || rtErr.Usage.TotalTokens != 420 || rtErr.Usage.OutputTokenDetails.AudioTokens != 280 {
		t.Fatalf("usage = %+v", rtErr.Usage)
	}
	if rtErr.Model != "m" {
		t.Errorf("model = %q", rtErr.Model)
	}
}

func TestSpeakEndsStreamWithIncompleteResponse(t *testing.T) {
	server := fakeRealtime(t, func(r *http.Request, recv func() map[string]any, send func(map[string]any)) {
		send(map[string]any{"type": "session.created"})
		recv()
		send(map[string]any{"type": "session.updated"})
		recv()
		recv()
		send(audioDelta([]byte("partial")))
		send(responseDone("incomplete", map[string]any{"type": "incomplete", "reason": "max_output_tokens"}))
	})
	stream, err := Speak(context.Background(), "k", server.URL, SpeechParams{Model: "m", Input: "hi"})
	if err != nil {
		t.Fatalf("Speak: %v", err)
	}
	data, err := io.ReadAll(stream.Audio)
	var rtErr *RealtimeError
	if string(data) != "partial" || !errors.As(err, &rtErr) || rtErr.Reason != "max_output_tokens" {
		t.Fatalf("data = %q, err = %v", data, err)
	}
	if stream.Wait() == nil || stream.Usage() == nil {
		t.Fatalf("Wait = %v, usage = %v", stream.Wait(), stream.Usage())
	}
}

func TestSpeakCloseStopsSession(t *testing.T) {
	server := fakeRealtime(t, func(r *http.Request, recv func() map[string]any, send func(map[string]any)) {
		send(map[string]any{"type": "session.created"})
		recv()
		send(map[string]any{"type": "session.updated"})
		recv()
		recv()
		send(audioDelta([]byte("first")))
		// Never finish the response.
	})
	stream, err := Speak(context.Background(), "k", server.URL, SpeechParams{Model: "m", Input: "hi"})
	if err != nil {
		t.Fatalf("Speak: %v", err)
	}
	buf := make([]byte, 5)
	if _, err := io.ReadFull(stream.Audio, buf); err != nil || string(buf) != "first" {
		t.Fatalf("read = %q, %v", buf, err)
	}
	_ = stream.Audio.Close()
	select {
	case <-stream.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("session did not end after Close")
	}
	if stream.Wait() == nil {
		t.Fatal("Wait returned nil for a stopped session")
	}
}

func TestSpeakDialErrorIncludesBody(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"message":"bad key"}}`))
	}))
	defer server.Close()
	_, err := Speak(context.Background(), "k", server.URL, SpeechParams{Model: "m", Input: "hi"})
	if err == nil || !strings.Contains(err.Error(), "401") || !strings.Contains(err.Error(), "bad key") {
		t.Fatalf("err = %v", err)
	}
}

func TestBuildRealtimeSpeechSessionRejectsConflicts(t *testing.T) {
	tests := []struct {
		name     string
		params   SpeechParams
		official bool
		want     string
	}{
		{"reserved type", SpeechParams{Options: jsonmap.JSONMap{"type": "transcription"}}, false, `"type"`},
		{"reserved instructions", SpeechParams{Options: jsonmap.JSONMap{"instructions": "x"}}, false, `"instructions"`},
		{"reserved modalities", SpeechParams{Options: jsonmap.JSONMap{"output_modalities": []string{"text"}}}, false, `"output_modalities"`},
		{"raw format", SpeechParams{Options: jsonmap.JSONMap{"audio": map[string]any{"output": map[string]any{"format": map[string]any{"type": "audio/pcmu"}}}}}, false, "audio.output.format"},
		{"raw turn detection", SpeechParams{Options: jsonmap.JSONMap{"audio": map[string]any{"input": map[string]any{"turn_detection": map[string]any{"type": "server_vad"}}}}}, false, "turn_detection"},
		{"speech endpoint field", SpeechParams{Options: jsonmap.JSONMap{"speed": 1.0}}, false, "/audio/speech"},
		{"voice twice", SpeechParams{Voice: "marin", Options: jsonmap.JSONMap{"audio": map[string]any{"output": map[string]any{"voice": "cedar"}}}}, false, "voice"},
		{"speed twice", SpeechParams{Speed: 1.2, Options: jsonmap.JSONMap{"audio": map[string]any{"output": map[string]any{"speed": 1.1}}}}, false, "speed"},
		{"audio not object", SpeechParams{Options: jsonmap.JSONMap{"audio": "x"}}, false, `"audio" must be an object`},
		{"speed too fast", SpeechParams{Speed: 2}, true, "outside"},
		{"raw speed too slow", SpeechParams{Options: jsonmap.JSONMap{"audio": map[string]any{"output": map[string]any{"speed": 0.1}}}}, true, "outside"},
		{"unknown format", SpeechParams{Format: "audio/mp3"}, false, "unsupported"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := buildRealtimeSpeechSession(tt.params, tt.official)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want %q", err, tt.want)
			}
		})
	}
}

func TestBuildRealtimeSpeechSessionAllowsRawFields(t *testing.T) {
	session, err := buildRealtimeSpeechSession(SpeechParams{
		Format:  RealtimeAudioPCMU,
		Speed:   3, // a compatible server may allow more than OpenAI's 1.5
		Options: jsonmap.JSONMap{"audio": map[string]any{"output": map[string]any{"voice": map[string]any{"id": "voice_123"}}}},
	}, false)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	output := session["audio"].(map[string]any)["output"].(map[string]any)
	if !reflect.DeepEqual(output["voice"], map[string]any{"id": "voice_123"}) || output["speed"] != 3.0 || !reflect.DeepEqual(output["format"], map[string]any{"type": "audio/pcmu"}) {
		t.Fatalf("audio.output = %v", output)
	}
	if instructions := session["instructions"]; instructions != realtimeSpeechInstructions {
		t.Fatalf("instructions = %v", instructions)
	}
}

func TestRealtimeURL(t *testing.T) {
	tests := map[string]string{
		"":                           "wss://api.openai.com/v1/realtime?model=gpt-realtime-2.1-mini",
		"https://api.openai.com/v1/": "wss://api.openai.com/v1/realtime?model=gpt-realtime-2.1-mini",
		"http://localhost:8080":      "ws://localhost:8080/v1/realtime?model=gpt-realtime-2.1-mini",
		"https://proxy.example/x/v1": "wss://proxy.example/x/v1/realtime?model=gpt-realtime-2.1-mini",
	}
	for base, want := range tests {
		got, err := realtimeURL(base, "gpt-realtime-2.1-mini")
		if err != nil || got != want {
			t.Errorf("realtimeURL(%q) = %q, %v; want %q", base, got, err, want)
		}
	}
	if _, err := realtimeURL("ftp://x", "m"); err == nil {
		t.Error("ftp base accepted")
	}
}
