// Package minimax implements MiniMax speech synthesis (TTS) and speech-to-text
// (ASR) over HTTP.
//
// Sources, checked 2026-12-15:
//   - TTS HTTP streaming (t2a_v2): https://platform.minimax.io/docs/api-reference/speech-t2a-http
//   - ASR (speech_to_text, asr-1.0): https://platform.minimax.io/docs/api-reference/speech-to-text
//   - Pricing (PAYG): https://platform.minimax.io/docs/guides/pricing-paygo
//
// Not implemented in v1: WebSocket/bidirectional TTS (t2a_v2_bidi), async
// long-text TTS (t2a_async_v2), ASR SSE streaming, SRT/VTT export, and voice
// clone/design management endpoints.
package minimax

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/quailyquaily/uniai/internal/httputil"
	"github.com/quailyquaily/uniai/jsonmap"
)

const (
	// DefaultAPIBase is the official MiniMax international speech/ASR host.
	// Set MiniMaxAPIBase to https://api.minimax.cn or https://api.minimaxi.com
	// for the China hosts (checked 2026-12-15).
	DefaultAPIBase = "https://api.minimax.io"

	// DefaultSpeechModel is the default TTS model when none is specified.
	DefaultSpeechModel = "speech-2.8-hd"

	// DefaultSampleRate is the default TTS output sample rate in Hz.
	DefaultSampleRate = 32000

	// Supported TTS output formats.
	SpeechFormatMP3  = "mp3"
	SpeechFormatPCM  = "pcm"
	SpeechFormatWAV  = "wav"
	SpeechFormatFLAC = "flac"

	speechPath = "/v1/t2a_v2"

	// maxSpeechTextChars is the documented single-request character cap.
	maxSpeechTextChars = 10000

	// speechMaxChunkBytes bounds one JSON chunk/line in the response stream.
	speechMaxChunkBytes = 16 << 20

	// speechErrorBodyLimit bounds the error body read from a failed HTTP response.
	speechErrorBodyLimit = 64 << 10
)

// ErrMissingAPIKey is returned before any request when the MiniMax API key is empty.
var ErrMissingAPIKey = errors.New("minimax api key is required: set MiniMaxAPIKey")

var (
	errSpeechChunkTooLarge = errors.New("minimax speech chunk exceeds 16 MiB")
	errSpeechNoAudio       = errors.New("minimax speech stream ended without audio")
)

// speechClient has no overall timeout because the response streams while audio
// is generated; ctx bounds the request. Response headers still time out.
var speechClient = newSpeechClient(http.DefaultTransport)

func newSpeechClient(base http.RoundTripper) *http.Client {
	if transport, ok := base.(*http.Transport); ok {
		transport = transport.Clone()
		transport.ResponseHeaderTimeout = httputil.DefaultTimeout
		return &http.Client{Transport: transport}
	}
	return &http.Client{Transport: base}
}

