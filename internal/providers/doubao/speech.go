// Package doubao implements Volcengine Doubao Speech (豆包语音). It is a
// separate service from Volcengine Ark: its own hosts and API keys, and an API
// that is not OpenAI-compatible.
package doubao

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/quailyquaily/uniai/internal/httputil"
	"github.com/quailyquaily/uniai/jsonmap"
)

// Doubao Speech TTS 3.0 synthesis over HTTP streaming (单向流式, HTTP).
//
// Speak sends the whole text in one POST and reads the JSON-lines response:
// ready, audio (base64), alignment (subtitles, only with enable_subtitle) and
// final. Request validation and authentication failures are HTTP errors whose
// body is an error event.
//
// Sources, checked 2026-12-08:
//   - https://docs.volcengine.com/docs/doubao-voice/seed-tts-3-0-http-streaming
//     (updated 2026-12-07)
//   - https://docs.volcengine.com/docs/doubao-voice/seed-tts-3-0-errors
//   - https://docs.volcengine.com/docs/doubao-voice/voice-list-3-0-1
//   - https://docs.volcengine.com/docs/doubao-voice/billing-instructions
//
// Not used: TTS 2.0 (openspeech.bytedance.com/api/v3/tts/unidirectional),
// which takes a different body and 2.0 voices, and the TTS 3.0 WebSocket
// variant (.../streaming-input), which adds incremental text input.

// DefaultSpeechAPIBase is the documented TTS 3.0 host (cn-beijing).
const DefaultSpeechAPIBase = "https://voice.cn-beijing.volces.com"

// ErrMissingAPIKey is returned before any request when the Doubao Speech API
// key is empty.
var ErrMissingAPIKey = errors.New("doubao speech api key is required: set DoubaoSpeechAPIKey")

// DefaultSpeechModel is the documented default model_id.
const DefaultSpeechModel = "doubao-seed-tts-3.0"

// Output formats of output_format.format.
const (
	SpeechFormatMP3     = "mp3"
	SpeechFormatPCM     = "pcm"
	SpeechFormatOGGOpus = "ogg_opus"
)

// Documented sample rates: mp3 and pcm default to 24 kHz, ogg_opus is fixed at
// 48 kHz.
const (
	DefaultSampleRate = 24000
	OGGOpusSampleRate = 48000
)

// Documented limits, checked only against the official host.
const (
	maxSpeechTextChars = 10000
	minSpeechSpeed     = 0.5
	maxSpeechSpeed     = 2.0
	minSpeechVolume    = 0.5
	maxSpeechVolume    = 2.0
	minSpeechPitch     = -12
	maxSpeechPitch     = 12
	maxSilenceMillis   = 30000
)

// Documented output_format values: mp3 and pcm take these sample rates,
// ogg_opus only OGGOpusSampleRate; mp3 and ogg_opus take these bit rates, pcm
// none, and mp3 at 8 kHz only 64 kbps.
var (
	speechSampleRates = []int{8000, 16000, 22050, 24000, 32000, 44100, 48000}
	speechBitRates    = []int{64000, 160000}
)

// speechFinalReasonClosed is the documented reason of the final event that
// ends a complete synthesis.
const speechFinalReasonClosed = "TTS_STREAM_FINAL_REASON_CLOSED"

// speechMaxLine bounds one JSON line. Audio events carry base64 chunks, far
// below this.
const speechMaxLine = 16 << 20

// speechErrorBodyLimit bounds the error body read from a failed request.
const speechErrorBodyLimit = 64 << 10

// speechClient has no overall timeout, since the body streams for as long as
// the synthesis runs; ctx bounds the request. The response headers must still
// arrive within the default timeout.
var speechClient = newSpeechClient(http.DefaultTransport)

// newSpeechClient tunes a clone of base when it is an *http.Transport. Any
// other RoundTripper, such as a wrapper another package installed as
// http.DefaultTransport, is used as is.
func newSpeechClient(base http.RoundTripper) *http.Client {
	if transport, ok := base.(*http.Transport); ok {
		transport = transport.Clone()
		transport.ResponseHeaderTimeout = httputil.DefaultTimeout
		return &http.Client{Transport: transport}
	}
	return &http.Client{Transport: base}
}

