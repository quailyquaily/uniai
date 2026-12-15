package audio

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"sync"

	"github.com/quailyquaily/uniai/chat"
	"github.com/quailyquaily/uniai/internal/providers/doubao"
	"github.com/quailyquaily/uniai/internal/providers/minimax"
	"github.com/quailyquaily/uniai/internal/providers/openai"
	"github.com/quailyquaily/uniai/jsonmap"
)

// Speech output formats. Each provider supports a subset; an unsupported
// format returns ErrUnsupportedSpeechFormat.
//
// OpenAI: the Realtime API, the only OpenAI route that serves a speech model
// after 2027-01-06, outputs PCM and G.711 audio; SpeechFormatWAV wraps its PCM
// in a WAV header. mp3, opus, aac and flac are not available.
//
// Doubao Speech (TTS 3.0): mp3 (the default), pcm and ogg_opus.
//
// MiniMax (t2a_v2): mp3 (the default), pcm, wav and flac.
const (
	// SpeechFormatWAV is WAV audio. On OpenAI it is 16-bit mono PCM at 24 kHz
	// wrapped in a streaming WAV header whose length fields are 0xFFFFFFFF
	// until SpeechResult.Bytes sets them to the real length. On MiniMax the
	// provider returns a complete WAV container and Audio is the raw body.
	SpeechFormatWAV = "wav"
	// SpeechFormatPCM is raw PCM: 16-bit little-endian mono at 24 kHz on
	// OpenAI, and at SpeechResult.SampleRate on Doubao Speech and MiniMax.
	SpeechFormatPCM = "pcm"
	// SpeechFormatPCMU is G.711 mu-law at 8 kHz. OpenAI only.
	SpeechFormatPCMU = "pcmu"
	// SpeechFormatPCMA is G.711 A-law at 8 kHz. OpenAI only.
	SpeechFormatPCMA = "pcma"
	// SpeechFormatMP3 is MP3. Doubao Speech and MiniMax.
	SpeechFormatMP3 = "mp3"
	// SpeechFormatOGGOpus is Opus in an Ogg container, at 48 kHz. Doubao
	// Speech only.
	SpeechFormatOGGOpus = "ogg_opus"
	// SpeechFormatFLAC is FLAC audio. MiniMax only.
	SpeechFormatFLAC = "flac"
)

// ErrUnsupportedSpeechFormat is returned for an output format the provider
// cannot produce.
var ErrUnsupportedSpeechFormat = errors.New("unsupported speech format")

// RealtimeError is returned for a Realtime error event, or for a response that
// ended without completing (for example at max_output_tokens).
type RealtimeError struct {
	Type    string
	Code    string
	Message string
	Param   string
	// Status and Reason are set when a response ended without completing,
	// e.g. "incomplete" and "max_output_tokens".
	Status string
	Reason string
	// Usage is the usage the provider reported for a response that ended
	// without completing, with Cost set when the pricing catalog has a rule
	// for the model. Speech returns no SpeechResult when the response ends
	// before any audio, so this is where that usage is read. It is nil for an
	// error event, and when the response reported no usage.
	Usage *Usage
}

func (e *RealtimeError) Error() string {
	return (&openai.RealtimeError{
		Type: e.Type, Code: e.Code, Message: e.Message, Param: e.Param,
		Status: e.Status, Reason: e.Reason,
	}).Error()
}

// realtimeError maps a provider Realtime error to RealtimeError, pricing its
// usage with cost. Any other error is returned as it is.
func realtimeError(err error, cost func(Usage) (*chat.UsageCost, bool)) error {
	var src *openai.RealtimeError
	if !errors.As(err, &src) {
		return err
	}
	out := &RealtimeError{
		Type: src.Type, Code: src.Code, Message: src.Message, Param: src.Param,
		Status: src.Status, Reason: src.Reason,
	}
	if usage := realtimeUsage(src.Usage); usage != nil {
		if cost != nil {
			if c, ok := cost(*usage); ok {
				usage.Cost = c
			}
		}
		out.Usage = usage
	}
	return out
}

// DoubaoSpeechError is a Doubao Speech error event, returned from Speech for
// an HTTP error, or ending SpeechResult.Audio when it arrives mid-stream.
type DoubaoSpeechError = doubao.SpeechError

// MiniMaxSpeechError is a MiniMax TTS error, returned from Speech for an HTTP
// error or pre-audio base_resp error, or ending SpeechResult.Audio when a
// non-zero base_resp.status_code arrives mid-stream.
type MiniMaxSpeechError = minimax.SpeechError