// sameOriginClient returns a copy of client that follows only redirects to the
// origin of the original request, so Authorization and the request body are
// never resent to another host or over a downgraded scheme.
func sameOriginClient(client *http.Client, origin *url.URL) *http.Client {
	out := *client
	policy := client.CheckRedirect
	out.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		if next.URL.Scheme != origin.Scheme || !strings.EqualFold(next.URL.Host, origin.Host) || next.URL.User != nil {
			return fmt.Errorf("minimax speech redirect to %s://%s must stay on the configured origin", next.URL.Scheme, next.URL.Host)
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

// SpeechParams describes one MiniMax TTS synthesis request.
type SpeechParams struct {
	// Model is the MiniMax TTS model; empty uses DefaultSpeechModel.
	Model string
	Input string
	// Voice is voice_setting.voice_id.
	Voice string
	// Format is mp3 (default), pcm, wav, or flac.
	Format string
	// Speed is voice_setting.speed; zero leaves the provider default.
	Speed float64
	// Options are deep-merged into the request body.
	Options jsonmap.JSONMap
	// HTTPClient overrides the default streaming HTTP client when non-nil.
	HTTPClient *http.Client
}

// SpeechUsage carries usage reported in the final streaming chunk's extra_info.
type SpeechUsage struct {
	Characters int
	Seconds    float64
}

// SpeechStream is a synthesis in progress. Audio yields the hex-decoded audio
// bytes and ends with io.EOF after the status==2 chunk, or with the error that
// ended the stream. The response body stays open, and ctx must stay live, until
// Audio has been read to the end or closed.
type SpeechStream struct {
	Audio      io.ReadCloser
	Model      string
	SampleRate int
	TraceID    string

	done  chan struct{}
	err   error
	usage *SpeechUsage
}

// Wait blocks until the stream ended and returns the error that ended it, if any.
func (s *SpeechStream) Wait() error {
	<-s.done
	return s.err
}

// Done is closed when the stream ended.
func (s *SpeechStream) Done() <-chan struct{} { return s.done }

// Usage returns the billed character count and audio duration reported by
// MiniMax once the stream finished. It returns nil before Done is closed or
// when the server did not report extra_info.
func (s *SpeechStream) Usage() *SpeechUsage {
	select {
	case <-s.done:
		return s.usage
	default:
		return nil
	}
}

// SpeechError is a MiniMax TTS error from a non-200 HTTP response or a
// non-zero base_resp.status_code in the stream.
type SpeechError struct {
	HTTPStatus int
	StatusCode int
	Message    string
	TraceID    string
}

func (e *SpeechError) Error() string {
	var b strings.Builder
	b.WriteString("minimax speech error")
	if e.HTTPStatus != 0 && e.HTTPStatus != http.StatusOK {
		fmt.Fprintf(&b, " (http %d)", e.HTTPStatus)
	}
	if e.StatusCode != 0 && e.StatusCode != e.HTTPStatus {
		fmt.Fprintf(&b, " code %d", e.StatusCode)
	} else if e.StatusCode != 0 && e.HTTPStatus == 0 {
		fmt.Fprintf(&b, " code %d", e.StatusCode)
	}
	if e.Message != "" {
		fmt.Fprintf(&b, ": %s", e.Message)
	}
	if e.TraceID != "" {
		fmt.Fprintf(&b, " [trace_id %s]", e.TraceID)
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

var speechReservedOptions = []string{"model", "text", "stream", "output_format"}

// Speak posts the synthesis request to /v1/t2a_v2 with stream=true and returns
// once the first audio chunk is decoded, so HTTP errors and pre-audio
// base_resp errors are returned directly from Speak.
func Speak(ctx context.Context, apiKey, base string, params SpeechParams) (*SpeechStream, error) {
	apiKey = strings.TrimSpace(apiKey)
	if apiKey == "" {
		return nil, ErrMissingAPIKey
	}
	if strings.TrimSpace(params.Input) == "" {
		return nil, fmt.Errorf("input is required")
	}
	if n := utf8.RuneCountInString(params.Input); n > maxSpeechTextChars {
		return nil, fmt.Errorf("minimax speech input has %d characters; the limit is %d", n, maxSpeechTextChars)
	}

	body, model, sampleRate, err := buildSpeechBody(params)
	if err != nil {
		return nil, err
	}
	endpoint, err := endpointURL(base, speechPath)
	if err != nil {
		return nil, err
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("encode minimax speech request: %w", err)
	}

	streamCtx, cancel := context.WithCancel(ctx)
	req, err := http.NewRequestWithContext(streamCtx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		cancel()
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Content-Type", "application/json")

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
		return nil, fmt.Errorf("minimax speech request: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		defer cancel()
		defer resp.Body.Close()
		return nil, speechHTTPError(resp)
	}

	stream := &SpeechStream{
		Model:      model,
		SampleRate: sampleRate,
		TraceID:    strings.TrimSpace(resp.Header.Get("Trace-Id")),
		done:       make(chan struct{}),
	}
	cr := newChunkStreamReader(resp.Body, speechMaxChunkBytes)
	s := &speechSession{
		body:    resp.Body,
		reader:  cr,
		decoder: json.NewDecoder(cr),
		ctx:     streamCtx,
	}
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

// buildSpeechBody builds the /v1/t2a_v2 request body from a deep copy of
// params.Options so the caller's map is never mutated.
func buildSpeechBody(params SpeechParams) (map[string]any, string, int, error) {
	body := map[string]any{}
	if len(params.Options) > 0 {
		data, err := json.Marshal(params.Options)
		if err != nil {
			return nil, "", 0, fmt.Errorf("encode minimax speech options: %w", err)
		}
		if err := json.Unmarshal(data, &body); err != nil {
			return nil, "", 0, fmt.Errorf("encode minimax speech options: %w", err)
		}
	}
	for _, key := range speechReservedOptions {
		if _, ok := body[key]; ok {
			return nil, "", 0, fmt.Errorf("minimax speech option %q is set by uniai and cannot be overridden", key)
		}
	}

	voiceSetting, err := childObject(body, "voice_setting")
	if err != nil {
		return nil, "", 0, err
	}
	if _, ok := voiceSetting["voice_id"]; ok {
		return nil, "", 0, fmt.Errorf("minimax speech option %q is set by uniai and cannot be overridden; use WithSpeechVoice", "voice_setting.voice_id")
	}
	if _, ok := voiceSetting["speed"]; ok {
		return nil, "", 0, fmt.Errorf("minimax speech option %q is set by uniai and cannot be overridden; use WithSpeechSpeed", "voice_setting.speed")
	}

	audioSetting, err := childObject(body, "audio_setting")
	if err != nil {
		return nil, "", 0, err
	}
	if _, ok := audioSetting["format"]; ok {
		return nil, "", 0, fmt.Errorf("minimax speech option %q is set by uniai and cannot be overridden; use WithSpeechFormat", "audio_setting.format")
	}

	streamOptions, err := childObject(body, "stream_options")
	if err != nil {
		return nil, "", 0, err
	}
	if _, ok := streamOptions["exclude_aggregated_audio"]; !ok {
		streamOptions["exclude_aggregated_audio"] = true
	}

	format := strings.ToLower(strings.TrimSpace(params.Format))
	if format == "" {
		format = SpeechFormatMP3
	}
	switch format {
	case SpeechFormatMP3, SpeechFormatPCM, SpeechFormatWAV, SpeechFormatFLAC:
	default:
		return nil, "", 0, fmt.Errorf("unsupported minimax speech format %q", params.Format)
	}
	audioSetting["format"] = format

	sampleRate := DefaultSampleRate
	if rawRate, ok := audioSetting["sample_rate"]; ok {
		rate, err := positiveIntOption("audio_setting.sample_rate", rawRate)
		if err != nil {
			return nil, "", 0, err
		}
		sampleRate = rate
		audioSetting["sample_rate"] = sampleRate
	} else {
		audioSetting["sample_rate"] = sampleRate
	}

	model := strings.TrimSpace(params.Model)
	if model == "" {
		model = DefaultSpeechModel
	}
	body["model"] = model
	body["text"] = params.Input
	body["stream"] = true

	if voice := strings.TrimSpace(params.Voice); voice != "" {
		voiceSetting["voice_id"] = voice
	}
	if params.Speed != 0 {
		voiceSetting["speed"] = params.Speed
	}
	if len(voiceSetting) == 0 {
		delete(body, "voice_setting")
	}
	return body, model, sampleRate, nil
}

func positiveIntOption(name string, value any) (int, error) {
	number, ok := value.(float64)
	if !ok || math.IsNaN(number) || math.IsInf(number, 0) || number <= 0 || number != math.Trunc(number) {
		return 0, fmt.Errorf("minimax speech %s must be a positive integer", name)
	}
	return int(number), nil
}

func childObject(parent map[string]any, key string) (map[string]any, error) {
	value, ok := parent[key]
	if !ok || value == nil {
		child := map[string]any{}
		parent[key] = child
		return child, nil
	}
	child, ok := value.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("minimax speech option %q must be an object", key)
	}
	return child, nil
}

// IsOfficialHost reports whether host (hostname without port) is one of the
// official MiniMax API hosts (international or China, checked 2026-12-15).
func IsOfficialHost(host string) bool {
	switch strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), ".")) {
	case "api.minimax.io", "api.minimaxi.com", "api.minimax.cn":
		return true
	default:
		return false
	}
}

// trimASCIIFoldSuffix strips an ASCII suffix from s case-insensitively,
// preserving the original casing of the prefix.
func trimASCIIFoldSuffix(s, suffix string) (string, bool) {
	if len(s) < len(suffix) {
		return s, false
	}
	tail := s[len(s)-len(suffix):]
	for i := 0; i < len(suffix); i++ {
		a, b := tail[i], suffix[i]
		if a >= 'A' && a <= 'Z' {
			a += 'a' - 'A'
		}
		if b >= 'A' && b <= 'Z' {
			b += 'a' - 'A'
		}
		if a != b {
			return s, false
		}
	}
	return s[:len(s)-len(suffix)], true
}

func normalizeSpeechBase(base string) (*url.URL, error) {
	base = strings.TrimSpace(base)
	if base == "" {
		base = DefaultAPIBase
	}
	u, err := url.Parse(base)
	if err != nil {
		return nil, fmt.Errorf("invalid minimax api base: %w", err)
	}
	p := u.Path
	rawPath := u.RawPath
	if rawPath != "" {
		trimmedRaw := strings.TrimRight(rawPath, "/")
		if n := len(rawPath) - len(trimmedRaw); n > 0 && n <= len(p) {
			p = p[:len(p)-n]
			rawPath = trimmedRaw
		}
	} else {
		p = strings.TrimRight(p, "/")
	}
	if IsOfficialHost(u.Hostname()) {
		for _, suffix := range []string{"/anthropic/v1", "/anthropic", "/v1"} {
			if rawPath != "" {
				if trimmedRaw, ok := trimASCIIFoldSuffix(rawPath, suffix); ok {
					if trimmedPath, ok := trimASCIIFoldSuffix(p, suffix); ok {
						p = trimmedPath
						rawPath = trimmedRaw
					}
					break
				}
			} else if trimmed, ok := trimASCIIFoldSuffix(p, suffix); ok {
				p = trimmed
				break
			}
		}
	}
	u.Path = p
	u.RawPath = rawPath
	return u, nil
}

func endpointURL(base, path string) (string, error) {
	u, err := normalizeSpeechBase(base)
	if err != nil {
		return "", err
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return "", fmt.Errorf("invalid minimax api base scheme %q", u.Scheme)
	}
	if u.Host == "" {
		return "", fmt.Errorf("invalid minimax api base %q: missing host", base)
	}
	if u.User != nil {
		return "", fmt.Errorf("invalid minimax api base %q: URL credentials are not allowed", base)
	}
	if u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return "", fmt.Errorf("invalid minimax api base %q: a query or fragment is not allowed", base)
	}
	return strings.TrimRight(u.String(), "/") + path, nil
}

// isOfficialBase reports whether base targets one of the official MiniMax
// hosts (https on port 443, with no extra path prefix, credentials, query, or
// fragment after stripping a single /anthropic/v1, /anthropic, or /v1 suffix).
func isOfficialBase(base string) bool {
	u, err := normalizeSpeechBase(base)
	if err != nil {
		return false
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return false
	}
	if !IsOfficialHost(u.Hostname()) {
		return false
	}
	if port := u.Port(); port != "" && port != "443" {
		return false
	}
	if u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return false
	}
	return strings.Trim(u.EscapedPath(), "/") == ""
}

