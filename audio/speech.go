package audio

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"sync"

	"github.com/lyricat/goutils/structs"
	"github.com/quailyquaily/uniai/chat"
	"github.com/quailyquaily/uniai/internal/providers/openai"
)

// Speech output formats. The Realtime API, the only OpenAI route that serves a
// speech model after 2027-01-06, outputs PCM and G.711 audio; SpeechFormatWAV
// wraps its PCM in a WAV header. mp3, opus, aac and flac are not available.
const (
	// SpeechFormatWAV is 16-bit mono PCM at 24 kHz in a WAV container. While
	// streaming, the header's length fields are 0xFFFFFFFF, the usual marker
	// for an unknown length; SpeechResult.Bytes sets them to the real length.
	SpeechFormatWAV = "wav"
	// SpeechFormatPCM is raw 16-bit little-endian mono PCM at 24 kHz.
	SpeechFormatPCM = "pcm"
	// SpeechFormatPCMU is G.711 mu-law at 8 kHz.
	SpeechFormatPCMU = "pcmu"
	// SpeechFormatPCMA is G.711 A-law at 8 kHz.
	SpeechFormatPCMA = "pcma"
)

// ErrUnsupportedSpeechFormat is returned for an output format the provider
// cannot produce.
var ErrUnsupportedSpeechFormat = errors.New("unsupported speech format")

// RealtimeError is returned for a Realtime error event, or for a response that
// ended without completing (for example at max_output_tokens).
type RealtimeError = openai.RealtimeError

type SpeechOptions struct {
	// OpenAI is merged into the Realtime session object of session.update,
	// for fields such as max_output_tokens or a custom voice
	// ({"audio": {"output": {"voice": {"id": "voice_..."}}}}). Fields uniai
	// sets itself are rejected: type, model, output_modalities, instructions,
	// audio.output.format and audio.input.turn_detection.
	OpenAI structs.JSONMap `json:"openai_options,omitempty"`
}

type SpeechRequest struct {
	Provider string `json:"provider,omitempty"`
	// Model is a Realtime model, e.g. "gpt-realtime-2.1-mini".
	Model string `json:"model,omitempty"`
	// Input is the text to read aloud.
	Input string `json:"input,omitempty"`
	// Voice is a built-in voice name. Empty uses the provider default.
	Voice string `json:"voice,omitempty"`
	// Instructions describe how to speak (tone, pace, accent). They never
	// replace the instruction to read Input as written.
	Instructions string `json:"instructions,omitempty"`
	// Format is one of the SpeechFormat constants; empty means wav.
	Format string `json:"format,omitempty"`
	// Speed is 0.25 to 1.5 on OpenAI; zero uses the provider default.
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

	stream *openai.SpeechStream
	cost   func(Usage) (*chat.UsageCost, bool)

	once  sync.Once
	usage *Usage
}

// Wait blocks until the request finished and returns the error that ended it,
// if any. It returns only after Audio has been read to the end or closed.
func (r *SpeechResult) Wait() error {
	if r.stream == nil {
		return nil
	}
	return r.stream.Wait()
}

// Usage returns the usage the provider reported, with Cost set when the
// pricing catalog has a rule for the model. It is nil until the request
// finished (Audio returned io.EOF or Wait returned) and when the provider
// reported no usage.
func (r *SpeechResult) Usage() *Usage {
	if r.stream == nil {
		return nil
	}
	select {
	case <-r.stream.Done():
	default:
		return nil
	}
	r.once.Do(func() {
		u := r.stream.Usage()
		if u == nil {
			return
		}
		usage := &Usage{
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
// exact wording matters.
func (r *SpeechResult) Transcript() string {
	if r.stream == nil {
		return ""
	}
	return r.stream.Transcript()
}

// Bytes reads the whole clip, closes Audio and waits for the request to
// finish. For wav, the header carries the real lengths.
func (r *SpeechResult) Bytes() ([]byte, error) {
	data, err := io.ReadAll(r.Audio)
	_ = r.Audio.Close()
	if err != nil {
		return nil, err
	}
	if err := r.Wait(); err != nil {
		return nil, err
	}
	if r.Format == SpeechFormatWAV && len(data) >= wavHeaderLen {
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
