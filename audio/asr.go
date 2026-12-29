package audio

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/quailyquaily/uniai/internal/providers/doubao"
	"github.com/quailyquaily/uniai/internal/providers/minimax"
)

// Doubao Speech modes for WithDoubaoMode.
const (
	DoubaoModeStandard = doubao.ModeStandard
	DoubaoModeTurbo    = doubao.ModeTurbo
)

// Doubao Speech resource IDs, usable as the model.
const (
	DoubaoResourceStandard   = doubao.ResourceStandard
	DoubaoResourceStandardV1 = doubao.ResourceStandardV1
	DoubaoResourceTurbo      = doubao.ResourceTurbo
)

// DoubaoStatusError is a failed Doubao Speech status (X-Api-Status-Code).
type DoubaoStatusError = doubao.StatusError

// MiniMaxTranscriptionError is a failed MiniMax ASR response.
type MiniMaxTranscriptionError = minimax.TranscriptionError

var (
	// ErrAudioURLRequired is returned by Task without an audio URL.
	ErrAudioURLRequired = doubao.ErrAudioURLRequired
	// ErrDoubaoAPIKeyRequired is returned when the official Doubao Speech
	// host is called without DoubaoSpeechAPIKey.
	ErrDoubaoAPIKeyRequired = doubao.ErrAPIKeyRequired
	// ErrDoubaoAudioTooLarge is returned for audio over the turbo API's
	// 100 MB limit on the official host.
	ErrDoubaoAudioTooLarge = doubao.ErrAudioTooLarge
	// ErrMiniMaxAPIKeyRequired is returned when MiniMax is called without
	// MiniMaxAPIKey.
	ErrMiniMaxAPIKeyRequired = minimax.ErrMissingAPIKey
	// ErrMiniMaxAudioTooLarge is returned for audio over the 50 MB limit on
	// the official MiniMax host.
	ErrMiniMaxAudioTooLarge = minimax.ErrAudioTooLarge
)

// doubaoError makes Doubao format errors match ErrUnsupportedAudioFormat.
func doubaoError(err error) error {
	if errors.Is(err, doubao.ErrUnsupportedAudioFormat) {
		return formatError{err}
	}
	return err
}

// minimaxError makes MiniMax format errors match ErrUnsupportedAudioFormat.
func minimaxError(err error) error {
	if errors.Is(err, minimax.ErrUnsupportedAudioFormat) {
		return formatError{err}
	}
	return err
}

type formatError struct{ err error }

func (e formatError) Error() string   { return e.err.Error() }
func (e formatError) Unwrap() []error { return []error{e.err, ErrUnsupportedAudioFormat} }

// WithAudioURL sets the URL of the audio for providers that download it
// themselves (Doubao Speech).
func WithAudioURL(url string) Option {
	return func(r *Request) { r.URL = url }
}

// WithDoubaoMode selects the Doubao Speech API of Task: DoubaoModeStandard
// (default) or DoubaoModeTurbo. Create always uses the turbo API and rejects
// DoubaoModeStandard.
func WithDoubaoMode(mode string) Option {
	return func(r *Request) { r.DoubaoMode = mode }
}

// transcribeDoubao sends audio bytes, base64 audio, or a reader to the
// Doubao Speech turbo API in one request. It returns the resource ID the
// usage is priced as.
func (c *Client) transcribeDoubao(ctx context.Context, req *Request) ([]byte, string, error) {
	if req.URL != "" {
		return nil, "", fmt.Errorf("doubao_speech: Create (uniai Client.Audio) takes audio bytes or a reader; transcribe a URL with Task (uniai Client.AudioTask)")
	}
	mode := req.DoubaoMode
	if mode == "" {
		mode = DoubaoModeTurbo
	}
	if !strings.EqualFold(strings.TrimSpace(mode), DoubaoModeTurbo) {
		return nil, "", fmt.Errorf("doubao_speech: only the turbo API accepts audio bytes; the standard API takes a URL through Task (uniai Client.AudioTask)")
	}
	var data []byte
	switch {
	case len(req.Data) > 0:
		data = req.Data
	case req.Audio != "":
		decoded, err := decodeBase64Audio(req.Audio)
		if err != nil {
			return nil, "", fmt.Errorf("decode base64 audio: %w", err)
		}
		data = decoded
	case req.Reader != nil:
		read, err := doubao.ReadAudio(req.Reader, c.cfg.DoubaoSpeechAPIBase)
		if err != nil {
			return nil, "", fmt.Errorf("read audio: %w", err)
		}
		data = read
	}
	if len(data) == 0 {
		return nil, "", fmt.Errorf("audio is required")
	}
	params := doubao.Params{
		APIKey:     c.cfg.DoubaoSpeechAPIKey,
		Base:       c.cfg.DoubaoSpeechAPIBase,
		Mode:       DoubaoModeTurbo,
		ResourceID: req.Model,
		AudioData:  data,
		Filename:   req.Filename,
		MIMEType:   req.MIMEType,
		Options:    req.Options.Doubao,
		HTTPClient: c.cfg.HTTPClient,
	}
	_, resourceID, err := doubao.ResolveParams(params)
	if err != nil {
		return nil, "", err
	}
	respData, err := doubao.Transcribe(ctx, params)
	return respData, resourceID, doubaoError(err)
}

