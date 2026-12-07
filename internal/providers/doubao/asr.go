// Package doubao implements Doubao Speech (豆包语音) file recognition on
// Volcengine's openspeech hosts. It is not OpenAI-compatible: requests
// authenticate with X-Api-Key and report status in response headers.
//
// Sources, checked 2026-12-08:
//   - standard submit: https://docs.volcengine.com/docs/doubao-voice/task-submission-http-1
//   - standard query: https://docs.volcengine.com/docs/doubao-voice/result-query-http-1
//   - turbo (极速版, synchronous): https://docs.volcengine.com/docs/doubao-voice/large-model-recording-file-lite-recognition-api
//     (also https://docs.volcengine.com/docs/6561/2608628)
//   - versions compared: https://docs.volcengine.com/docs/doubao-voice/access-must-read-1
//   - error codes: https://docs.volcengine.com/docs/doubao-voice/error-code-query
//
// The standard API takes the audio as a URL that Volcengine downloads. The
// turbo API takes a URL or the audio itself, base64-encoded in audio.data,
// which is how Client.Audio sends bytes and readers. Streaming recognition
// over WebSocket (volc.seedasr.sauc.*) is not implemented.
package doubao

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"reflect"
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

	// MaxTurboAudioBytes is the turbo API's documented file size limit
	// (100 MB). It is checked against the raw audio on the official host.
	MaxTurboAudioBytes = 100 << 20

	modelName = "bigmodel"

	// sniffLen is how much of the audio is inspected to detect its format.
	sniffLen = 512
)

// maxTurboAudioBytes is MaxTurboAudioBytes; tests lower it.
var maxTurboAudioBytes = MaxTurboAudioBytes

// standardFormats are the audio.format values of the submit API.
var standardFormats = map[string]bool{
	"wav": true, "mp3": true, "ogg": true, "spx": true,
	"amr": true, "aac": true, "m4a": true,
}

// turboFormats are the formats the turbo API lists: WAV, MP3 and OGG OPUS.
var turboFormats = map[string]bool{"wav": true, "mp3": true, "ogg": true}

