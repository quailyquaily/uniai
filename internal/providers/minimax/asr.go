package minimax

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"path"
	"sort"
	"strconv"
	"strings"

	"github.com/quailyquaily/uniai/internal/httputil"
	"github.com/quailyquaily/uniai/jsonmap"
)

const (
	// DefaultASRModel is the documented MiniMax ASR model.
	DefaultASRModel = "asr-1.0"

	// DefaultASRResponseFormat is the default response_format requested so
	// segments, speaker IDs, and audio duration are populated.
	DefaultASRResponseFormat = "verbose_json"

	asrPath = "/v1/speech_to_text"

	// MaxAudioBytes is the documented 50 MB upload cap on official MiniMax hosts
	// (api.minimax.io, api.minimax.cn, api.minimaxi.com; checked 2026-12-15).
	MaxAudioBytes = 50 << 20

	// audioSniffLen is how much of a stream is peeked to detect its format.
	audioSniffLen = 512

	// asrErrorBodyLimit bounds the error body read from a failed HTTP response.
	asrErrorBodyLimit = 64 << 10
)

// maxAudioBytes is MaxAudioBytes; tests lower it.
var maxAudioBytes = MaxAudioBytes

var (
	// ErrAudioTooLarge is returned when the audio exceeds 50 MB on an official host.
	ErrAudioTooLarge = errors.New("minimax speech: audio exceeds the 50 MB upload limit")
	// ErrUnsupportedAudioFormat is returned when the audio format cannot be
	// determined from the filename, MIME type, or content.
	ErrUnsupportedAudioFormat = errors.New("minimax speech: unsupported audio format")
)

// TranscriptionError is a failed MiniMax ASR response (4xx/5xx or non-zero base_resp).
type TranscriptionError struct {
	HTTPStatus int
	StatusCode int
	Message    string
	TraceID    string
}