// sameOriginClient returns a copy of client that follows only redirects to the
// origin of the original request, so X-Api-Key and the text are never resent
// to another host or over a downgraded scheme. Allowed redirects still go
// through the client's own policy.
func sameOriginClient(client *http.Client, origin *url.URL) *http.Client {
	out := *client
	policy := client.CheckRedirect
	out.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		if next.URL.Scheme != origin.Scheme || !strings.EqualFold(next.URL.Host, origin.Host) || next.URL.User != nil {
			return fmt.Errorf("doubao speech redirect to %s://%s must stay on the configured origin", next.URL.Scheme, next.URL.Host)
		}
		if policy != nil {
			return policy(next, via)
		}
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		return nil
	}
	return &out
}

// SpeechParams describes one synthesis request.
type SpeechParams struct {
	// Model is the model_id; empty uses DefaultSpeechModel.
	Model string
	Input string
	// Voice is the voice ID, sent as a path segment. It is required.
	Voice string
	// Instructions are sent as voice_settings.instructions, a one-element list.
	Instructions string
	// Format is SpeechFormatMP3, SpeechFormatPCM or SpeechFormatOGGOpus; empty
	// means mp3.
	Format string
	// Speed is voice_settings.speed, 0.5 to 2.0; zero leaves the default.
	Speed float64
	// Options are deep-merged into the request body.
	Options jsonmap.JSONMap
	// HTTPClient overrides the default streaming HTTP client when non-nil.
	HTTPClient *http.Client
}

// speechReservedOptions are body fields Speak sets from SpeechParams. ssml is
// mutually exclusive with text, which Speak always sends.
var speechReservedOptions = []string{"text", "ssml", "model_id"}

// SpeechStream is a synthesis in progress. Audio yields the decoded audio and
// ends with io.EOF after the final event, or with the error that ended the
// stream. The response body stays open, and ctx must stay live, until Audio
// has been read to the end or closed.
type SpeechStream struct {
	Audio io.ReadCloser
	// Model is the requested model_id; the response does not report one.
	Model string
	// SampleRate is output_format.sample_rate when set, otherwise the
	// documented default for the format.
	SampleRate int
	// SessionID is the session_id of the ready event.
	SessionID string
	// RequestID is the X-Request-Id sent with the request.
	RequestID string

	done chan struct{}
	err  error
}

// Wait blocks until the stream ended and returns the error that ended it, if
// any. The stream only ends after Audio has been read to the end or closed.
func (s *SpeechStream) Wait() error {
	<-s.done
	return s.err
}

// Done is closed when the stream ended.
func (s *SpeechStream) Done() <-chan struct{} { return s.done }

// SpeechError is an error event, from an HTTP error body or the stream.
type SpeechError struct {
	// StatusCode is the HTTP status; 200 for an error event in the stream.
	StatusCode int
	Type       string
	Code       string
	Message    string
	Param      string
	RequestID  string
}

func (e *SpeechError) Error() string {
	var b strings.Builder
	b.WriteString("doubao speech error")
	if e.StatusCode != 0 && e.StatusCode != http.StatusOK {
		fmt.Fprintf(&b, " (status %d)", e.StatusCode)
	}
	if e.Code != "" {
		fmt.Fprintf(&b, " %s", e.Code)
	} else if e.Type != "" {
		fmt.Fprintf(&b, " %s", e.Type)
	}
	if e.Message != "" {
		fmt.Fprintf(&b, ": %s", e.Message)
	}
	if e.Param != "" {
		fmt.Fprintf(&b, " (param %s)", e.Param)
	}
	if e.RequestID != "" {
		fmt.Fprintf(&b, " [request_id %s]", e.RequestID)
	}
	return b.String()
}

type speechAudioReader struct {
	*io.PipeReader
	cancel context.CancelFunc
}

