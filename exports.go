package uniai

import (
	"io"

	"github.com/quailyquaily/uniai/audio"
	"github.com/quailyquaily/uniai/chat"
	"github.com/quailyquaily/uniai/classify"
	"github.com/quailyquaily/uniai/embedding"
	"github.com/quailyquaily/uniai/image"
	"github.com/quailyquaily/uniai/jsonmap"
	"github.com/quailyquaily/uniai/rerank"
)

// JSONMap re-exports
type JSONMap = jsonmap.JSONMap

func NewJSONMap() JSONMap                              { return jsonmap.NewJSONMap() }
func NewJSONMapFromMap(m map[string]any) JSONMap       { return jsonmap.NewFromMap(m) }
func NewJSONMapFromJSONString(jsonText string) JSONMap { return jsonmap.NewFromJSONString(jsonText) }

// Chat re-exports
type (
	ChatOption         = chat.Option
	ChatRequest        = chat.Request
	ChatResult         = chat.Result
	ChatOptions        = chat.Options
	Message            = chat.Message
	Part               = chat.Part
	Tool               = chat.Tool
	ToolFunction       = chat.ToolFunction
	ToolChoice         = chat.ToolChoice
	ToolCall           = chat.ToolCall
	ToolCallFunction   = chat.ToolCallFunction
	CacheControl       = chat.CacheControl
	ReasoningEffort    = chat.ReasoningEffort
	ReasoningResult    = chat.ReasoningResult
	ReasoningBlock     = chat.ReasoningBlock
	Usage              = chat.Usage
	UsageCache         = chat.UsageCache
	UsageCost          = chat.UsageCost
	DebugFn            = chat.DebugFn
	ToolsEmulationMode = chat.ToolsEmulationMode
	OnStreamFunc       = chat.OnStreamFunc
	StreamEvent        = chat.StreamEvent
	ReasoningDelta     = chat.ReasoningDelta
	ReasoningDeltaType = chat.ReasoningDeltaType
	ToolCallDelta      = chat.ToolCallDelta
	HTTPError          = chat.HTTPError
)

const MaxHTTPErrorBodyBytes = chat.MaxHTTPErrorBodyBytes

const (
	RoleSystem    = chat.RoleSystem
	RoleUser      = chat.RoleUser
	RoleAssistant = chat.RoleAssistant
	RoleTool      = chat.RoleTool
)

const (
	PartTypeText        = chat.PartTypeText
	PartTypeImageURL    = chat.PartTypeImageURL
	PartTypeImageBase64 = chat.PartTypeImageBase64
)

const (
	ReasoningEffortNone    = chat.ReasoningEffortNone
	ReasoningEffortMinimal = chat.ReasoningEffortMinimal
	ReasoningEffortLow     = chat.ReasoningEffortLow
	ReasoningEffortMedium  = chat.ReasoningEffortMedium
	ReasoningEffortHigh    = chat.ReasoningEffortHigh
	ReasoningEffortMax     = chat.ReasoningEffortMax
	ReasoningEffortXHigh   = chat.ReasoningEffortXHigh
)

const (
	ReasoningDeltaSummary  = chat.ReasoningDeltaSummary
	ReasoningDeltaThinking = chat.ReasoningDeltaThinking
)

const (
	ToolsEmulationOff      = chat.ToolsEmulationOff
	ToolsEmulationFallback = chat.ToolsEmulationFallback
	ToolsEmulationForce    = chat.ToolsEmulationForce
)