func (e *TranscriptionError) Error() string {
	var b strings.Builder
	b.WriteString("minimax transcription error")
	if e.HTTPStatus != 0 {
		fmt.Fprintf(&b, " (http %d)", e.HTTPStatus)
	}
	if e.StatusCode != 0 && e.StatusCode != e.HTTPStatus {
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

// InputAudio describes the audio payload to upload for transcription.
type InputAudio struct {
	Filename string
	MIMEType string
	Data     []byte
	// Reader streams the audio when Data is empty, avoiding full buffering.
	Reader io.Reader
}

type asrSegment struct {
	ID      int     `json:"id,omitempty"`
	Start   float64 `json:"start"`
	End     float64 `json:"end"`
	Speaker string  `json:"speaker,omitempty"`
	Text    string  `json:"text,omitempty"`
}

type asrUsage struct {
	Type    string  `json:"type,omitempty"`
	Seconds float64 `json:"seconds,omitempty"`
}

type asrResult struct {
	Text     string       `json:"text,omitempty"`
	Language string       `json:"language,omitempty"`
	Duration float64      `json:"duration,omitempty"`
	Segments []asrSegment `json:"segments,omitempty"`
	Usage    *asrUsage    `json:"usage,omitempty"`
	Raw      any          `json:"raw,omitempty"`
}

type asrAPIResponse struct {
	Text     string       `json:"text"`
	Language string       `json:"language"`
	Duration float64      `json:"duration"`
	Segments []asrSegment `json:"segments"`
	TraceID  string       `json:"trace_id"`
	BaseResp *baseResp    `json:"base_resp"`
}

// audioExtensions maps MIME types to file extensions accepted by MiniMax ASR.
var audioExtensions = map[string]string{
	"audio/wav":       "wav",
	"audio/wave":      "wav",
	"audio/x-wav":     "wav",
	"audio/vnd.wave":  "wav",
	"audio/aiff":      "aiff",
	"audio/x-aiff":    "aiff",
	"audio/flac":      "flac",
	"audio/x-flac":    "flac",
	"audio/mp4":       "m4a",
	"audio/m4a":       "m4a",
	"audio/x-m4a":     "m4a",
	"audio/mpeg":      "mp3",
	"audio/mp3":       "mp3",
	"audio/aac":       "aac",
	"audio/x-aac":     "aac",
	"audio/ogg":       "ogg",
	"audio/opus":      "opus",
	"application/ogg": "ogg",
}

// Transcribe uploads audio to POST {base}/v1/speech_to_text with stream=false
// and returns the normalized audio.Result JSON.
func Transcribe(ctx context.Context, apiKey, base, model string, input InputAudio, options jsonmap.JSONMap) ([]byte, error) {
	return TranscribeWithClient(ctx, nil, apiKey, base, model, input, options)
}

// TranscribeWithClient uploads audio using httpClient when non-nil.
func TranscribeWithClient(ctx context.Context, httpClient *http.Client, apiKey, base, model string, input InputAudio, options jsonmap.JSONMap) ([]byte, error) {
	apiKey = strings.TrimSpace(apiKey)
	if apiKey == "" {
		return nil, ErrMissingAPIKey
	}
	model = strings.TrimSpace(model)
	if model == "" {
		model = DefaultASRModel
	}
	endpoint, err := endpointURL(base, asrPath)
	if err != nil {
		return nil, err
	}
	fields, err := buildASRFields(model, options)
	if err != nil {
		return nil, err
	}

	official := isOfficialBase(base)
	var (
		respData []byte
		traceID  string
	)
	if len(input.Data) == 0 && input.Reader != nil {
		respData, traceID, err = transcribeStream(ctx, httpClient, apiKey, endpoint, official, input, fields)
	} else {
		if len(input.Data) == 0 {
			return nil, fmt.Errorf("audio is required")
		}
		if official && len(input.Data) > maxAudioBytes {
			return nil, ErrAudioTooLarge
		}
		filename, mimeType, resolveErr := resolveAudioFile(input.Filename, input.MIMEType, input.Data)
		if resolveErr != nil {
			return nil, resolveErr
		}
		var buf bytes.Buffer
		writer := multipart.NewWriter(&buf)
		if writeErr := writeASRMultipart(writer, filename, mimeType, bytes.NewReader(input.Data), fields); writeErr != nil {
			return nil, writeErr
		}
		respData, traceID, err = doASRRequest(ctx, httpClient, apiKey, endpoint, writer.FormDataContentType(), &buf)
	}
	if err != nil {
		return nil, err
	}
	return mapASRResponse(respData, traceID)
}

type formField struct {
	key   string
	value string
}

// buildASRFields validates options without mutating the caller's map and
// returns deterministic multipart form fields.
func buildASRFields(model string, options jsonmap.JSONMap) ([]formField, error) {
	responseFormat := DefaultASRResponseFormat
	extra := make(map[string]any, len(options))
	for k, v := range options {
		switch k {
		case "file", "model":
			return nil, fmt.Errorf("minimax transcription option %q is set by uniai and cannot be overridden", k)
		case "stream":
			if !isFalseValue(v) {
				return nil, fmt.Errorf("minimax transcription option %q must be false; SSE streaming is not supported", k)
			}
		case "response_format":
			rf, ok := v.(string)
			if !ok {
				return nil, fmt.Errorf("minimax transcription option %q must be a string", k)
			}
			rf = strings.ToLower(strings.TrimSpace(rf))
			if rf == "" {
				continue
			}
			if rf != "verbose_json" && rf != "json" {
				return nil, fmt.Errorf("minimax transcription response_format %q is not supported; use verbose_json or json", rf)
			}
			responseFormat = rf
		default:
			extra[k] = v
		}
	}

	fields := []formField{
		{key: "model", value: model},
		{key: "response_format", value: responseFormat},
		{key: "stream", value: "false"},
	}

	keys := make([]string, 0, len(extra))
	for k := range extra {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if extra[k] == nil {
			continue
		}
		fields = append(fields, formField{key: k, value: formValue(extra[k])})
	}
	return fields, nil
}

func isFalseValue(v any) bool {
	switch x := v.(type) {
	case bool:
		return !x
	case string:
		return strings.EqualFold(strings.TrimSpace(x), "false")
	default:
		return false
	}
}

func transcribeStream(ctx context.Context, httpClient *http.Client, apiKey, endpoint string, official bool, input InputAudio, fields []formField) ([]byte, string, error) {
	src := bufio.NewReaderSize(input.Reader, audioSniffLen)
	head, err := src.Peek(audioSniffLen)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, "", fmt.Errorf("read audio: %w", err)
	}
	if len(head) == 0 {
		return nil, "", fmt.Errorf("audio is required")
	}
	filename, mimeType, err := resolveAudioFile(input.Filename, input.MIMEType, head)
	if err != nil {
		return nil, "", err
	}

	var audioReader io.Reader = src
	if official {
		audioReader = &maxBytesReader{r: src, remaining: int64(maxAudioBytes)}
	}

	pr, pw := io.Pipe()
	writer := multipart.NewWriter(pw)
	writeErrCh := make(chan error, 1)
	go func() {
		werr := writeASRMultipart(writer, filename, mimeType, audioReader, fields)
		_ = pw.CloseWithError(werr)
		writeErrCh <- werr
	}()

	respData, traceID, reqErr := doASRRequest(ctx, httpClient, apiKey, endpoint, writer.FormDataContentType(), pr)
	_ = pr.Close()
	writeErr := <-writeErrCh
	if reqErr != nil {
		if errors.Is(writeErr, ErrAudioTooLarge) {
			return nil, "", ErrAudioTooLarge
		}
		return nil, "", reqErr
	}
	if writeErr != nil {
		return nil, "", writeErr
	}
	return respData, traceID, nil
}

type maxBytesReader struct {
	r         io.Reader
	remaining int64
}

func (m *maxBytesReader) Read(p []byte) (int, error) {
	n, err := m.r.Read(p)
	m.remaining -= int64(n)
	if m.remaining < 0 {
		return n, ErrAudioTooLarge
	}
	return n, err
}

func writeASRMultipart(writer *multipart.Writer, filename, mimeType string, audio io.Reader, fields []formField) error {
	for _, f := range fields {
		if err := writer.WriteField(f.key, f.value); err != nil {
			_ = writer.Close()
			return err
		}
	}
	header := make(textproto.MIMEHeader)
	header.Set("Content-Disposition", fmt.Sprintf(`form-data; name="file"; filename="%s"`, escapeMultipartFilename(filename)))
	header.Set("Content-Type", mimeType)
	part, err := writer.CreatePart(header)
	if err != nil {
		_ = writer.Close()
		return err
	}
	if _, err := io.Copy(part, audio); err != nil {
		_ = writer.Close()
		return err
	}
	return writer.Close()
}

func doASRRequest(ctx context.Context, httpClient *http.Client, apiKey, endpoint, contentType string, body io.Reader) ([]byte, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, body)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Content-Type", contentType)

	client := sameOriginClient(httputil.ResolveClient(ctx, httpClient), req.URL)
	resp, err := client.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()

	traceID := strings.TrimSpace(resp.Header.Get("Trace-Id"))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", asrHTTPError(resp, traceID)
	}
	data, err := httputil.ReadBody(resp.Body)
	if err != nil {
		return nil, "", err
	}
	return data, traceID, nil
}