type baseResp struct {
	StatusCode int    `json:"status_code"`
	StatusMsg  string `json:"status_msg"`
}

type speechChunk struct {
	Data *struct {
		Audio  string `json:"audio"`
		Status int    `json:"status"`
	} `json:"data"`
	ExtraInfo *struct {
		AudioLength     float64 `json:"audio_length"`
		AudioSampleRate int     `json:"audio_sample_rate"`
		AudioSize       int64   `json:"audio_size"`
		Bitrate         int     `json:"bitrate"`
		WordCount       int     `json:"word_count"`
		UsageCharacters int     `json:"usage_characters"`
		AudioFormat     string  `json:"audio_format"`
		AudioChannel    int     `json:"audio_channel"`
	} `json:"extra_info"`
	TraceID  string    `json:"trace_id"`
	BaseResp *baseResp `json:"base_resp"`
}

func speechHTTPError(resp *http.Response) error {
	data, _ := io.ReadAll(io.LimitReader(resp.Body, speechErrorBodyLimit))
	traceID := strings.TrimSpace(resp.Header.Get("Trace-Id"))
	trimmed := bytes.TrimSpace(data)

	var body struct {
		BaseResp *baseResp `json:"base_resp"`
		TraceID  string    `json:"trace_id"`
		Error    *struct {
			Message string `json:"message"`
		} `json:"error"`
		Message string `json:"message"`
	}
	if json.Unmarshal(trimmed, &body) == nil {
		if body.TraceID != "" {
			traceID = body.TraceID
		}
		if body.BaseResp != nil && (body.BaseResp.StatusCode != 0 || body.BaseResp.StatusMsg != "") {
			code := body.BaseResp.StatusCode
			if code == 0 {
				code = resp.StatusCode
			}
			msg := strings.TrimSpace(body.BaseResp.StatusMsg)
			if msg == "" {
				msg = http.StatusText(resp.StatusCode)
			}
			return &SpeechError{
				HTTPStatus: resp.StatusCode,
				StatusCode: code,
				Message:    msg,
				TraceID:    traceID,
			}
		}
		if body.Error != nil && strings.TrimSpace(body.Error.Message) != "" {
			return &SpeechError{
				HTTPStatus: resp.StatusCode,
				StatusCode: resp.StatusCode,
				Message:    strings.TrimSpace(body.Error.Message),
				TraceID:    traceID,
			}
		}
		if strings.TrimSpace(body.Message) != "" {
			return &SpeechError{
				HTTPStatus: resp.StatusCode,
				StatusCode: resp.StatusCode,
				Message:    strings.TrimSpace(body.Message),
				TraceID:    traceID,
			}
		}
	}

	msg := strings.TrimSpace(string(trimmed))
	if msg == "" {
		msg = http.StatusText(resp.StatusCode)
	}
	return &SpeechError{
		HTTPStatus: resp.StatusCode,
		StatusCode: resp.StatusCode,
		Message:    msg,
		TraceID:    traceID,
	}
}