// turboUnsupportedFields are standard request fields the turbo API removes.
var turboUnsupportedFields = []string{
	"callback", "callback_data", "enable_lid", "enable_emotion_detection",
	"enable_gender_detection", "show_volume", "show_speech_rate",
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

var (
	// ErrAudioURLRequired is returned when no audio URL is given.
	ErrAudioURLRequired = errors.New("doubao speech: audio URL is required")
	// ErrAudioRequired is returned when no audio bytes are given.
	ErrAudioRequired = errors.New("doubao speech: audio is required")
	// ErrAPIKeyRequired is returned when the official host is used without
	// an API key.
	ErrAPIKeyRequired = errors.New("doubao speech: API key is required")
	// ErrAudioTooLarge is returned for audio over MaxTurboAudioBytes on the
	// official host.
	ErrAudioTooLarge = errors.New("doubao speech: audio exceeds the 100 MB turbo limit")
	// ErrUnsupportedAudioFormat is returned for a format the official API
	// does not list.
	ErrUnsupportedAudioFormat = errors.New("doubao speech: unsupported audio format")
)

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

// Params describes one file recognition call. Exactly one of AudioURL and
// AudioData is set.
type Params struct {
	APIKey string
	Base   string
	// Mode is ModeStandard or ModeTurbo. When empty it is ModeTurbo for
	// AudioData or a resource ending in "_turbo", and ModeStandard otherwise.
	Mode string
	// ResourceID overrides X-Api-Resource-Id.
	ResourceID string
	AudioURL   string
	// AudioData is the audio itself, sent base64-encoded in audio.data.
	// Only the turbo API accepts it.
	AudioData []byte
	// Filename and MIMEType help identify the format of AudioData.
	Filename string
	MIMEType string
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
	Language string    `json:"language,omitempty"`
	Duration float64   `json:"duration,omitempty"`
	Segments []segment `json:"segments,omitempty"`
	Usage    *usage    `json:"usage,omitempty"`
	Raw      any       `json:"raw,omitempty"`
}

type additions struct {
	LIDLang string `json:"lid_lang"`
}

type response struct {
	AudioInfo struct {
		Duration float64 `json:"duration"`
	} `json:"audio_info"`
	Result *struct {
		Text       string    `json:"text"`
		Additions  additions `json:"additions"`
		Utterances []struct {
			StartTime float64   `json:"start_time"`
			EndTime   float64   `json:"end_time"`
			Text      string    `json:"text"`
			Additions additions `json:"additions"`
		} `json:"utterances"`
	} `json:"result"`
}

// ResolveMode returns the mode and resource ID for a URL request.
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

// ResolveParams returns the mode and resource ID Transcribe uses for p:
// audio bytes default to the turbo mode.
func ResolveParams(p Params) (string, string, error) {
	mode := p.Mode
	if strings.TrimSpace(mode) == "" && len(p.AudioData) > 0 {
		mode = ModeTurbo
	}
	return ResolveMode(mode, p.ResourceID)
}

// checkResource rejects the known mode and resource ID conflicts of the
// official host: the turbo endpoint takes only the turbo resource, and the
// standard endpoints do not take it.
func checkResource(mode, resourceID string) error {
	switch {
	case mode == ModeTurbo && (resourceID == ResourceStandard || resourceID == ResourceStandardV1):
		return fmt.Errorf("doubao speech: resource %q is for the standard API; the turbo API uses %s", resourceID, ResourceTurbo)
	case mode == ModeStandard && strings.HasSuffix(resourceID, "_turbo"):
		return fmt.Errorf("doubao speech: resource %q is for the turbo API; the standard API uses %s or %s", resourceID, ResourceStandard, ResourceStandardV1)
	}
	return nil
}

// Transcribe recognizes the audio at p.AudioURL or in p.AudioData. The
// standard mode submits a task and polls until it finishes or ctx ends; the
// turbo mode answers in one request. It returns the normalized result as
// JSON.
func Transcribe(ctx context.Context, p Params) ([]byte, error) {
	mode, resourceID, err := ResolveParams(p)
	if err != nil {
		return nil, err
	}
	base := strings.TrimRight(strings.TrimSpace(p.Base), "/")
	if base == "" {
		base = DefaultAPIBase
	}
	origin, err := url.Parse(base)
	if err != nil || (origin.Scheme != "https" && origin.Scheme != "http") || origin.Host == "" || origin.User != nil {
		return nil, fmt.Errorf("doubao speech: invalid API base %q", base)
	}
	official := IsOfficialBase(base)
	if official {
		if err := checkResource(mode, resourceID); err != nil {
			return nil, err
		}
	}
	body, err := buildBody(official, mode, p)
	if err != nil {
		return nil, err
	}
	if official && strings.TrimSpace(p.APIKey) == "" {
		return nil, ErrAPIKeyRequired
	}
	requestID := strings.TrimSpace(p.RequestID)
	if requestID == "" {
		if requestID, err = newUUID(); err != nil {
			return nil, err
		}
	}
	client := p.HTTPClient
	if client == nil {
		client = httputil.ClientForContext(ctx)
	}
	c := &caller{
		client:     sameOriginClient(client, origin),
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
	return mapResult(data, requestID)
}

// buildBody builds the request body of the submit or turbo API. p.Options is
// not modified.
func buildBody(official bool, mode string, p Params) ([]byte, error) {
	audioURL := strings.TrimSpace(p.AudioURL)
	switch {
	case audioURL != "" && len(p.AudioData) > 0:
		return nil, fmt.Errorf("doubao speech: set an audio URL or audio data, not both")
	case len(p.AudioData) > 0 && mode != ModeTurbo:
		return nil, fmt.Errorf("doubao speech: the standard API takes only an audio URL; use the turbo mode for audio data")
	case audioURL == "" && len(p.AudioData) == 0:
		if mode == ModeTurbo {
			return nil, ErrAudioRequired
		}
		return nil, ErrAudioURLRequired
	}

	audio := map[string]any{}
	request := map[string]any{}
	for key, value := range p.Options {
		switch {
		case key == "audio" || key == "url" || key == "data":
			return nil, fmt.Errorf("doubao speech: option %q conflicts with the audio uniai sets", key)
		case audioFields[key]:
			audio[key] = value
		default:
			if want, ok := reservedRequestFields[key]; ok && !reflect.DeepEqual(value, want) {
				return nil, fmt.Errorf("doubao speech: option %q is set by uniai to %v", key, want)
			}
			request[key] = value
		}
	}
	for key, value := range reservedRequestFields {
		request[key] = value
	}
	if audioURL != "" {
		audio["url"] = audioURL
	} else {
		audio["data"] = base64.StdEncoding.EncodeToString(p.AudioData)
	}

	format, _ := audio["format"].(string)
	format = strings.ToLower(strings.TrimSpace(format))
	if mode == ModeStandard {
		// The submit API requires audio.format; take it from the URL.
		if format == "" {
			if format = formatFromName(urlPath(audioURL), standardFormats); format != "" {
				audio["format"] = format
			}
		}
		if official {
			if format == "" {
				return nil, fmt.Errorf("doubao speech: audio format is unknown; set Options.Doubao[\"format\"] (wav, mp3, ogg, spx, amr, aac or m4a)")
			}
			if !standardFormats[format] {
				return nil, fmt.Errorf("%w %q for the standard API (wav, mp3, ogg, spx, amr, aac or m4a)", ErrUnsupportedAudioFormat, format)
			}
		}
	} else if official {
		if err := checkTurbo(format, audioURL, p, request); err != nil {
			return nil, err
		}
	}
	return json.Marshal(map[string]any{"audio": audio, "request": request})
}

// checkTurbo applies the turbo API's documented limits on the official host.
// The turbo body has no format field, so the format is only checked, never
// added: it comes from the format option, the URL or file name, the MIME
// type, or the audio content.
func checkTurbo(format, audioURL string, p Params, request map[string]any) error {
	for _, key := range turboUnsupportedFields {
		if _, ok := request[key]; ok {
			return fmt.Errorf("doubao speech: option %q is not supported by the turbo API", key)
		}
	}
	if audioURL != "" {
		if format == "" {
			format = formatFromName(urlPath(audioURL), standardFormats)
		}
		if format != "" && !turboFormats[format] {
			return fmt.Errorf("%w %q for the turbo API (wav, mp3 or ogg opus)", ErrUnsupportedAudioFormat, format)
		}
		return nil
	}
	if len(p.AudioData) > maxTurboAudioBytes {
		return ErrAudioTooLarge
	}
	sniffed := sniffFormat(p.AudioData)
	if format == "" {
		format = sniffed
	}
	if format == "" {
		format = formatFromName(p.Filename, standardFormats)
	}
	if format == "" {
		format = formatFromMIME(p.MIMEType)
	}
	if format == "" {
		return fmt.Errorf("%w: cannot identify the audio as wav, mp3 or ogg opus; set a file name, MIME type, or Options.Doubao[\"format\"]", ErrUnsupportedAudioFormat)
	}
	if !turboFormats[format] {
		return fmt.Errorf("%w %q for the turbo API (wav, mp3 or ogg opus)", ErrUnsupportedAudioFormat, format)
	}
	if sniffed == "ogg" && !bytes.Contains(head(p.AudioData), []byte("OpusHead")) {
		return fmt.Errorf("%w: the turbo API takes Ogg audio only with the Opus codec", ErrUnsupportedAudioFormat)
	}
	return nil
}

// ReadAudio reads r for the turbo API. On the official host it stops after
// MaxTurboAudioBytes and returns ErrAudioTooLarge.
func ReadAudio(r io.Reader, base string) ([]byte, error) {
	if !IsOfficialBase(base) && strings.TrimSpace(base) != "" {
		return io.ReadAll(r)
	}
	data, err := io.ReadAll(io.LimitReader(r, int64(maxTurboAudioBytes)+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxTurboAudioBytes {
		return nil, ErrAudioTooLarge
	}
	return data, nil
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

func urlPath(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return u.Path
}

func formatFromName(name string, known map[string]bool) string {
	ext := strings.ToLower(strings.TrimPrefix(path.Ext(name), "."))
	if known[ext] {
		return ext
	}
	if ext == "opus" || ext == "oga" {
		return "ogg"
	}
	return ""
}

func formatFromMIME(mimeType string) string {
	mediaType, _, err := mime.ParseMediaType(strings.TrimSpace(mimeType))
	if err != nil {
		return ""
	}
	switch strings.ToLower(mediaType) {
	case "audio/wav", "audio/x-wav", "audio/wave", "audio/vnd.wave":
		return "wav"
	case "audio/mpeg", "audio/mp3":
		return "mp3"
	case "audio/ogg", "audio/opus", "application/ogg":
		return "ogg"
	case "audio/amr":
		return "amr"
	case "audio/aac", "audio/x-aac":
		return "aac"
	case "audio/mp4", "audio/x-m4a", "audio/m4a":
		return "m4a"
	case "audio/flac", "audio/x-flac":
		return "flac"
	case "audio/webm":
		return "webm"
	}
	return ""
}

// sniffFormat identifies wav, mp3, ogg and a few unsupported formats from
// the first bytes of the audio.
func sniffFormat(data []byte) string {
	b := head(data)
	switch {
	case len(b) >= 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WAVE":
		return "wav"
	case len(b) >= 4 && string(b[:4]) == "OggS":
		return "ogg"
	case len(b) >= 3 && string(b[:3]) == "ID3":
		return "mp3"
	case len(b) >= 4 && string(b[:4]) == "fLaC":
		return "flac"
	case len(b) >= 6 && string(b[:6]) == "#!AMR\n":
		return "amr"
	case len(b) >= 12 && string(b[4:8]) == "ftyp":
		return "m4a"
	case len(b) >= 4 && bytes.Equal(b[:4], []byte{0x1a, 0x45, 0xdf, 0xa3}):
		return "webm"
	case len(b) >= 2 && b[0] == 0xff && b[1]&0xe0 == 0xe0:
		// MPEG audio frame sync: layer bits 00 are ADTS AAC.
		if b[1]&0x06 == 0 {
			return "aac"
		}
		return "mp3"
	}
	return ""
}

func head(data []byte) []byte {
	if len(data) > sniffLen {
		return data[:sniffLen]
	}
	return data
}

// sameOriginClient returns a copy of client that follows redirects only on
// the API base's origin, so X-Api-Key and the request body are never sent
// to another host.
func sameOriginClient(client *http.Client, origin *url.URL) *http.Client {
	copied := *client
	policy := client.CheckRedirect
	copied.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		if next.URL.Scheme != origin.Scheme || !strings.EqualFold(next.URL.Host, origin.Host) || next.URL.User != nil {
			return fmt.Errorf("doubao speech: redirect to %s refused: it must stay on the API base origin", next.URL.Redacted())
		}
		if policy != nil {
			return policy(next, via)
		}
		if len(via) >= 10 {
			return fmt.Errorf("stopped after 10 redirects")
		}
		return nil
	}
	return &copied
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
			return nil, c.notFinished(ctx.Err())
		case <-timer.C:
		}
		status, data, err := c.do(ctx, queryPath, []byte("{}"), false)
		if err != nil {
			var statusErr *StatusError
			if errors.As(err, &statusErr) {
				return nil, err
			}
			return nil, c.notFinished(err)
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

// notFinished reports a submitted task whose result was not received; the
// request ID can be used to query it later.
func (c *caller) notFinished(err error) error {
	return fmt.Errorf("doubao speech: task %s not finished: %w", c.requestID, err)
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
	resp, err := c.client.Do(req)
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

// mapResult maps a final query or turbo response, which must carry a result
// object.
func mapResult(data []byte, requestID string) ([]byte, error) {
	var raw any
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("doubao speech: decode response (request id %s): %w", requestID, err)
	}
	var resp response
	if err := json.Unmarshal(data, &resp); err != nil {
		return nil, fmt.Errorf("doubao speech: decode response (request id %s): %w", requestID, err)
	}
	if resp.Result == nil {
		return nil, fmt.Errorf("doubao speech: success response without a result object (request id %s)", requestID)
	}
	out := result{
		Text:     resp.Result.Text,
		Language: resp.Result.Additions.LIDLang,
		Duration: resp.AudioInfo.Duration / 1000,
		Raw:      raw,
	}
	for _, u := range resp.Result.Utterances {
		if out.Language == "" {
			out.Language = u.Additions.LIDLang
		}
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