func asrHTTPError(resp *http.Response, traceID string) error {
	data, _ := io.ReadAll(io.LimitReader(resp.Body, asrErrorBodyLimit))
	trimmed := bytes.TrimSpace(data)

	var body struct {
		BaseResp *baseResp `json:"base_resp"`
		TraceID  string    `json:"trace_id"`
		Error    *struct {
			Message string `json:"message"`
		} `json:"error"`
		Message string `json:"message"`
		Detail  string `json:"detail"`
	}
	if len(trimmed) > 0 && trimmed[0] == '{' && json.Unmarshal(trimmed, &body) == nil {
		if body.TraceID != "" {
			traceID = body.TraceID
		}
		if body.BaseResp != nil && (body.BaseResp.StatusCode != 0 || strings.TrimSpace(body.BaseResp.StatusMsg) != "") {
			code := body.BaseResp.StatusCode
			if code == 0 {
				code = resp.StatusCode
			}
			msg := strings.TrimSpace(body.BaseResp.StatusMsg)
			if msg == "" {
				msg = http.StatusText(resp.StatusCode)
			}
			return &TranscriptionError{
				HTTPStatus: resp.StatusCode,
				StatusCode: code,
				Message:    msg,
				TraceID:    traceID,
			}
		}
		for _, candidate := range []string{
			func() string {
				if body.Error != nil {
					return body.Error.Message
				}
				return ""
			}(),
			body.Message,
			body.Detail,
		} {
			if msg := strings.TrimSpace(candidate); msg != "" {
				return &TranscriptionError{
					HTTPStatus: resp.StatusCode,
					StatusCode: resp.StatusCode,
					Message:    msg,
					TraceID:    traceID,
				}
			}
		}
	}

	// Non-JSON error body (or JSON without an error message): keep the HTTP status text.
	msg := http.StatusText(resp.StatusCode)
	if msg == "" {
		msg = fmt.Sprintf("HTTP %d", resp.StatusCode)
	}
	return &TranscriptionError{
		HTTPStatus: resp.StatusCode,
		StatusCode: resp.StatusCode,
		Message:    msg,
		TraceID:    traceID,
	}
}