type speechSession struct {
	body    io.ReadCloser
	reader  *chunkStreamReader
	decoder *json.Decoder
	ctx     context.Context

	pending  []byte
	usage    *SpeechUsage
	finished bool
}

func (s *speechSession) run(stream *SpeechStream, pw *io.PipeWriter, cancel context.CancelFunc) {
	var err error
	defer func() {
		if s.usage != nil {
			stream.usage = s.usage
		}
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

func (s *speechSession) next(stream *SpeechStream) error {
	s.reader.resetBudget()
	var chunk speechChunk
	if err := s.decoder.Decode(&chunk); err != nil {
		if ctxErr := s.ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		if errors.Is(err, errSpeechChunkTooLarge) {
			return err
		}
		if errors.Is(err, io.EOF) {
			return fmt.Errorf("minimax speech stream ended before completion (status 2): %w", io.ErrUnexpectedEOF)
		}
		return fmt.Errorf("decode minimax speech chunk: %w", err)
	}

	if chunk.TraceID != "" && stream.TraceID == "" {
		stream.TraceID = chunk.TraceID
	}
	if chunk.BaseResp == nil {
		return fmt.Errorf("minimax speech chunk missing base_resp")
	}
	if chunk.BaseResp.StatusCode != 0 {
		traceID := chunk.TraceID
		if traceID == "" {
			traceID = stream.TraceID
		}
		return &SpeechError{
			HTTPStatus: http.StatusOK,
			StatusCode: chunk.BaseResp.StatusCode,
			Message:    chunk.BaseResp.StatusMsg,
			TraceID:    traceID,
		}
	}

	if chunk.ExtraInfo != nil {
		if chunk.ExtraInfo.UsageCharacters > 0 || chunk.ExtraInfo.AudioLength > 0 {
			s.usage = &SpeechUsage{
				Characters: chunk.ExtraInfo.UsageCharacters,
				Seconds:    chunk.ExtraInfo.AudioLength / 1000,
			}
		}
	}

	if chunk.Data != nil {
		if rawAudio := strings.TrimSpace(chunk.Data.Audio); rawAudio != "" {
			decoded, err := hex.DecodeString(rawAudio)
			if err != nil {
				return fmt.Errorf("decode minimax speech hex audio: %w", err)
			}
			s.pending = append(s.pending, decoded...)
		}
		if chunk.Data.Status == 2 {
			s.finished = true
		}
	}
	return nil
}

// chunkStreamReader adapts both SSE-framed ("data: {...}\n\n") and raw JSON
// object streams ("{...}\n{...}\n" or "{...}{...}") into a plain JSON object
// stream for json.Decoder, without buffering past a raw JSON object when the
// server flushes without a trailing newline.
type chunkStreamReader struct {
	br          *bufio.Reader
	maxBytes    int
	used        int
	atLineStart bool
	buf         []byte // processed bytes ready to emit
	raw         []byte // unprocessed bytes split off after a newline
}

func newChunkStreamReader(r io.Reader, maxBytes int) *chunkStreamReader {
	return &chunkStreamReader{
		br:          bufio.NewReaderSize(r, 64<<10),
		maxBytes:    maxBytes,
		atLineStart: true,
	}
}

func (c *chunkStreamReader) resetBudget() {
	c.used = 0
}

func (c *chunkStreamReader) Read(p []byte) (int, error) {
	for {
		if len(c.buf) > 0 {
			n := copy(p, c.buf)
			c.buf = c.buf[n:]
			c.used += n
			if c.used > c.maxBytes {
				return 0, errSpeechChunkTooLarge
			}
			return n, nil
		}

		if c.atLineStart {
			b, err := c.peekNonWhitespace()
			if err != nil {
				return 0, err
			}
			if b == '{' {
				c.atLineStart = false
				continue
			}
			// Non-JSON line start: handle SSE framing ("data: ...", comments,
			// event/id/retry lines), or pass through so json.Decoder reports a
			// syntax error on unexpected content.
			line, err := c.readBoundedLine()
			if err != nil && !(errors.Is(err, io.EOF) && len(line) > 0) {
				return 0, err
			}
			trimmed := bytes.TrimSpace(line)
			if len(trimmed) == 0 || trimmed[0] == ':' {
				if errors.Is(err, io.EOF) {
					return 0, io.EOF
				}
				continue
			}
			if bytes.HasPrefix(trimmed, []byte("data:")) {
				payload := bytes.TrimSpace(trimmed[len("data:"):])
				if len(payload) == 0 || bytes.Equal(payload, []byte("[DONE]")) {
					if errors.Is(err, io.EOF) {
						return 0, io.EOF
					}
					continue
				}
				c.buf = append(payload, '\n')
				continue
			}
			if bytes.HasPrefix(trimmed, []byte("event:")) ||
				bytes.HasPrefix(trimmed, []byte("id:")) ||
				bytes.HasPrefix(trimmed, []byte("retry:")) {
				if errors.Is(err, io.EOF) {
					return 0, io.EOF
				}
				continue
			}
			c.buf = line
			continue
		}

		// Inside a raw JSON line: emit buffered raw bytes first, or read
		// immediately available bytes from br up to the next newline.
		if len(c.raw) > 0 {
			chunk := c.raw
			if idx := bytes.IndexByte(chunk, '\n'); idx >= 0 {
				chunk = chunk[:idx+1]
			}
			n := copy(p, chunk)
			c.raw = c.raw[n:]
			if n > 0 && p[n-1] == '\n' {
				c.atLineStart = true
			}
			c.used += n
			if c.used > c.maxBytes {
				return 0, errSpeechChunkTooLarge
			}
			return n, nil
		}

		n, err := c.br.Read(p)
		if n > 0 {
			if idx := bytes.IndexByte(p[:n], '\n'); idx >= 0 {
				c.atLineStart = true
				if idx+1 < n {
					c.raw = append(c.raw[:0], p[idx+1:n]...)
					n = idx + 1
				}
			}
			c.used += n
			if c.used > c.maxBytes {
				return 0, errSpeechChunkTooLarge
			}
			return n, nil
		}
		if err != nil {
			return 0, err
		}
	}
}

func (c *chunkStreamReader) peekNonWhitespace() (byte, error) {
	for len(c.raw) > 0 {
		b := c.raw[0]
		if b == ' ' || b == '\t' || b == '\r' || b == '\n' {
			c.raw = c.raw[1:]
			continue
		}
		return b, nil
	}
	for {
		b, err := c.br.ReadByte()
		if err != nil {
			return 0, err
		}
		if b == ' ' || b == '\t' || b == '\r' || b == '\n' {
			continue
		}
		if err := c.br.UnreadByte(); err != nil {
			return 0, err
		}
		return b, nil
	}
}

func (c *chunkStreamReader) readBoundedLine() ([]byte, error) {
	var line []byte
	if len(c.raw) > 0 {
		if idx := bytes.IndexByte(c.raw, '\n'); idx >= 0 {
			if idx+1 > c.maxBytes {
				return nil, errSpeechChunkTooLarge
			}
			line = append(line, c.raw[:idx+1]...)
			c.raw = c.raw[idx+1:]
			return line, nil
		}
		if len(c.raw) > c.maxBytes {
			return nil, errSpeechChunkTooLarge
		}
		line = append(line, c.raw...)
		c.raw = nil
	}
	for {
		part, err := c.br.ReadSlice('\n')
		if len(line)+len(part) > c.maxBytes {
			return nil, errSpeechChunkTooLarge
		}
		line = append(line, part...)
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		return line, err
	}
}
