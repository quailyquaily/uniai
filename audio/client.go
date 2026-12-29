package audio

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/quailyquaily/uniai/chat"
	"github.com/quailyquaily/uniai/internal/providers/cloudflare"
	"github.com/quailyquaily/uniai/internal/providers/doubao"
	"github.com/quailyquaily/uniai/internal/providers/minimax"
	"github.com/quailyquaily/uniai/internal/providers/openai"
)

// ErrUnsupportedAudioFormat is returned when the input format cannot be determined.
var ErrUnsupportedAudioFormat = openai.ErrUnsupportedAudioFormat

type Config struct {
	OpenAIAPIKey        string
	OpenAIAPIBase       string
	CloudflareAccountID string
	CloudflareAPIToken  string
	CloudflareAPIBase   string
	// DoubaoSpeechAPIKey and DoubaoSpeechAPIBase configure Doubao Speech
	// (豆包语音). With an empty base each service uses its own host:
	// https://voice.cn-beijing.volces.com for synthesis and
	// https://openspeech.bytedance.com for recognition. A base that is set
	// is used for both.
	DoubaoSpeechAPIKey  string
	DoubaoSpeechAPIBase string
	// DoubaoSpeechPollInterval is the wait between Doubao Speech result
	// queries in Task; one second when zero.
	DoubaoSpeechPollInterval time.Duration

	// MiniMaxAPIKey and MiniMaxAPIBase configure MiniMax TTS and ASR. One
	// MiniMaxAPIBase works for Chat, ListModels, TTS, and ASR across the three
	// official hosts (checked 2026-12-15): https://api.minimax.io (default when
	// empty), https://api.minimax.cn, and https://api.minimaxi.com. On the
	// official hosts, a trailing /anthropic, /anthropic/v1, or /v1 suffix (any
	// case) is stripped before appending /v1/t2a_v2 or /v1/speech_to_text;
	// custom proxy paths are kept as-is.
	MiniMaxAPIKey  string
	MiniMaxAPIBase string

	// HTTPClient overrides the default HTTP client for transcription and
	// speech requests when non-nil.
	HTTPClient *http.Client

	// EstimateCost, when set, prices transcription and speech usage. The
	// provider is the one the request was routed to.
	EstimateCost func(provider, model string, usage Usage) (*chat.UsageCost, bool)
}

type Client struct {
	cfg Config
}

func New(cfg Config) *Client {
	return &Client{cfg: cfg}
}

func (c *Client) Create(ctx context.Context, opts ...Option) (*Result, error) {
	req := BuildRequest(opts...)
	provider := req.Provider
	if provider == "" {
		provider = pickProviderByModel(req.Model)
	}
	if provider == "" {
		return nil, fmt.Errorf("provider not set")
	}

	var (
		respData []byte
		err      error
		// pricingModel is the model the usage is priced as.
		pricingModel = req.Model
	)
	switch provider {
	case "openai":
		input := openai.InputAudio{
			Filename: req.Filename,
			MIMEType: req.MIMEType,
		}
		if len(req.Data) == 0 && req.Reader != nil {
			input.Reader = req.Reader
		} else {
			data, decodeErr := requestAudioBytes(req)
			if decodeErr != nil {
				return nil, decodeErr
			}
			input.Data = data
		}
		respData, err = openai.TranscribeWithClient(ctx, c.cfg.HTTPClient, c.cfg.OpenAIAPIKey, c.cfg.OpenAIAPIBase, req.Model, input, req.Options.OpenAI)
	case "cloudflare":
		audio := req.Audio
		data := req.Data
		if len(data) == 0 && req.Reader != nil {
			if data, err = io.ReadAll(req.Reader); err != nil {
				return nil, fmt.Errorf("read audio: %w", err)
			}
		}
		if len(data) > 0 {
			audio = base64.StdEncoding.EncodeToString(data)
		}
		respData, err = cloudflare.TranscribeWithClient(ctx, c.cfg.HTTPClient, c.cfg.CloudflareAPIToken, c.cfg.CloudflareAPIBase, c.cfg.CloudflareAccountID, req.Model, audio, req.Options.Cloudflare)
	case "doubao_speech":
		respData, pricingModel, err = c.transcribeDoubao(ctx, req)
	case "minimax":
		respData, pricingModel, err = c.transcribeMiniMax(ctx, req)
	default:
		return nil, fmt.Errorf("unknown provider: %s", provider)
	}
	if err != nil {
		return nil, err
	}

	var out Result
	if err := json.Unmarshal(respData, &out); err != nil {
		return nil, err
	}
	if out.Usage != nil && out.Usage.Cost == nil && c.cfg.EstimateCost != nil {
		if cost, ok := c.cfg.EstimateCost(provider, pricingModel, *out.Usage); ok {
			out.Usage.Cost = cost
		}
	}
	return &out, nil
}