type SpeechOptions struct {
	// OpenAI is merged into the Realtime session object of session.update,
	// for fields such as max_output_tokens or a custom voice
	// ({"audio": {"output": {"voice": {"id": "voice_..."}}}}). Fields uniai
	// sets itself are rejected: type, model, output_modalities, instructions,
	// audio.output.format and audio.input.turn_detection.
	OpenAI jsonmap.JSONMap `json:"openai_options,omitempty"`
	// Doubao is deep-merged into the Doubao Speech TTS 3.0 request body, for
	// fields such as language_code, output_format.sample_rate,
	// output_format.bit_rate, voice_settings.volume, voice_settings.pitch,
	// pronunciation_dictionary or watermark. Fields uniai sets itself are
	// rejected: text, ssml, model_id, output_format.format,
	// voice_settings.speed and voice_settings.instructions.
	Doubao jsonmap.JSONMap `json:"doubao_options,omitempty"`
	// MiniMax is deep-merged into the MiniMax t2a_v2 request body, for fields
	// such as language_boost, audio_setting.sample_rate, audio_setting.bitrate,
	// voice_setting.vol, voice_setting.pitch, or voice_setting.emotion. Fields
	// uniai sets itself are rejected: model, text, stream, output_format,
	// voice_setting.voice_id, voice_setting.speed, and audio_setting.format.
	MiniMax jsonmap.JSONMap `json:"minimax_options,omitempty"`
}

type SpeechRequest struct {
	// Provider is "openai" (the default), "doubao_speech", or "minimax".
	Provider string `json:"provider,omitempty"`
	// Model is a Realtime model on OpenAI (e.g. "gpt-realtime-2.1-mini"), the
	// model_id on Doubao Speech (empty means "doubao-seed-tts-3.0"), or the
	// MiniMax speech model (empty means "speech-2.8-hd").
	Model string `json:"model,omitempty"`
	// Input is the text to read aloud.
	Input string `json:"input,omitempty"`
	// Voice is a built-in voice name on OpenAI, where empty uses the provider
	// default. On Doubao Speech it is the voice ID and is required.
	Voice string `json:"voice,omitempty"`
	// Instructions describe how to speak (tone, pace, accent). On OpenAI they
	// never replace the instruction to read Input as written.
	Instructions string `json:"instructions,omitempty"`
	// Format is one of the SpeechFormat constants; empty means wav on OpenAI
	// and mp3 on Doubao Speech.
	Format string `json:"format,omitempty"`
	// Speed is 0.25 to 1.5 on OpenAI and 0.5 to 2.0 on Doubao Speech; zero
	// uses the provider default.
	Speed   float64       `json:"speed,omitempty"`
	Options SpeechOptions `json:"options,omitempty"`
}

type SpeechOption func(*SpeechRequest)

func BuildSpeechRequest(opts ...SpeechOption) *SpeechRequest {
	req := &SpeechRequest{}
	for _, opt := range opts {
		if opt != nil {
			opt(req)
		}
	}
	return req
}

func WithSpeechProvider(provider string) SpeechOption {
	return func(r *SpeechRequest) { r.Provider = provider }
}

func WithSpeechModel(model string) SpeechOption {
	return func(r *SpeechRequest) { r.Model = model }
}

func WithSpeechInput(input string) SpeechOption {
	return func(r *SpeechRequest) { r.Input = input }
}

func WithSpeechVoice(voice string) SpeechOption {
	return func(r *SpeechRequest) { r.Voice = voice }
}

func WithSpeechInstructions(instructions string) SpeechOption {
	return func(r *SpeechRequest) { r.Instructions = instructions }
}

func WithSpeechFormat(format string) SpeechOption {
	return func(r *SpeechRequest) { r.Format = format }
}

func WithSpeechSpeed(speed float64) SpeechOption {
	return func(r *SpeechRequest) { r.Speed = speed }
}

func WithSpeechOptions(opts SpeechOptions) SpeechOption {
	return func(r *SpeechRequest) { r.Options = opts }
}

// SpeechResult is a synthesis in progress. Read Audio to the end (or close
// it) to finish the request: the provider session, and the context passed to
// Speech, must stay open until then.
type SpeechResult struct {
	// Audio is the synthesized audio, streamed as the provider produces it.
	// It ends with io.EOF when the response completed, or with the error that
	// ended it. Close it to stop early.
	Audio io.ReadCloser `json:"-"`
	// Format is the SpeechFormat constant of Audio.
	Format     string `json:"format"`
	MIMEType   string `json:"mime_type"`
	SampleRate int    `json:"sample_rate"`
	// Model is the model the provider reported, or the requested one.
	Model string `json:"model,omitempty"`
	// InputCharacters is the number of Unicode code points in the input.
	InputCharacters int `json:"input_characters"`

	session      speechSession
	cost         func(Usage) (*chat.UsageCost, bool)
	fixWAVHeader bool

	once  sync.Once
	usage *Usage
}

