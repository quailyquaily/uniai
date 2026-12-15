# Copy this file to env.sh and fill in values, then run: source env.sh

# OpenAI
export TEST_OPENAI_API_KEY=""
export TEST_OPENAI_MODEL="gpt-5.2"
export TEST_OPENAI_IMAGE_MODEL="gpt-image-2"
export TEST_OPENAI_API_BASE=""
export TEST_OPENAI_AUDIO_MODEL="gpt-4o-mini-transcribe"
export TEST_OPENAI_AUDIO_FILEPATH=""
export TEST_OPENAI_SPEECH_MODEL="gpt-realtime-2.1-mini"

# OpenAI-compatible custom endpoint
export TEST_OPENAI_CUSTOM_API_KEY=""
export TEST_OPENAI_CUSTOM_API_BASE=""
export TEST_OPENAI_CUSTOM_MODEL="gpt-5.2"

# Gemini (native Gemini API for chat + embedding/image endpoints in this repo)
export TEST_GEMINI_API_KEY=""
export TEST_GEMINI_MODEL="gemini-2.5-pro"
export TEST_GEMINI_API_BASE=""

# xAI (OpenAI-compatible)
export TEST_XAI_API_KEY=""
export TEST_XAI_MODEL="grok-3-mini"
export TEST_XAI_API_BASE=""

# Deepseek (OpenAI-compatible)
export TEST_DEEPSEEK_API_KEY=""
export TEST_DEEPSEEK_MODEL="deepseek-v4-flash"
export TEST_DEEPSEEK_API_BASE=""

# Groq (OpenAI-compatible)
export TEST_GROQ_API_KEY=""
export TEST_GROQ_MODEL="llama-3.3-70b-versatile"

# Meta Model API (OpenAI-compatible)
export TEST_META_API_KEY=""
export TEST_META_MODEL="muse-spark-1.1"
export TEST_META_API_BASE=""

# Volcengine Ark / Doubao (OpenAI-compatible Chat Completions). Leave the base
# empty for Ark Beijing; set https://ark.ap-southeast.bytepluses.com/api/v3 for
# BytePlus ModelArk.
export TEST_ARK_API_KEY=""
export TEST_ARK_MODEL="doubao-seed-2-1-lite-260915"
export TEST_ARK_API_BASE=""

# Sakana AI (Responses-compatible)
export TEST_SAKANA_API_KEY=""
export TEST_SAKANA_MODEL="fugu-ultra"
export TEST_SAKANA_API_BASE=""

# Azure OpenAI
export TEST_AZURE_API_KEY=""
export TEST_AZURE_ENDPOINT=""
export TEST_AZURE_MODEL="o1-mini"

# Anthropic
export TEST_ANTHROPIC_API_KEY=""
export TEST_ANTHROPIC_API_BASE=""
export TEST_ANTHROPIC_MODEL="claude-3-5-sonnet"

# MiniMax (Anthropic-compatible Messages API)
export TEST_MINIMAX_API_KEY=""
export TEST_MINIMAX_API_BASE=""
export TEST_MINIMAX_MODEL="MiniMax-M4"

# AWS Bedrock
export TEST_BEDROCK_AWS_KEY=""
export TEST_BEDROCK_AWS_SECRET=""
export TEST_BEDROCK_AWS_REGION="us-east-1"
export TEST_BEDROCK_MODEL="claude-3-5-sonnet"
export TEST_BEDROCK_MODEL_ARN="arn:aws:bedrock:us-east-1::foundation-model/anthropic.claude-3-5-sonnet-20240620-v1:0"

# Cloudflare Workers AI
export TEST_CLOUDFLARE_ACCOUNT_ID=""
export TEST_CLOUDFLARE_API_TOKEN=""
export TEST_CLOUDFLARE_TEXT_MODEL="@cf/openai/gpt-oss-120b"
export TEST_CLOUDFLARE_EMBEDDING_MODEL=""
export TEST_CLOUDFLARE_IMAGE_MODEL=""
export TEST_CLOUDFLARE_AUDIO_MODEL=""
export TEST_CLOUDFLARE_AUDIO_FILEPATH=""

# Doubao Speech (豆包语音). A separate Volcengine service from Ark, with its
# own API key. Leave TEST_DOUBAO_SPEECH_API_BASE empty to use each service's
# own host (https://voice.cn-beijing.volces.com for text-to-speech,
# https://openspeech.bytedance.com for recognition); a base that is set is
# used for both.
# Text-to-speech, TTS 3.0: TEST_DOUBAO_SPEECH_VOICE is a TTS 3.0 voice ID,
# e.g. multi_female_tuanzi_v3_uranus_bigtts.
# File recognition:
# TEST_DOUBAO_SPEECH_AUDIO_FILEPATH: a local wav, mp3 or ogg (opus) file sent
# through Client.Audio to the turbo API (up to 100 MB and 2 hours).
# TEST_DOUBAO_SPEECH_AUDIO_URL: a public audio URL for Client.AudioTask.
# TEST_DOUBAO_SPEECH_MODE: the AudioTask mode, empty or "standard" (async),
# or "turbo".
export TEST_DOUBAO_SPEECH_API_KEY=""
export TEST_DOUBAO_SPEECH_API_BASE=""
export TEST_DOUBAO_SPEECH_VOICE=""
export TEST_DOUBAO_SPEECH_AUDIO_FILEPATH=""
export TEST_DOUBAO_SPEECH_AUDIO_URL=""
export TEST_DOUBAO_SPEECH_MODE=""

# Jina (embeddings/classify/rerank)
export TEST_JINA_API_KEY=""
export TEST_JINA_API_BASE=""