// Speech synthesizes Input. OpenAI ("openai", the default provider) requests
// run over the Realtime API, so Model must be a Realtime model such as
// "gpt-realtime-2.1-mini". Doubao Speech ("doubao_speech") requests use the
// TTS 3.0 HTTP streaming API and need Voice, a TTS 3.0 voice ID.
//
// Speech returns once the first audio arrives; setup, authentication and
// model errors are returned here. The rest of the clip streams through
// SpeechResult.Audio, and ctx must stay live until it has been read.
func (c *Client) Speech(ctx context.Context, opts ...SpeechOption) (*SpeechResult, error) {
	req := BuildSpeechRequest(opts...)
	provider := req.Provider
	if provider == "" {
		provider = "openai"
	}
	format := strings.ToLower(strings.TrimSpace(req.Format))

	switch provider {
	case "openai":
		if format == "" {
			format = SpeechFormatWAV
		}
		spec, ok := speechFormats[format]
		if !ok {
			return nil, fmt.Errorf("%w: %q; openai realtime speech supports wav, pcm, pcmu and pcma", ErrUnsupportedSpeechFormat, req.Format)
		}
		stream, err := openai.Speak(ctx, c.cfg.OpenAIAPIKey, c.cfg.OpenAIAPIBase, openai.SpeechParams{
			Model:        req.Model,
			Input:        req.Input,
			Voice:        req.Voice,
			Instructions: req.Instructions,
			Format:       spec.realtime,
			Speed:        req.Speed,
			Options:      req.Options.OpenAI,
			HTTPClient:   c.cfg.HTTPClient,
		})
		if err != nil {
			var rtErr *openai.RealtimeError
			if errors.As(err, &rtErr) {
				return nil, realtimeError(err, c.speechCost(provider, rtErr.Model, req.Model))
			}
			return nil, err
		}
		session := &openaiSpeechSession{SpeechStream: stream, cost: c.speechCost(provider, stream.Model, req.Model)}
		result := &SpeechResult{
			Audio:           session.audio(),
			Format:          format,
			MIMEType:        spec.mimeType,
			SampleRate:      spec.sampleRate,
			Model:           stream.Model,
			InputCharacters: utf8.RuneCountInString(req.Input),
			session:         session,
			cost:            session.cost,
			fixWAVHeader:    spec.wav,
		}
		if spec.wav {
			result.Audio = withPrefix(wavStreamHeader(spec.sampleRate, 1, 16), result.Audio)
		}
		return result, nil
	case "doubao_speech":
		if format == "" {
			format = SpeechFormatMP3
		}
		spec, ok := doubaoSpeechFormats[format]
		if !ok {
			return nil, fmt.Errorf("%w: %q; doubao speech supports mp3, pcm and ogg_opus", ErrUnsupportedSpeechFormat, req.Format)
		}
		stream, err := doubao.Speak(ctx, c.cfg.DoubaoSpeechAPIKey, c.cfg.DoubaoSpeechAPIBase, doubao.SpeechParams{
			Model:        req.Model,
			Input:        req.Input,
			Voice:        req.Voice,
			Instructions: req.Instructions,
			Format:       spec.format,
			Speed:        req.Speed,
			Options:      req.Options.Doubao,
			HTTPClient:   c.cfg.HTTPClient,
		})
		if err != nil {
			return nil, err
		}
		return &SpeechResult{
			Audio:           stream.Audio,
			Format:          format,
			MIMEType:        spec.mimeType,
			SampleRate:      stream.SampleRate,
			Model:           stream.Model,
			InputCharacters: utf8.RuneCountInString(req.Input),
			session:         doubaoSpeechSession{stream},
			cost:            c.speechCost(provider, stream.Model, req.Model),
		}, nil
	case "minimax":
		if format == "" {
			format = SpeechFormatMP3
		}
		spec, ok := minimaxSpeechFormats[format]
		if !ok {
			return nil, fmt.Errorf("%w: %q; minimax speech supports mp3, pcm, wav and flac", ErrUnsupportedSpeechFormat, req.Format)
		}
		stream, err := minimax.Speak(ctx, c.cfg.MiniMaxAPIKey, c.cfg.MiniMaxAPIBase, minimax.SpeechParams{
			Model:      req.Model,
			Input:      req.Input,
			Voice:      req.Voice,
			Format:     spec.format,
			Speed:      req.Speed,
			Options:    req.Options.MiniMax,
			HTTPClient: c.cfg.HTTPClient,
		})
		if err != nil {
			return nil, err
		}
		return &SpeechResult{
			Audio:           stream.Audio,
			Format:          format,
			MIMEType:        spec.mimeType,
			SampleRate:      stream.SampleRate,
			Model:           stream.Model,
			InputCharacters: utf8.RuneCountInString(req.Input),
			session:         minimaxSpeechSession{stream},
			cost:            c.speechCost(provider, stream.Model, req.Model),
		}, nil
	default:
		return nil, fmt.Errorf("speech is not supported for provider: %s", provider)
	}
}

// speechCost prices speech usage by the reported model, then by the requested
// one. It is nil without a pricing catalog.
func (c *Client) speechCost(provider, reported, requested string) func(Usage) (*chat.UsageCost, bool) {
	if c.cfg.EstimateCost == nil {
		return nil
	}
	return func(usage Usage) (*chat.UsageCost, bool) {
		if cost, ok := c.cfg.EstimateCost(provider, reported, usage); ok {
			return cost, true
		}
		if requested != "" && requested != reported {
			return c.cfg.EstimateCost(provider, requested, usage)
		}
		return nil, false
	}
}

func requestAudioBytes(req *Request) ([]byte, error) {
	if len(req.Data) > 0 {
		return req.Data, nil
	}
	if req.Audio == "" {
		return nil, fmt.Errorf("audio is required")
	}
	data, err := decodeBase64Audio(req.Audio)
	if err != nil {
		return nil, fmt.Errorf("decode base64 audio: %w", err)
	}
	return data, nil
}

// decodeBase64Audio accepts standard or URL-safe base64, padded or not, and
// strips a data URL prefix ("data:audio/ogg;base64,...").
func decodeBase64Audio(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "data:") {
		if idx := strings.Index(s, ","); idx >= 0 {
			s = s[idx+1:]
		}
	}
	encodings := []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding}
	var lastErr error
	for _, enc := range encodings {
		data, err := enc.DecodeString(s)
		if err == nil {
			return data, nil
		}
		lastErr = err
	}
	return nil, lastErr
}

func pickProviderByModel(model string) string {
	if strings.HasPrefix(model, "@cf/") {
		return "cloudflare"
	}
	return "openai"
}
