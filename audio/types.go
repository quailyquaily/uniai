package audio

import (
	"io"

	"github.com/quailyquaily/uniai/chat"
	"github.com/quailyquaily/uniai/jsonmap"
)

type JSONMap = jsonmap.JSONMap

type Options struct {
	OpenAI     JSONMap `json:"openai_options,omitempty"`
	Cloudflare JSONMap `json:"cloudflare_options,omitempty"`
	// Doubao fields are merged into the Doubao Speech "request" object
	// (enable_itn, enable_punc, corpus, ...); format, codec, rate, bits,
	// channel and language go to the "audio" object. uniai sets model_name
	// and show_utterances, and the audio (url or data) comes from the input
	// options. The map is not modified.
	Doubao JSONMap `json:"doubao_options,omitempty"`
	// MiniMax fields are sent as multipart form fields in MiniMax ASR requests
	// (e.g. language, timestamp_level). Fields uniai sets itself (file, model,
	// stream) cannot be overridden; response_format defaults to "verbose_json".
	// The map is not modified.
	MiniMax JSONMap `json:"minimax_options,omitempty"`
}

type Request struct {
	Provider string `json:"provider,omitempty"`
	Model    string `json:"model,omitempty"`
	// Audio is the base64-encoded input. Data takes precedence when both are set.
	Audio string `json:"audio,omitempty"`
	// Data is the raw audio input.
	Data []byte `json:"-"`
	// Reader streams the audio input when Data is empty. OpenAI uploads it
	// without buffering; Cloudflare and Doubao Speech read it fully to
	// base64-encode it.
	Reader io.Reader `json:"-"`
	// Filename and MIMEType describe the input format (e.g. "voice.ogg",
	// "audio/ogg"). OpenAI needs one of them, or sniffable content.
	Filename string `json:"filename,omitempty"`
	MIMEType string `json:"mime_type,omitempty"`
	// URL is the audio location for providers that download it themselves
	// (Doubao Speech, through Client.Task).
	URL string `json:"url,omitempty"`
	// DoubaoMode selects the Doubao Speech API for Task: "standard"
	// (default, asynchronous submit and query) or "turbo" (synchronous).
	// Create always uses "turbo", the only API that takes audio bytes.
	DoubaoMode string  `json:"doubao_mode,omitempty"`
	Options    Options `json:"options,omitempty"`
}

type Segment struct {
	ID      int     `json:"id,omitempty"`
	Start   float64 `json:"start"`
	End     float64 `json:"end"`
	Speaker string  `json:"speaker,omitempty"`
	Text    string  `json:"text,omitempty"`
}

// Usage is reported by transcription and speech models. Type is "tokens"
// (OpenAI gpt-4o-transcribe family, Realtime speech), "duration" (whisper-1,
// Doubao Speech, MiniMax asr-1.0, billed by Seconds), or "characters"
// (MiniMax TTS, billed by Characters; Seconds is also set when reported).
//
// InputTokens includes cached tokens; Cached*Tokens break them down. Output
// details are set for speech, where the response carries audio and text.
type Usage struct {
	Type              string  `json:"type,omitempty"`
	InputTokens       int     `json:"input_tokens,omitempty"`
	InputTextTokens   int     `json:"input_text_tokens,omitempty"`
	InputAudioTokens  int     `json:"input_audio_tokens,omitempty"`
	CachedInputTokens int     `json:"cached_input_tokens,omitempty"`
	CachedTextTokens  int     `json:"cached_text_tokens,omitempty"`
	CachedAudioTokens int     `json:"cached_audio_tokens,omitempty"`
	OutputTokens      int     `json:"output_tokens,omitempty"`
	OutputTextTokens  int     `json:"output_text_tokens,omitempty"`
	OutputAudioTokens int     `json:"output_audio_tokens,omitempty"`
	TotalTokens       int     `json:"total_tokens,omitempty"`
	Characters        int     `json:"characters,omitempty"`
	Seconds           float64 `json:"seconds,omitempty"`
	// Cost is a local estimate from the pricing catalog, when a rule matches.
	Cost *chat.UsageCost `json:"cost,omitempty"`
}

type Result struct {
	Text     string    `json:"text,omitempty"`
	Language string    `json:"language,omitempty"`
	Duration float64   `json:"duration,omitempty"`
	Segments []Segment `json:"segments,omitempty"`
	Usage    *Usage    `json:"usage,omitempty"`
	Raw      any       `json:"raw,omitempty"`
}

type Option func(*Request)

func BuildRequest(opts ...Option) *Request {
	req := &Request{}
	for _, opt := range opts {
		if opt != nil {
			opt(req)
		}
	}
	return req
}

func Audio(model, audioBase64 string) Option {
	return func(r *Request) {
		r.Model = model
		r.Audio = audioBase64
	}
}

func WithModel(model string) Option {
	return func(r *Request) { r.Model = model }
}

func WithProvider(provider string) Option {
	return func(r *Request) { r.Provider = provider }
}

func WithAudio(audioBase64 string) Option {
	return func(r *Request) { r.Audio = audioBase64 }
}

// WithAudioFile sets raw audio bytes with an optional filename and MIME type,
// avoiding a base64 round trip.
func WithAudioFile(data []byte, filename, mimeType string) Option {
	return func(r *Request) {
		r.Data = data
		r.Filename = filename
		r.MIMEType = mimeType
	}
}

// WithAudioReader streams audio from r (e.g. an HTTP response body) with an
// optional filename and MIME type. The caller owns r and closes it.
func WithAudioReader(reader io.Reader, filename, mimeType string) Option {
	return func(r *Request) {
		r.Reader = reader
		r.Filename = filename
		r.MIMEType = mimeType
	}
}

func WithOptions(opts Options) Option {
	return func(r *Request) { r.Options = opts }
}