// transcribeMiniMax sends audio bytes, base64 audio, or a reader to MiniMax's
// synchronous /v1/speech_to_text endpoint. It returns the model name used for
// pricing.
func (c *Client) transcribeMiniMax(ctx context.Context, req *Request) ([]byte, string, error) {
	if req.URL != "" && len(req.Data) == 0 && req.Reader == nil && req.Audio == "" {
		return nil, "", fmt.Errorf("minimax: audio bytes or reader is required (URL transcription is not supported)")
	}
	input := minimax.InputAudio{
		Filename: req.Filename,
		MIMEType: req.MIMEType,
	}
	if len(req.Data) == 0 && req.Reader != nil {
		input.Reader = req.Reader
	} else {
		data, err := requestAudioBytes(req)
		if err != nil {
			return nil, "", err
		}
		input.Data = data
	}
	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = minimax.DefaultASRModel
	}
	respData, err := minimax.TranscribeWithClient(ctx, c.cfg.HTTPClient, c.cfg.MiniMaxAPIKey, c.cfg.MiniMaxAPIBase, model, input, req.Options.MiniMax)
	return respData, model, minimaxError(err)
}

// Task transcribes audio with a provider task API. The provider defaults to
// "doubao_speech".
//
// For "doubao_speech", Task transcribes audio by URL: in standard mode it
// submits the task and polls until the task ends or ctx is done (tasks can
// take up to 3 hours, so bound ctx); in turbo mode it answers in one request.
// The model, when set, is sent as X-Api-Resource-Id (default volc.seedasr.auc,
// or volc.bigasr.auc_turbo for turbo).
//
// For "minimax", MiniMax has no async ASR task API, so Task performs the same
// synchronous /v1/speech_to_text upload as Create.
func (c *Client) Task(ctx context.Context, opts ...Option) (*Result, error) {
	req := BuildRequest(opts...)
	provider := req.Provider
	if provider == "" {
		provider = "doubao_speech"
	}
	switch provider {
	case "minimax":
		return c.Create(ctx, opts...)
	case "doubao_speech":
	default:
		return nil, fmt.Errorf("audio task is not supported for provider: %s", provider)
	}
	if req.Audio != "" || len(req.Data) > 0 || req.Reader != nil {
		return nil, fmt.Errorf("doubao_speech: Task takes a URL (WithAudioURL); send audio bytes or a reader with Create (uniai Client.Audio)")
	}
	params := doubao.Params{
		APIKey:       c.cfg.DoubaoSpeechAPIKey,
		Base:         c.cfg.DoubaoSpeechAPIBase,
		Mode:         req.DoubaoMode,
		ResourceID:   req.Model,
		AudioURL:     req.URL,
		Options:      req.Options.Doubao,
		PollInterval: c.cfg.DoubaoSpeechPollInterval,
		HTTPClient:   c.cfg.HTTPClient,
	}
	respData, err := doubao.Transcribe(ctx, params)
	if err != nil {
		return nil, doubaoError(err)
	}
	var out Result
	if err := json.Unmarshal(respData, &out); err != nil {
		return nil, err
	}
	if out.Usage != nil && out.Usage.Cost == nil && c.cfg.EstimateCost != nil {
		_, resourceID, _ := doubao.ResolveParams(params)
		if cost, ok := c.cfg.EstimateCost(provider, resourceID, *out.Usage); ok {
			out.Usage.Cost = cost
		}
	}
	return &out, nil
}