// speechSession is the provider stream behind a SpeechResult.
type speechSession interface {
	// Wait blocks until the request finished and returns the error that
	// ended it, if any.
	Wait() error
	// Done is closed when the request finished.
	Done() <-chan struct{}
	// usage maps the provider's usage, without cost; nil when it reported none.
	usage() *Usage
	// transcript is the provider's transcript, if it gives one.
	transcript() string
}

// Wait blocks until the request finished and returns the error that ended it,
// if any. It returns only after Audio has been read to the end or closed.
func (r *SpeechResult) Wait() error {
	if r.session == nil {
		return nil
	}
	return r.session.Wait()
}

// Usage returns the usage the provider reported, with Cost set when the
// pricing catalog has a rule for the model. It is nil until the request
// finished (Audio returned io.EOF or Wait returned) and when the provider
// reported no usage, as on Doubao Speech.
func (r *SpeechResult) Usage() *Usage {
	if r.session == nil {
		return nil
	}
	select {
	case <-r.session.Done():
	default:
		return nil
	}
	r.once.Do(func() {
		usage := r.session.usage()
		if usage == nil {
			return
		}
		if r.cost != nil {
			if cost, ok := r.cost(*usage); ok {
				usage.Cost = cost
			}
		}
		r.usage = usage
	})
	return r.usage
}

// Transcript returns the provider's transcript of the audio it produced, once
// the request finished. Realtime models read Input because they are
// instructed to, not by a verbatim mode, so compare it with Input when the
// exact wording matters. It is empty on Doubao Speech, which reports none.
func (r *SpeechResult) Transcript() string {
	if r.session == nil {
		return ""
	}
	select {
	case <-r.session.Done():
	default:
		return ""
	}
	return r.session.transcript()
}

// openaiSpeechSession adapts an OpenAI Realtime speech stream.
type openaiSpeechSession struct {
	*openai.SpeechStream
	cost func(Usage) (*chat.UsageCost, bool)

	once sync.Once
	err  error
}

// Wait returns the error that ended the session, as a *RealtimeError when the
// provider reported one.
func (s *openaiSpeechSession) Wait() error {
	return s.mapped(s.SpeechStream.Wait())
}

// mapped maps the error that ended the session once, so Audio and Wait
// return the same value.
func (s *openaiSpeechSession) mapped(err error) error {
	s.once.Do(func() { s.err = realtimeError(err, s.cost) })
	return s.err
}

// audio is the stream's audio, ending with the mapped session error.
func (s *openaiSpeechSession) audio() io.ReadCloser {
	return &realtimeAudio{ReadCloser: s.SpeechStream.Audio, session: s}
}

type realtimeAudio struct {
	io.ReadCloser
	session *openaiSpeechSession
}

func (a *realtimeAudio) Read(p []byte) (int, error) {
	n, err := a.ReadCloser.Read(p)
	var src *openai.RealtimeError
	if errors.As(err, &src) {
		// The provider error is the one that ended the session.
		err = a.session.mapped(err)
	}
	return n, err
}

func (s *openaiSpeechSession) usage() *Usage {
	return realtimeUsage(s.SpeechStream.Usage())
}

func realtimeUsage(u *openai.RealtimeUsage) *Usage {
	if u == nil {
		return nil
	}
	return &Usage{
		Type:              "tokens",
		InputTokens:       u.InputTokens,
		InputTextTokens:   u.InputTokenDetails.TextTokens,
		InputAudioTokens:  u.InputTokenDetails.AudioTokens,
		CachedInputTokens: u.InputTokenDetails.CachedTokens,
		CachedTextTokens:  u.InputTokenDetails.CachedTokensDetails.TextTokens,
		CachedAudioTokens: u.InputTokenDetails.CachedTokensDetails.AudioTokens,
		OutputTokens:      u.OutputTokens,
		OutputTextTokens:  u.OutputTokenDetails.TextTokens,
		OutputAudioTokens: u.OutputTokenDetails.AudioTokens,
		TotalTokens:       u.TotalTokens,
	}
}

func (s *openaiSpeechSession) transcript() string { return s.SpeechStream.Transcript() }

// doubaoSpeechSession adapts a Doubao Speech TTS 3.0 stream. Its events report
// neither usage nor a transcript.
type doubaoSpeechSession struct {
	*doubao.SpeechStream
}

func (doubaoSpeechSession) usage() *Usage      { return nil }
func (doubaoSpeechSession) transcript() string { return "" }

