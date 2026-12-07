package audio

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/quailyquaily/uniai/internal/providers/doubao"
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

// ErrAudioURLRequired is returned by Task without an audio URL.
var ErrAudioURLRequired = doubao.ErrAudioURLRequired

// WithAudioURL sets the URL of the audio for providers that download it
// themselves (Doubao Speech).
func WithAudioURL(url string) Option {
	return func(r *Request) { r.URL = url }
}

// WithDoubaoMode selects the Doubao Speech API: DoubaoModeStandard (default)
// or DoubaoModeTurbo.
func WithDoubaoMode(mode string) Option {
	return func(r *Request) { r.DoubaoMode = mode }
}

// Task transcribes audio by URL with a file recognition task. The provider
// defaults to "doubao_speech", the only one supported.
//
// In the standard mode it submits the task and polls the result until the
// task ends or ctx is done; tasks can take up to 3 hours, so bound ctx. The
// turbo mode answers in one request. The model, when set, is sent as the
// X-Api-Resource-Id (default volc.seedasr.auc, or volc.bigasr.auc_turbo for
// turbo).
func (c *Client) Task(ctx context.Context, opts ...Option) (*Result, error) {
	req := BuildRequest(opts...)
	provider := req.Provider
	if provider == "" {
		provider = "doubao_speech"
	}
	if provider != "doubao_speech" {
		return nil, fmt.Errorf("audio task is not supported for provider: %s", provider)
	}
	if req.Audio != "" || len(req.Data) > 0 || req.Reader != nil {
		return nil, fmt.Errorf("doubao_speech transcribes audio by URL; use WithAudioURL instead of audio bytes")
	}
	respData, err := doubao.Transcribe(ctx, doubao.Params{
		APIKey:       c.cfg.DoubaoSpeechAPIKey,
		Base:         c.cfg.DoubaoSpeechAPIBase,
		Mode:         req.DoubaoMode,
		ResourceID:   req.Model,
		AudioURL:     req.URL,
		Options:      req.Options.Doubao,
		PollInterval: c.cfg.DoubaoSpeechPollInterval,
	})
	if err != nil {
		return nil, err
	}
	var out Result
	if err := json.Unmarshal(respData, &out); err != nil {
		return nil, err
	}
	if out.Usage != nil && out.Usage.Cost == nil && c.cfg.EstimateCost != nil {
		_, resourceID, _ := doubao.ResolveMode(req.DoubaoMode, req.Model)
		if cost, ok := c.cfg.EstimateCost(provider, resourceID, *out.Usage); ok {
			out.Usage.Cost = cost
		}
	}
	return &out, nil
}