func (r *speechAudioReader) Close() error {
	r.cancel()
	return r.PipeReader.Close()
}

// Speak posts the synthesis request and returns once the first audio arrives,
// so HTTP errors and error events before any audio are returned here rather
// than from the stream.
func Speak(ctx context.Context, apiKey, base string, params SpeechParams) (*SpeechStream, error) {
	apiKey = strings.TrimSpace(apiKey)
	if apiKey == "" {
		return nil, ErrMissingAPIKey
	}
	voice := strings.TrimSpace(params.Voice)
	if voice == "" {
		return nil, fmt.Errorf("voice is required: doubao speech takes the voice ID in the request path")
	}
	if strings.TrimSpace(params.Input) == "" {
		return nil, fmt.Errorf("input is required")
	}
	official := isOfficialSpeechBase(base)
	body, err := buildSpeechBody(params, official)
	if err != nil {
		return nil, err
	}
	endpoint, err := speechURL(base, voice)
	if err != nil {
		return nil, err
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("encode doubao speech request: %w", err)
	}

	streamCtx, cancel := context.WithCancel(ctx)
	req, err := http.NewRequestWithContext(streamCtx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		cancel()
		return nil, err
	}
	requestID := newRequestID()
	req.Header.Set("X-Api-Key", apiKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Request-Id", requestID)

	client := params.HTTPClient
	if client == nil {
		client = speechClient
	}
	resp, err := sameOriginClient(client, req.URL).Do(req)
	if err != nil {
		cancel()
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, fmt.Errorf("doubao speech request: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		defer cancel()
		defer resp.Body.Close()
		return nil, speechHTTPError(resp, requestID)
	}

	stream := &SpeechStream{
		Model:      body["model_id"].(string),
		SampleRate: speechSampleRate(body),
		RequestID:  requestID,
		done:       make(chan struct{}),
	}
	s := &speechSession{body: resp.Body, reader: bufio.NewReaderSize(resp.Body, 64<<10), ctx: streamCtx}
	for len(s.pending) == 0 && !s.finished {
		if err := s.next(stream); err != nil {
			cancel()
			_ = resp.Body.Close()
			return nil, err
		}
	}
	if len(s.pending) == 0 {
		cancel()
		_ = resp.Body.Close()
		return nil, errSpeechNoAudio
	}
	pr, pw := io.Pipe()
	stream.Audio = &speechAudioReader{PipeReader: pr, cancel: cancel}
	go s.run(stream, pw, cancel)
	return stream, nil
}

// buildSpeechBody builds the request body from a deep copy of params.Options,
// so the caller's map is never changed.
func buildSpeechBody(params SpeechParams, official bool) (map[string]any, error) {
	body := map[string]any{}
	if len(params.Options) > 0 {
		data, err := json.Marshal(params.Options)
		if err != nil {
			return nil, fmt.Errorf("encode doubao speech options: %w", err)
		}
		if err := json.Unmarshal(data, &body); err != nil {
			return nil, fmt.Errorf("encode doubao speech options: %w", err)
		}
	}
	for _, key := range speechReservedOptions {
		if _, ok := body[key]; ok {
			return nil, fmt.Errorf("doubao speech option %q is set by uniai and cannot be overridden; use the speech request fields", key)
		}
	}
	outputFormat, err := childObject(body, "output_format")
	if err != nil {
		return nil, err
	}
	voiceSettings, err := childObject(body, "voice_settings")
	if err != nil {
		return nil, err
	}
	if _, ok := outputFormat["format"]; ok {
		return nil, fmt.Errorf("doubao speech option %q is set by uniai and cannot be overridden; use the speech format", "output_format.format")
	}
	for _, key := range []string{"speed", "instructions"} {
		if _, ok := voiceSettings[key]; ok {
			return nil, fmt.Errorf("doubao speech option %q is set by uniai and cannot be overridden; use the speech %s", "voice_settings."+key, key)
		}
	}

	format := params.Format
	if format == "" {
		format = SpeechFormatMP3
	}
	switch format {
	case SpeechFormatMP3, SpeechFormatPCM, SpeechFormatOGGOpus:
	default:
		return nil, fmt.Errorf("unsupported doubao speech format %q", params.Format)
	}
	outputFormat["format"] = format

	model := strings.TrimSpace(params.Model)
	if model == "" {
		model = DefaultSpeechModel
	}
	body["model_id"] = model
	body["text"] = params.Input
	if params.Speed != 0 {
		voiceSettings["speed"] = params.Speed
	}
	if instructions := strings.TrimSpace(params.Instructions); instructions != "" {
		voiceSettings["instructions"] = []string{instructions}
	}
	if len(voiceSettings) == 0 {
		delete(body, "voice_settings")
	}

	if official {
		if err := checkSpeechRanges(params.Input, body, outputFormat, voiceSettings); err != nil {
			return nil, err
		}
	}
	return body, nil
}

// checkSpeechRanges applies the documented limits of the official host to the
// merged body.
func checkSpeechRanges(text string, body, outputFormat, voiceSettings map[string]any) error {
	if n := utf8.RuneCountInString(text); n > maxSpeechTextChars {
		return fmt.Errorf("doubao speech input has %d characters; the limit is %d", n, maxSpeechTextChars)
	}
	checks := []struct {
		name     string
		parent   map[string]any
		key      string
		min, max float64
		integer  bool
	}{
		{"voice_settings.speed", voiceSettings, "speed", minSpeechSpeed, maxSpeechSpeed, false},
		{"voice_settings.volume", voiceSettings, "volume", minSpeechVolume, maxSpeechVolume, false},
		{"voice_settings.pitch", voiceSettings, "pitch", minSpeechPitch, maxSpeechPitch, true},
		{"silence_duration", body, "silence_duration", 0, maxSilenceMillis, false},
	}
	for _, c := range checks {
		value, ok := c.parent[c.key]
		if !ok {
			continue
		}
		number, err := speechNumber(c.name, value, c.integer)
		if err != nil {
			return err
		}
		if number < c.min || number > c.max {
			return fmt.Errorf("doubao speech %s %g is outside the range %g to %g", c.name, number, c.min, c.max)
		}
	}
	return checkSpeechOutputFormat(outputFormat)
}

// checkSpeechOutputFormat checks sample_rate and bit_rate against the format.
func checkSpeechOutputFormat(outputFormat map[string]any) error {
	format, _ := outputFormat["format"].(string)
	sampleRate := 0
	if value, ok := outputFormat["sample_rate"]; ok {
		number, err := speechNumber("output_format.sample_rate", value, true)
		if err != nil {
			return err
		}
		sampleRate = int(number)
		switch format {
		case SpeechFormatOGGOpus:
			if sampleRate != OGGOpusSampleRate {
				return fmt.Errorf("doubao speech output_format.sample_rate %d is not supported for ogg_opus, which is fixed at %d", sampleRate, OGGOpusSampleRate)
			}
		default:
			if !slices.Contains(speechSampleRates, sampleRate) {
				return fmt.Errorf("doubao speech output_format.sample_rate %d is not supported for %s; use one of %v", sampleRate, format, speechSampleRates)
			}
		}
	}
	value, ok := outputFormat["bit_rate"]
	if !ok {
		return nil
	}
	if format == SpeechFormatPCM {
		return fmt.Errorf("doubao speech output_format.bit_rate is not supported for pcm")
	}
	number, err := speechNumber("output_format.bit_rate", value, true)
	if err != nil {
		return err
	}
	bitRate := int(number)
	if !slices.Contains(speechBitRates, bitRate) {
		return fmt.Errorf("doubao speech output_format.bit_rate %d is not supported; use one of %v", bitRate, speechBitRates)
	}
	if format == SpeechFormatMP3 && sampleRate == 8000 && bitRate != 64000 {
		return fmt.Errorf("doubao speech output_format.bit_rate %d is not supported for mp3 at 8000 Hz; use 64000", bitRate)
	}
	return nil
}

// speechNumber returns a JSON number, requiring an integer when integer is set.
func speechNumber(name string, value any, integer bool) (float64, error) {
	number, ok := value.(float64)
	if !ok || math.IsNaN(number) || math.IsInf(number, 0) {
		return 0, fmt.Errorf("doubao speech %s must be a number", name)
	}
	if integer && number != math.Trunc(number) {
		return 0, fmt.Errorf("doubao speech %s %g must be an integer", name, number)
	}
	return number, nil
}

// childObject returns parent[key] as an object, creating it when absent.
func childObject(parent map[string]any, key string) (map[string]any, error) {
	value, ok := parent[key]
	if !ok || value == nil {
		child := map[string]any{}
		parent[key] = child
		return child, nil
	}
	child, ok := value.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("doubao speech option %q must be an object", key)
	}
	return child, nil
}

func speechSampleRate(body map[string]any) int {
	outputFormat, _ := body["output_format"].(map[string]any)
	if rate, ok := outputFormat["sample_rate"].(float64); ok && rate > 0 {
		return int(rate)
	}
	if outputFormat["format"] == SpeechFormatOGGOpus {
		return OGGOpusSampleRate
	}
	return DefaultSampleRate
}

// speechURL builds {base}/api/v3/text-to-speech/{voice_id}/streaming. The base
// may carry a path prefix but no query or fragment, which would otherwise
// swallow the synthesis path.
func speechURL(base, voice string) (string, error) {
	u, err := parseSpeechBase(base)
	if err != nil {
		return "", err
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return "", fmt.Errorf("invalid doubao speech api base scheme %q", u.Scheme)
	}
	if u.Host == "" {
		return "", fmt.Errorf("invalid doubao speech api base %q: missing host", base)
	}
	if u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return "", fmt.Errorf("invalid doubao speech api base %q: a query or fragment is not allowed", base)
	}
	return strings.TrimRight(u.String(), "/") + "/api/v3/text-to-speech/" + url.PathEscape(voice) + "/streaming", nil
}