func mapASRResponse(respData []byte, headerTraceID string) ([]byte, error) {
	trimmed := bytes.TrimSpace(respData)
	if len(trimmed) == 0 {
		return json.Marshal(&asrResult{})
	}
	var raw any
	if err := json.Unmarshal(trimmed, &raw); err != nil {
		return nil, fmt.Errorf("decode minimax transcription response: %w", err)
	}
	var resp asrAPIResponse
	if err := json.Unmarshal(trimmed, &resp); err != nil {
		return nil, fmt.Errorf("decode minimax transcription response: %w", err)
	}
	if resp.BaseResp != nil && resp.BaseResp.StatusCode != 0 {
		traceID := resp.TraceID
		if traceID == "" {
			traceID = headerTraceID
		}
		return nil, &TranscriptionError{
			HTTPStatus: http.StatusOK,
			StatusCode: resp.BaseResp.StatusCode,
			Message:    strings.TrimSpace(resp.BaseResp.StatusMsg),
			TraceID:    traceID,
		}
	}
	out := &asrResult{
		Text:     resp.Text,
		Language: resp.Language,
		Duration: resp.Duration,
		Segments: resp.Segments,
		Raw:      raw,
	}
	if resp.Duration > 0 {
		out.Usage = &asrUsage{
			Type:    "duration",
			Seconds: resp.Duration,
		}
	}
	return json.Marshal(out)
}

func resolveAudioFile(filename, mimeType string, head []byte) (string, string, error) {
	mimeType = normalizeAudioMIMEType(mimeType)
	filename = strings.TrimSpace(filename)
	if mimeType == "application/octet-stream" {
		mimeType = ""
	}
	if mimeType == "" && filename != "" {
		mimeType = normalizeAudioMIMEType(mime.TypeByExtension(path.Ext(filename)))
	}
	if mimeType == "" {
		if sniffed := sniffAudioMIME(head); sniffed != "" {
			mimeType = sniffed
		}
	}
	if filename != "" {
		if mimeType == "" {
			mimeType = "application/octet-stream"
		}
		return filename, mimeType, nil
	}
	ext, ok := audioExtensions[mimeType]
	if !ok {
		return "", "", fmt.Errorf("%w: cannot determine format (mime type %q); pass a filename or a supported mime type", ErrUnsupportedAudioFormat, mimeType)
	}
	return "audio." + ext, mimeType, nil
}

func sniffAudioMIME(head []byte) string {
	switch {
	case len(head) >= 12 && string(head[:4]) == "RIFF" && string(head[8:12]) == "WAVE":
		return "audio/wav"
	case len(head) >= 12 && string(head[:4]) == "FORM" && (string(head[8:12]) == "AIFF" || string(head[8:12]) == "AIFC"):
		return "audio/aiff"
	case len(head) >= 4 && string(head[:4]) == "fLaC":
		return "audio/flac"
	case len(head) >= 4 && string(head[:4]) == "OggS":
		return "audio/ogg"
	case len(head) >= 3 && string(head[:3]) == "ID3":
		return "audio/mpeg"
	case len(head) >= 12 && string(head[4:8]) == "ftyp":
		return "audio/mp4"
	case len(head) >= 2 && head[0] == 0xff && head[1]&0xe0 == 0xe0:
		if head[1]&0x06 == 0 {
			return "audio/aac"
		}
		return "audio/mpeg"
	}
	detected := normalizeAudioMIMEType(http.DetectContentType(head))
	if _, ok := audioExtensions[detected]; ok {
		return detected
	}
	return ""
}

func normalizeAudioMIMEType(mimeType string) string {
	mimeType = strings.TrimSpace(mimeType)
	if mimeType == "" {
		return ""
	}
	if parsed, _, err := mime.ParseMediaType(mimeType); err == nil {
		mimeType = parsed
	}
	return strings.ToLower(mimeType)
}

func escapeMultipartFilename(name string) string {
	name = strings.ReplaceAll(name, `\`, `\\`)
	name = strings.ReplaceAll(name, `"`, `\"`)
	name = strings.ReplaceAll(name, "\r", "")
	name = strings.ReplaceAll(name, "\n", "")
	return name
}

func formValue(value any) string {
	switch v := value.(type) {
	case string:
		return v
	case bool:
		return strconv.FormatBool(v)
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case float32:
		return strconv.FormatFloat(float64(v), 'f', -1, 32)
	case int:
		return strconv.Itoa(v)
	case int64:
		return strconv.FormatInt(v, 10)
	case fmt.Stringer:
		return v.String()
	}
	data, err := json.Marshal(value)
	if err != nil {
		return fmt.Sprint(value)
	}
	return string(data)
}