func WithModel(model string) ChatOption       { return chat.WithModel(model) }
func WithProvider(provider string) ChatOption { return chat.WithProvider(provider) }
func WithInferenceProvider(inferenceProvider string) ChatOption {
	return chat.WithInferenceProvider(inferenceProvider)
}
func WithMessages(msgs ...Message) ChatOption        { return chat.WithMessages(msgs...) }
func WithMessage(msg Message) ChatOption             { return chat.WithMessage(msg) }
func WithReplaceMessages(msgs ...Message) ChatOption { return chat.WithReplaceMessages(msgs...) }
func WithTemperature(v float64) ChatOption           { return chat.WithTemperature(v) }
func WithTopP(v float64) ChatOption                  { return chat.WithTopP(v) }
func WithMaxTokens(v int) ChatOption                 { return chat.WithMaxTokens(v) }
func WithStop(stop string) ChatOption                { return chat.WithStop(stop) }
func WithStopWords(stops ...string) ChatOption       { return chat.WithStopWords(stops...) }
func WithPresencePenalty(v float64) ChatOption       { return chat.WithPresencePenalty(v) }
func WithFrequencyPenalty(v float64) ChatOption      { return chat.WithFrequencyPenalty(v) }
func WithUser(user string) ChatOption                { return chat.WithUser(user) }
func WithReasoningEffort(v ReasoningEffort) ChatOption {
	return chat.WithReasoningEffort(v)
}
func WithReasoningBudgetTokens(v int) ChatOption { return chat.WithReasoningBudgetTokens(v) }
func WithReasoningDetails() ChatOption           { return chat.WithReasoningDetails() }
func WithToolsEmulationMode(mode ToolsEmulationMode) ChatOption {
	return chat.WithToolsEmulationMode(mode)
}
func WithOnStream(fn OnStreamFunc) ChatOption { return chat.WithOnStream(fn) }
func WithDebugFn(fn DebugFn) ChatOption       { return chat.WithDebugFn(fn) }
func WithOpenAIOptions(opts JSONMap) ChatOption {
	return chat.WithOpenAIOptions(opts)
}
func WithAzureOptions(opts JSONMap) ChatOption {
	return chat.WithAzureOptions(opts)
}
func WithAnthropicOptions(opts JSONMap) ChatOption {
	return chat.WithAnthropicOptions(opts)
}
func WithBedrockOptions(opts JSONMap) ChatOption {
	return chat.WithBedrockOptions(opts)
}
func WithCloudflareOptions(opts JSONMap) ChatOption {
	return chat.WithCloudflareOptions(opts)
}
func WithTools(tools []Tool) ChatOption           { return chat.WithTools(tools) }
func WithToolChoice(choice ToolChoice) ChatOption { return chat.WithToolChoice(choice) }

func System(text string) Message    { return chat.System(text) }
func User(text string) Message      { return chat.User(text) }
func Assistant(text string) Message { return chat.Assistant(text) }

// AssistantToolCalls builds an assistant message that replays prior tool calls
// as-is, preserving provider-specific metadata such as Gemini thought signatures.
func AssistantToolCalls(toolCalls ...ToolCall) Message {
	return chat.AssistantToolCalls(toolCalls...)
}

// AssistantReplayMessages returns assistant messages that should be appended to
// conversation history before tool results or the next user turn.
func AssistantReplayMessages(result *ChatResult) []Message {
	return chat.AssistantReplayMessages(result)
}

func ToolResult(toolCallID, content string) Message { return chat.ToolResult(toolCallID, content) }

// ToolResultValue encodes a structured tool result as a tool message.
//
// JSON objects are preserved as-is. Non-object values such as strings, arrays,
// numbers, booleans, or null are wrapped as {"result": ...} so providers such
// as native Gemini receive an object payload.
func ToolResultValue(toolCallID string, value any) (Message, error) {
	return chat.ToolResultValue(toolCallID, value)
}
func SystemParts(parts ...Part) Message    { return chat.SystemParts(parts...) }
func UserParts(parts ...Part) Message      { return chat.UserParts(parts...) }
func AssistantParts(parts ...Part) Message { return chat.AssistantParts(parts...) }
func TextPart(text string) Part            { return chat.TextPart(text) }
func ImageURLPart(url string) Part         { return chat.ImageURLPart(url) }
func ImageBase64Part(mimeType, dataBase64 string) Part {
	return chat.ImageBase64Part(mimeType, dataBase64)
}
func WithPartCacheControl(part Part, ctrl CacheControl) Part {
	return chat.WithPartCacheControl(part, ctrl)
}
func WithToolCacheControl(tool Tool, ctrl CacheControl) Tool {
	return chat.WithToolCacheControl(tool, ctrl)
}
func CacheTTL5m() CacheControl { return chat.CacheTTL5m() }
func CacheTTL1h() CacheControl { return chat.CacheTTL1h() }

