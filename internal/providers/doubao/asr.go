// Package doubao implements Doubao Speech (豆包语音) file recognition on
// Volcengine's openspeech hosts. It is not OpenAI-compatible: requests
// authenticate with X-Api-Key and report status in response headers.
//
// Sources, checked 2026-12-08:
//   - standard submit: https://docs.volcengine.com/docs/doubao-voice/task-submission-http-1
//   - standard query: https://docs.volcengine.com/docs/doubao-voice/result-query-http-1
//   - turbo (极速版, synchronous): https://docs.volcengine.com/docs/6561/2608628
//   - versions compared: https://docs.volcengine.com/docs/doubao-voice/access-must-read-1
//   - error codes: https://docs.volcengine.com/docs/doubao-voice/error-code-query
//
// Both file APIs take the audio as a URL that Volcengine downloads; uniai does
// not upload audio bytes to them. Streaming recognition over WebSocket
// (volc.seedasr.sauc.*) is not implemented.
package doubao

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/lyricat/goutils/structs"
	"github.com/quailyquaily/uniai/internal/httputil"
)

const (
	// DefaultAPIBase is the official Doubao Speech host.
	DefaultAPIBase = "https://openspeech.bytedance.com"

	// ResourceStandard is the Doubao ASR 2.0 file recognition resource, the
	// default for the asynchronous submit/query API.
	ResourceStandard = "volc.seedasr.auc"
	// ResourceStandardV1 is the Doubao ASR 1.0 file recognition resource.
	ResourceStandardV1 = "volc.bigasr.auc"
	// ResourceTurbo is the synchronous turbo (极速版) resource.
	ResourceTurbo = "volc.bigasr.auc_turbo"

	ModeStandard = "standard"
	ModeTurbo    = "turbo"

	submitPath = "/api/v3/auc/bigmodel/submit"
	queryPath  = "/api/v3/auc/bigmodel/query"
	flashPath  = "/api/v3/auc/bigmodel/recognize/flash"

	StatusSuccess    = "20000000"
	StatusProcessing = "20000001"
	StatusQueued     = "20000002"
	// StatusSilentAudio means no speech was detected; it ends the task.
	StatusSilentAudio = "20000003"

	// DefaultPollInterval is the wait between query requests.
	DefaultPollInterval = time.Second

	modelName = "bigmodel"
)

// officialFormats are the container formats the file APIs document.
var officialFormats = map[string]bool{
	"wav": true, "mp3": true, "ogg": true, "spx": true,
	"amr": true, "aac": true, "m4a": true,
}

// audioFields are Options keys that belong to the request's audio object
// rather than its request object.
var audioFields = map[string]bool{
	"format": true, "codec": true, "rate": true, "bits": true, "channel": true,
	"language": true,
}

// reservedRequestFields are set by uniai and may not be overridden.
var reservedRequestFields = map[string]any{
	"model_name":      modelName,
	"show_utterances": true,
}

// ErrAudioURLRequired is returned when no audio URL is given.
var ErrAudioURLRequired = errors.New("doubao speech: audio URL is required")

// StatusError is a failed status from the X-Api-Status-Code header.
type StatusError struct {
	Code       string
	Message    string
	RequestID  string
	LogID      string
	HTTPStatus int
}

func (e *StatusError) Error() string {
	msg := fmt.Sprintf("doubao speech: status %s", e.Code)
	if e.Code == "" {
		msg = fmt.Sprintf("doubao speech: HTTP %d without status code", e.HTTPStatus)
	}
	if e.Message != "" {
		msg += ": " + e.Message
	}
	if e.RequestID != "" {
		msg += " (request id " + e.RequestID
		if e.LogID != "" {
			msg += ", log id " + e.LogID
		}
		msg += ")"
	}
	return msg
}

// Params describes one file recognition call.
type Params struct {
	APIKey string
	Base   string
	// Mode is ModeStandard (default) or ModeTurbo.
	Mode string
	// ResourceID overrides X-Api-Resource-Id. A resource ending in "_turbo"
	// selects the turbo mode when Mode is empty.
	ResourceID string
	AudioURL   string
	// Options are request fields; format, codec, rate, bits, channel and
	// language go to the audio object instead.
	Options structs.JSONMap
	// RequestID is the X-Api-Request-Id; a random UUID when empty.
	RequestID    string
	PollInterval time.Duration
	HTTPClient   *http.Client
}