// minimaxSpeechSession adapts a MiniMax t2a_v2 HTTP streaming session.
type minimaxSpeechSession struct {
	*minimax.SpeechStream
}

func (s minimaxSpeechSession) usage() *Usage {
	u := s.SpeechStream.Usage()
	if u == nil {
		return nil
	}
	return &Usage{
		Type:       "characters",
		Characters: u.Characters,
		Seconds:    u.Seconds,
	}
}

func (minimaxSpeechSession) transcript() string { return "" }

// Bytes reads the whole clip, closes Audio and waits for the request to
// finish. For OpenAI wav, the synthesized header is updated with the real lengths.
func (r *SpeechResult) Bytes() ([]byte, error) {
	data, err := io.ReadAll(r.Audio)
	_ = r.Audio.Close()
	if err != nil {
		return nil, err
	}
	if err := r.Wait(); err != nil {
		return nil, err
	}
	if r.fixWAVHeader && len(data) >= wavHeaderLen {
		binary.LittleEndian.PutUint32(data[4:8], uint32(len(data)-8))
		binary.LittleEndian.PutUint32(data[40:44], uint32(len(data)-wavHeaderLen))
	}
	return data, nil
}

const wavHeaderLen = 44

// wavStreamHeader is a PCM WAV header with unknown (0xFFFFFFFF) lengths.
func wavStreamHeader(sampleRate, channels, bitsPerSample int) []byte {
	blockAlign := channels * bitsPerSample / 8
	buf := &bytes.Buffer{}
	buf.WriteString("RIFF")
	_ = binary.Write(buf, binary.LittleEndian, uint32(0xFFFFFFFF))
	buf.WriteString("WAVEfmt ")
	_ = binary.Write(buf, binary.LittleEndian, uint32(16))
	_ = binary.Write(buf, binary.LittleEndian, uint16(1)) // PCM
	_ = binary.Write(buf, binary.LittleEndian, uint16(channels))
	_ = binary.Write(buf, binary.LittleEndian, uint32(sampleRate))
	_ = binary.Write(buf, binary.LittleEndian, uint32(sampleRate*blockAlign))
	_ = binary.Write(buf, binary.LittleEndian, uint16(blockAlign))
	_ = binary.Write(buf, binary.LittleEndian, uint16(bitsPerSample))
	buf.WriteString("data")
	_ = binary.Write(buf, binary.LittleEndian, uint32(0xFFFFFFFF))
	return buf.Bytes()
}

// prefixedReadCloser reads prefix, then the wrapped reader.
type prefixedReadCloser struct {
	io.Reader
	closer io.Closer
}

func (p *prefixedReadCloser) Close() error { return p.closer.Close() }

func withPrefix(prefix []byte, rc io.ReadCloser) io.ReadCloser {
	return &prefixedReadCloser{Reader: io.MultiReader(bytes.NewReader(prefix), rc), closer: rc}
}

type speechFormatSpec struct {
	realtime   string
	mimeType   string
	sampleRate int
	wav        bool
}

var speechFormats = map[string]speechFormatSpec{
	SpeechFormatWAV:  {realtime: openai.RealtimeAudioPCM, mimeType: "audio/wav", sampleRate: openai.RealtimePCMRate, wav: true},
	SpeechFormatPCM:  {realtime: openai.RealtimeAudioPCM, mimeType: "audio/pcm", sampleRate: openai.RealtimePCMRate},
	SpeechFormatPCMU: {realtime: openai.RealtimeAudioPCMU, mimeType: "audio/PCMU", sampleRate: 8000},
	SpeechFormatPCMA: {realtime: openai.RealtimeAudioPCMA, mimeType: "audio/PCMA", sampleRate: 8000},
}

var doubaoSpeechFormats = map[string]struct {
	format   string
	mimeType string
}{
	SpeechFormatMP3:     {format: doubao.SpeechFormatMP3, mimeType: "audio/mpeg"},
	SpeechFormatPCM:     {format: doubao.SpeechFormatPCM, mimeType: "audio/pcm"},
	SpeechFormatOGGOpus: {format: doubao.SpeechFormatOGGOpus, mimeType: "audio/ogg"},
}

var minimaxSpeechFormats = map[string]struct {
	format   string
	mimeType string
}{
	SpeechFormatMP3:  {format: minimax.SpeechFormatMP3, mimeType: "audio/mpeg"},
	SpeechFormatPCM:  {format: minimax.SpeechFormatPCM, mimeType: "audio/pcm"},
	SpeechFormatWAV:  {format: minimax.SpeechFormatWAV, mimeType: "audio/wav"},
	SpeechFormatFLAC: {format: minimax.SpeechFormatFLAC, mimeType: "audio/flac"},
}