func parseSpeechBase(base string) (*url.URL, error) {
	base = strings.TrimSpace(base)
	if base == "" {
		base = DefaultSpeechAPIBase
	}
	u, err := url.Parse(base)
	if err != nil {
		return nil, fmt.Errorf("invalid doubao speech api base: %w", err)
	}
	return u, nil
}

// isOfficialSpeechBase reports whether base is the documented host over HTTPS
// on its effective port 443, with no path prefix. Host case, a trailing dot
// and an explicit :443 do not matter.
func isOfficialSpeechBase(base string) bool {
	u, err := parseSpeechBase(base)
	if err != nil {
		return false
	}
	official, _ := url.Parse(DefaultSpeechAPIBase)
	if !strings.EqualFold(u.Scheme, official.Scheme) {
		return false
	}
	if !strings.EqualFold(strings.TrimSuffix(u.Hostname(), "."), official.Hostname()) {
		return false
	}
	if port := u.Port(); port != "" && port != "443" {
		return false
	}
	return strings.Trim(u.Path, "/") == ""
}

func newRequestID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("uniai-%d", time.Now().UnixNano())
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

type speechErrorBody struct {
	Type      string `json:"type"`
	Code      string `json:"code"`
	Message   string `json:"message"`
	Param     string `json:"param"`
	RequestID string `json:"request_id"`
}