type segment struct {
	Start float64 `json:"start"`
	End   float64 `json:"end"`
	Text  string  `json:"text,omitempty"`
}

type usage struct {
	Type    string  `json:"type,omitempty"`
	Seconds float64 `json:"seconds,omitempty"`
}

type result struct {
	Text     string    `json:"text,omitempty"`
	Duration float64   `json:"duration,omitempty"`
	Segments []segment `json:"segments,omitempty"`
	Usage    *usage    `json:"usage,omitempty"`
	Raw      any       `json:"raw,omitempty"`
}

type response struct {
	AudioInfo struct {
		Duration float64 `json:"duration"`
	} `json:"audio_info"`
	Result struct {
		Text       string `json:"text"`
		Utterances []struct {
			StartTime float64 `json:"start_time"`
			EndTime   float64 `json:"end_time"`
			Text      string  `json:"text"`
		} `json:"utterances"`
	} `json:"result"`
}

// ResolveMode returns the mode and resource ID for p.
func ResolveMode(mode, resourceID string) (string, string, error) {
	mode = strings.ToLower(strings.TrimSpace(mode))
	resourceID = strings.TrimSpace(resourceID)
	switch mode {
	case "":
		mode = ModeStandard
		if strings.HasSuffix(resourceID, "_turbo") {
			mode = ModeTurbo
		}
	case ModeStandard, ModeTurbo:
	default:
		return "", "", fmt.Errorf("doubao speech: unknown mode %q (standard or turbo)", mode)
	}
	if resourceID == "" {
		resourceID = ResourceStandard
		if mode == ModeTurbo {
			resourceID = ResourceTurbo
		}
	}
	return mode, resourceID, nil
}

// Transcribe recognizes the audio at p.AudioURL. The standard mode submits a
// task and polls until it finishes or ctx ends; the turbo mode answers in one
// request. It returns the normalized result as JSON.
func Transcribe(ctx context.Context, p Params) ([]byte, error) {
	mode, resourceID, err := ResolveMode(p.Mode, p.ResourceID)
	if err != nil {
		return nil, err
	}
	base := strings.TrimRight(strings.TrimSpace(p.Base), "/")
	if base == "" {
		base = DefaultAPIBase
	}
	body, err := BuildBody(base, p.AudioURL, p.Options)
	if err != nil {
		return nil, err
	}
	requestID := strings.TrimSpace(p.RequestID)
	if requestID == "" {
		if requestID, err = newUUID(); err != nil {
			return nil, err
		}
	}
	c := &caller{
		client:     p.HTTPClient,
		base:       base,
		apiKey:     p.APIKey,
		resourceID: resourceID,
		requestID:  requestID,
	}

	var data []byte
	if mode == ModeTurbo {
		var status string
		status, data, err = c.do(ctx, flashPath, body, true)
		if err == nil && status != StatusSuccess {
			err = c.unexpectedStatus(status)
		}
	} else {
		data, err = c.submitAndPoll(ctx, body, p.PollInterval)
	}
	if err != nil {
		return nil, err
	}
	return mapResult(data)
}

// BuildBody builds the request body shared by the submit and turbo APIs.
// options is not modified.
func BuildBody(base, audioURL string, options structs.JSONMap) ([]byte, error) {
	audioURL = strings.TrimSpace(audioURL)
	if audioURL == "" {
		return nil, ErrAudioURLRequired
	}
	audio := map[string]any{"url": audioURL}
	request := map[string]any{}
	for key, value := range options {
		switch {
		case key == "audio" || key == "url":
			return nil, fmt.Errorf("doubao speech: option %q conflicts with the audio URL uniai sets", key)
		case audioFields[key]:
			audio[key] = value
		default:
			if want, ok := reservedRequestFields[key]; ok && value != want {
				return nil, fmt.Errorf("doubao speech: option %q is set by uniai to %v", key, want)
			}
			request[key] = value
		}
	}
	for key, value := range reservedRequestFields {
		request[key] = value
	}
	if _, ok := audio["format"]; !ok {
		if format := formatFromURL(audioURL); format != "" {
			audio["format"] = format
		}
	}
	if IsOfficialBase(base) {
		format, _ := audio["format"].(string)
		if format == "" {
			return nil, fmt.Errorf("doubao speech: audio format is unknown; set Options.Doubao[\"format\"] (wav, mp3, ogg, spx, amr, aac or m4a)")
		}
		if !officialFormats[strings.ToLower(format)] {
			return nil, fmt.Errorf("doubao speech: unsupported audio format %q (wav, mp3, ogg, spx, amr, aac or m4a)", format)
		}
	}
	return json.Marshal(map[string]any{"audio": audio, "request": request})
}