func ToolChoiceAuto() ToolChoice                { return chat.ToolChoiceAuto() }
func ToolChoiceNone() ToolChoice                { return chat.ToolChoiceNone() }
func ToolChoiceRequired() ToolChoice            { return chat.ToolChoiceRequired() }
func ToolChoiceFunction(name string) ToolChoice { return chat.ToolChoiceFunction(name) }

func FunctionTool(name, description string, paramsJSON []byte) Tool {
	return chat.FunctionTool(name, description, paramsJSON)
}

// Embedding re-exports
type (
	EmbeddingOption  = embedding.Option
	EmbeddingRequest = embedding.Request
	EmbeddingInput   = embedding.Input
	EmbeddingResult  = embedding.Result
)

func Embedding(model string, texts ...string) EmbeddingOption {
	return embedding.Embedding(model, texts...)
}
func WithEmbeddingProvider(provider string) EmbeddingOption { return embedding.WithProvider(provider) }
func WithEmbeddingInputs(inputs ...EmbeddingInput) EmbeddingOption {
	return embedding.WithInputs(inputs...)
}
func WithEmbeddingOptions(opts embedding.Options) EmbeddingOption { return embedding.WithOptions(opts) }

// Image re-exports
type (
	ImageOption      = image.Option
	ImageEditOption  = image.ImageEditOption
	ImageOptions     = image.Options
	ImageRequest     = image.Request
	ImageEditRequest = image.EditRequest
	InputImage       = image.InputImage
	ImageAsset       = image.ImageAsset
	ImageData        = image.ImageData
	ImageResult      = image.Result
	ImageUsage       = image.CreateImageUsage
)

func Image(model, prompt string) ImageOption          { return image.Image(model, prompt) }
func WithImageProvider(provider string) ImageOption   { return image.WithProvider(provider) }
func WithCount(count int) ImageOption                 { return image.WithCount(count) }
func WithImageOptions(opts image.Options) ImageOption { return image.WithOptions(opts) }
func ImageEdit(model, prompt string, images ...image.InputImage) ImageEditOption {
	return image.ImageEdit(model, prompt, images...)
}
func WithImageEditProvider(provider string) ImageEditOption { return image.WithEditProvider(provider) }
func WithImageEditCount(count int) ImageEditOption          { return image.WithEditCount(count) }
func WithImageEditOptions(opts image.Options) ImageEditOption {
	return image.WithEditOptions(opts)
}

// Audio re-exports
type (
	AudioOption  = audio.Option
	AudioRequest = audio.Request
	AudioResult  = audio.Result
	AudioSegment = audio.Segment
	AudioUsage   = audio.Usage
	AudioOptions = audio.Options
)

var ErrUnsupportedAudioFormat = audio.ErrUnsupportedAudioFormat

func Audio(model, audioBase64 string) AudioOption     { return audio.Audio(model, audioBase64) }
func WithAudioProvider(provider string) AudioOption   { return audio.WithProvider(provider) }
func WithAudio(audioBase64 string) AudioOption        { return audio.WithAudio(audioBase64) }
func WithAudioOptions(opts audio.Options) AudioOption { return audio.WithOptions(opts) }
func WithAudioModel(model string) AudioOption         { return audio.WithModel(model) }
func WithAudioFile(data []byte, filename, mimeType string) AudioOption {
	return audio.WithAudioFile(data, filename, mimeType)
}
func WithAudioReader(r io.Reader, filename, mimeType string) AudioOption {
	return audio.WithAudioReader(r, filename, mimeType)
}

// Doubao Speech file recognition (Client.Audio with the turbo API,
// Client.AudioTask by URL)
type DoubaoStatusError = audio.DoubaoStatusError