type speechEvent struct {
	Event     string           `json:"event"`
	Audio     string           `json:"audio"`
	SessionID string           `json:"session_id"`
	IsFinal   *bool            `json:"is_final"`
	Reason    string           `json:"reason"`
	Error     *speechErrorBody `json:"error"`
}

func speechHTTPError(resp *http.Response, requestID string) error {
	data, _ := io.ReadAll(io.LimitReader(resp.Body, speechErrorBodyLimit))
	var ev speechEvent
	if json.Unmarshal(bytes.TrimSpace(data), &ev) == nil && ev.Error != nil {
		return speechEventError(resp.StatusCode, ev.Error, requestID)
	}
	text := strings.TrimSpace(string(data))
	if text == "" {
		text = http.StatusText(resp.StatusCode)
	}
	return &SpeechError{StatusCode: resp.StatusCode, Message: text, RequestID: requestID}
}

func speechEventError(status int, body *speechErrorBody, requestID string) error {
	if body == nil {
		return &SpeechError{StatusCode: status, Message: "error event without details", RequestID: requestID}
	}
	out := &SpeechError{
		StatusCode: status,
		Type:       body.Type,
		Code:       body.Code,
		Message:    body.Message,
		Param:      body.Param,
		RequestID:  body.RequestID,
	}
	if out.RequestID == "" {
		out.RequestID = requestID
	}
	return out
}