// IsOfficialBase reports whether base is the official Doubao Speech host,
// where local input checks apply.
func IsOfficialBase(base string) bool {
	u, err := url.Parse(strings.TrimSpace(base))
	if err != nil {
		return false
	}
	return strings.EqualFold(u.Hostname(), "openspeech.bytedance.com")
}

func formatFromURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	ext := strings.ToLower(strings.TrimPrefix(path.Ext(u.Path), "."))
	if officialFormats[ext] {
		return ext
	}
	return ""
}

type caller struct {
	client     *http.Client
	base       string
	apiKey     string
	resourceID string
	requestID  string
}

func (c *caller) submitAndPoll(ctx context.Context, body []byte, interval time.Duration) ([]byte, error) {
	if interval <= 0 {
		interval = DefaultPollInterval
	}
	status, _, err := c.do(ctx, submitPath, body, true)
	if err != nil {
		return nil, err
	}
	if status != StatusSuccess {
		return nil, c.unexpectedStatus(status)
	}
	timer := time.NewTimer(interval)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("doubao speech: task %s not finished: %w", c.requestID, ctx.Err())
		case <-timer.C:
		}
		status, data, err := c.do(ctx, queryPath, []byte("{}"), false)
		if err != nil {
			return nil, err
		}
		switch status {
		case StatusSuccess:
			return data, nil
		case StatusProcessing, StatusQueued:
			timer.Reset(interval)
		default:
			return nil, c.unexpectedStatus(status)
		}
	}
}

// do sends one request and returns the X-Api-Status-Code. Failed statuses
// are returned as a *StatusError.
func (c *caller) do(ctx context.Context, p string, body []byte, submit bool) (string, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+p, bytes.NewReader(body))
	if err != nil {
		return "", nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Api-Key", c.apiKey)
	req.Header.Set("X-Api-Resource-Id", c.resourceID)
	req.Header.Set("X-Api-Request-Id", c.requestID)
	if submit {
		req.Header.Set("X-Api-Sequence", "-1")
	}
	client := c.client
	if client == nil {
		client = httputil.ClientForContext(ctx)
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", nil, err
	}
	defer resp.Body.Close()
	data, err := httputil.ReadBody(resp.Body)
	if err != nil {
		return "", nil, err
	}
	status := strings.TrimSpace(resp.Header.Get("X-Api-Status-Code"))
	switch status {
	case StatusSuccess, StatusProcessing, StatusQueued:
		return status, data, nil
	}
	msg := strings.TrimSpace(resp.Header.Get("X-Api-Message"))
	if msg == "" && len(data) > 0 && status == "" {
		msg = strings.TrimSpace(string(data))
		if len(msg) > 512 {
			msg = msg[:512] + "..."
		}
	}
	return status, data, &StatusError{
		Code:       status,
		Message:    msg,
		RequestID:  c.requestID,
		LogID:      resp.Header.Get("X-Tt-Logid"),
		HTTPStatus: resp.StatusCode,
	}
}

// unexpectedStatus reports a status that is valid on its own but not at this
// step, such as "processing" from the turbo API or the submit call.
func (c *caller) unexpectedStatus(status string) error {
	return &StatusError{Code: status, Message: "unexpected status", RequestID: c.requestID}
}

func mapResult(data []byte) ([]byte, error) {
	var raw any
	if len(bytes.TrimSpace(data)) > 0 {
		if err := json.Unmarshal(data, &raw); err != nil {
			return nil, fmt.Errorf("doubao speech: decode response: %w", err)
		}
	}
	var resp response
	if raw != nil {
		if err := json.Unmarshal(data, &resp); err != nil {
			return nil, fmt.Errorf("doubao speech: decode response: %w", err)
		}
	}
	out := result{
		Text:     resp.Result.Text,
		Duration: resp.AudioInfo.Duration / 1000,
		Raw:      raw,
	}
	for _, u := range resp.Result.Utterances {
		out.Segments = append(out.Segments, segment{
			Start: u.StartTime / 1000,
			End:   u.EndTime / 1000,
			Text:  u.Text,
		})
	}
	if out.Duration > 0 {
		out.Usage = &usage{Type: "duration", Seconds: out.Duration}
	}
	return json.Marshal(out)
}

func newUUID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}