const (
	DoubaoModeStandard       = audio.DoubaoModeStandard
	DoubaoModeTurbo          = audio.DoubaoModeTurbo
	DoubaoResourceStandard   = audio.DoubaoResourceStandard
	DoubaoResourceStandardV1 = audio.DoubaoResourceStandardV1
	DoubaoResourceTurbo      = audio.DoubaoResourceTurbo
)

var (
	ErrAudioURLRequired      = audio.ErrAudioURLRequired
	ErrDoubaoAPIKeyRequired  = audio.ErrDoubaoAPIKeyRequired
	ErrDoubaoAudioTooLarge   = audio.ErrDoubaoAudioTooLarge
	ErrMiniMaxAPIKeyRequired = audio.ErrMiniMaxAPIKeyRequired
	ErrMiniMaxAudioTooLarge  = audio.ErrMiniMaxAudioTooLarge
)

// MiniMax speech-to-text error type.
type MiniMaxTranscriptionError = audio.MiniMaxTranscriptionError

func WithAudioURL(url string) AudioOption    { return audio.WithAudioURL(url) }
func WithDoubaoMode(mode string) AudioOption { return audio.WithDoubaoMode(mode) }

// Speech re-exports
type (
	SpeechOption  = audio.SpeechOption
	SpeechRequest = audio.SpeechRequest
	SpeechResult  = audio.SpeechResult
	SpeechOptions = audio.SpeechOptions
	RealtimeError = audio.RealtimeError
	// DoubaoSpeechError is a Doubao Speech error event.
	DoubaoSpeechError = audio.DoubaoSpeechError
	// MiniMaxSpeechError is a MiniMax TTS error.
	MiniMaxSpeechError = audio.MiniMaxSpeechError
)

const (
	SpeechFormatWAV     = audio.SpeechFormatWAV
	SpeechFormatPCM     = audio.SpeechFormatPCM
	SpeechFormatPCMU    = audio.SpeechFormatPCMU
	SpeechFormatPCMA    = audio.SpeechFormatPCMA
	SpeechFormatMP3     = audio.SpeechFormatMP3
	SpeechFormatOGGOpus = audio.SpeechFormatOGGOpus
	SpeechFormatFLAC    = audio.SpeechFormatFLAC
)

var ErrUnsupportedSpeechFormat = audio.ErrUnsupportedSpeechFormat

func WithSpeechProvider(provider string) SpeechOption { return audio.WithSpeechProvider(provider) }
func WithSpeechModel(model string) SpeechOption       { return audio.WithSpeechModel(model) }
func WithSpeechInput(input string) SpeechOption       { return audio.WithSpeechInput(input) }
func WithSpeechVoice(voice string) SpeechOption       { return audio.WithSpeechVoice(voice) }
func WithSpeechFormat(format string) SpeechOption     { return audio.WithSpeechFormat(format) }
func WithSpeechSpeed(speed float64) SpeechOption      { return audio.WithSpeechSpeed(speed) }
func WithSpeechInstructions(instructions string) SpeechOption {
	return audio.WithSpeechInstructions(instructions)
}
func WithSpeechOptions(opts audio.SpeechOptions) SpeechOption { return audio.WithSpeechOptions(opts) }

// Rerank re-exports
type (
	RerankOption = rerank.Option
	RerankResult = rerank.Result
	RerankInput  = rerank.Input
)

func Rerank(model, query string, docs ...RerankInput) RerankOption {
	return rerank.Rerank(model, query, docs...)
}
func WithRerankProvider(provider string) RerankOption  { return rerank.WithProvider(provider) }
func WithTopN(topN int) RerankOption                   { return rerank.WithTopN(topN) }
func WithReturnDocuments(returnDocs bool) RerankOption { return rerank.WithReturnDocuments(returnDocs) }

// Classify re-exports
type (
	ClassifyOption = classify.Option
	ClassifyResult = classify.Result
	ClassifyInput  = classify.Input
)

func Classify(model string, labels []string, inputs ...ClassifyInput) ClassifyOption {
	return classify.Classify(model, labels, inputs...)
}
func WithClassifyProvider(provider string) ClassifyOption { return classify.WithProvider(provider) }