var errSpeechLineTooLong = errors.New("doubao speech event exceeds 16 MiB")

// errSpeechNoAudio is returned from Speak when the stream ends normally without
// any audio, which would otherwise read as an empty clip.
var errSpeechNoAudio = errors.New("doubao speech stream ended without audio")

type speechSession struct {
	body   io.ReadCloser
	reader *bufio.Reader
	ctx    context.Context

	// pending is the audio decoded but not yet written to the pipe.
	pending  []byte
	finished bool
}

func (s *speechSession) run(stream *SpeechStream, pw *io.PipeWriter, cancel context.CancelFunc) {
	var err error
	defer func() {
		stream.err = err
		close(stream.done)
		_ = pw.CloseWithError(err)
		_ = s.body.Close()
		cancel()
	}()

	for {
		if len(s.pending) > 0 {
			chunk := s.pending
			s.pending = nil
			if _, err = pw.Write(chunk); err != nil {
				return
			}
		}
		if s.finished {
			return
		}
		if err = s.next(stream); err != nil {
			return
		}
	}
}

// next reads and applies one event.
func (s *speechSession) next(stream *SpeechStream) error {
	line, err := s.readLine()
	if err != nil && !(errors.Is(err, io.EOF) && len(line) > 0) {
		if ctxErr := s.ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		if errors.Is(err, io.EOF) {
			return fmt.Errorf("doubao speech stream ended before the final event: %w", io.ErrUnexpectedEOF)
		}
		if errors.Is(err, errSpeechLineTooLong) {
			return err
		}
		return fmt.Errorf("doubao speech read: %w", err)
	}
	line = bytes.TrimSpace(line)
	if len(line) == 0 {
		return nil
	}
	var ev speechEvent
	if err := json.Unmarshal(line, &ev); err != nil {
		return fmt.Errorf("decode doubao speech event: %w", err)
	}
	switch ev.Event {
	case "ready":
		if ev.SessionID != "" {
			stream.SessionID = ev.SessionID
		}
	case "audio":
		data, err := base64.StdEncoding.DecodeString(ev.Audio)
		if err != nil {
			return fmt.Errorf("decode doubao speech audio: %w", err)
		}
		s.pending = append(s.pending, data...)
	case "final":
		// The documented end event has is_final true and reason
		// TTS_STREAM_FINAL_REASON_CLOSED. A final event without is_final true,
		// or with another reason, is an abnormal end rather than a complete
		// clip. A missing reason is accepted.
		if ev.IsFinal == nil || !*ev.IsFinal {
			return fmt.Errorf("doubao speech final event without is_final true (reason %q)", ev.Reason)
		}
		if ev.Reason != "" && ev.Reason != speechFinalReasonClosed {
			return fmt.Errorf("doubao speech stream ended with reason %q, want %s", ev.Reason, speechFinalReasonClosed)
		}
		s.finished = true
	case "error":
		return speechEventError(http.StatusOK, ev.Error, stream.RequestID)
	}
	return nil
}

// readLine returns the next line, which may span several reads (HTTP chunks).
// At the end of the body it returns the last unterminated line with io.EOF.
func (s *speechSession) readLine() ([]byte, error) {
	var line []byte
	for {
		chunk, err := s.reader.ReadSlice('\n')
		if len(line)+len(chunk) > speechMaxLine {
			return nil, errSpeechLineTooLong
		}
		line = append(line, chunk...)
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		return line, err
	}
}
