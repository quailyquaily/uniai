# Image Generation and Editing

This document describes the currently implemented image behavior in `uniai`.

## Scope

- APIs: `Image`, `EditImage`
- Directions: text-to-image generation and prompt-based image editing
- Not included: image variations, mask-based localized editing, and Responses API multi-turn image generation

## Quick Start

Generate an image:

```go
img, err := client.Image(ctx,
    uniai.Image("gpt-image-2", "a minimal line-art cat"),
    uniai.WithCount(1),
)
```

Edit from one or more input images:

```go
edited, err := client.EditImage(ctx,
    uniai.ImageEdit("gpt-image-2", "redraw this in a clean product-photo style",
        uniai.InputImage{
            Filename: "source.png",
            MIMEType: "image/png",
            Data:     sourcePNG,
        },
    ),
    uniai.WithImageEditOptions(uniai.ImageOptions{
        OpenAI: uniai.JSONMap{
            "size":          "1024x1024",
            "quality":       "medium",
            "output_format": "png",
        },
    }),
)
```

Prefer `ImageResult.Images[*]` for generated output. Inline image bytes are stored as base64 on `ImageResult.Images[*].DataBase64`. `ImageResult.Data[*].B64JSON` and `ImageResult.MimeType` remain as compatibility fields for one minor release series.

`ImageResult.Raw` contains the upstream image API response as `json.RawMessage` for debugging.

When the provider returns image token usage and the active pricing catalog has a matching `image` rule, `ImageResult.Usage.Cost` contains a local USD estimate. See [`docs/pricing.md`](pricing.md) for catalog fields and formulas.

## Provider Routing

If `WithImageProvider(...)` is not set, `uniai` chooses a provider from the model name:

- `gemini-*` or `imagen-*`: Gemini
- any model containing `gpt-`: OpenAI
- `@cf/*`: Cloudflare Workers AI
- everything else: OpenAI

## Supported Models

OpenAI uses the Images API:

- `Image`: `POST /v1/images/generations`
- `EditImage`: `POST /v1/images/edits`

The OpenAI path supports GPT image models such as:

- `gpt-image-2.6-sunburst` and `gpt-image-2.6-flare`
- `gpt-image-2.5-sunburst` and `gpt-image-2.5-flare`, including dated snapshots
- `gpt-image-2`
- `gpt-image-2-*` snapshot IDs
- `gpt-image-1.5`
- `gpt-image-1`
- `gpt-image-1-mini`

Gemini has an explicit local allowlist:

- `imagen-3.0-generate-002`
- `gemini-2.5-flash-image`
- `gemini-3-pro-image` (`nano-banana-pro`)
- `gemini-3.1-flash-image` (`nano-banana-2`)
- `gemini-nano-banana-2.1` (`nano-banana-2.1`)
- `gemini-3.1-flash-lite-image`
- `gemini-nano-banana-3` (`nano-banana-3`)

Cloudflare Workers AI accepts `@cf/...` model IDs and forwards provider-specific options to Workers AI. Models containing `flux-2-` use multipart requests automatically.

`EditImage` is currently implemented for:

- OpenAI GPT Image 2.6 and 2.5 Sunburst/Flare, `gpt-image-2`, `gpt-image-2-*`, `gpt-image-1`, and `gpt-image-1-*`
- Gemini `gemini-3-pro-image`, `gemini-3.1-flash-image`, `gemini-nano-banana-2.1`, `gemini-3.1-flash-lite-image`, and `gemini-nano-banana-3`

Cloudflare image editing is not implemented yet.

## OpenAI GPT Image 2.6

`gpt-image-2.6-sunburst` and `gpt-image-2.6-flare` accept every GPT Image 2.5
option below, plus:

- `complexity`: `low`, `medium`, or `high`. If omitted, OpenAI uses `high`.
  Only 2.6 models accept it.
- `output_format: "svg"`: generation only. Requires a count of 1 and rejects
  `output_compression` and a transparent background. `EditImage` rejects it
  before sending. The result MIME type is `image/svg+xml`.
- `output_format: "gif"`: generation and editing. Optional `frame_count`
  (2-16, default 9) and `frame_duration_ms` (20-2000, default 200) are valid
  only with GIF output. `size` describes each frame and must be `auto` or
  edges that are multiples of 16. OpenAI also enforces a total request pixel
  budget that it does not publish, so oversized requests fail upstream. GIF
  rejects `output_compression` and a transparent background. The result MIME
  type is `image/gif`.

Markup-guided edits (`markup`) are available upstream for 2.5 and 2.6 but are
not implemented in `EditImage` yet.
Checked on 2026-11-18 against the [GPT Image 2.6 guide](https://developers.openai.com/api/docs/guides/image-generation#gpt-image-26).

## OpenAI GPT Image 2.5

`gpt-image-2.5-sunburst` and `gpt-image-2.5-flare` support generation and editing
with the same options shown below. They also accept `quality="xhigh"` and
`quality="max"`, and support transparent PNG or WebP output. Custom dimensions
follow the same limits as GPT Image 2. `uniai` defaults to `quality="medium"`;
set `quality="auto"` to let the model choose.

The embedded catalog includes both models and their `2026-09-08` snapshots.
See the [official image guide](https://developers.openai.com/api/docs/guides/image-generation).

## OpenAI `gpt-image-2`

Pass OpenAI-specific generation parameters through `WithImageOptions`:

```go
img, err := client.Image(ctx,
    uniai.Image("gpt-image-2", "a poster-style illustration of a quiet reading room"),
    uniai.WithCount(1),
    uniai.WithImageOptions(uniai.ImageOptions{
        OpenAI: uniai.JSONMap{
            "size":               "2048x1152",
            "quality":            "medium",
            "output_format":      "jpeg",
            "output_compression": 80,
            "background":         "auto",
            "moderation":         "auto",
        },
    }),
)
```

For edits, use the same provider-specific fields through `WithImageEditOptions`.

Supported OpenAI `gpt-image-2` options:

- `size`: `auto` or `<width>x<height>`.
- `quality`: `low`, `medium`, `high`, or `auto`. If omitted, `uniai` sends `medium`.
- `output_format`: `png`, `jpeg`, or `webp`. `jpg` is accepted and sent as `jpeg`. If omitted, `uniai` does not send this field and OpenAI defaults to `png`.
- `output_compression`: integer from 0 to 100. Valid only with `jpeg` or `webp`.
- `background`: `auto` or `opaque`. `transparent` is rejected for `gpt-image-2`.
- `moderation`: `auto` or `low`.
- `user`: optional end-user identifier.

For `gpt-image-2`, custom `size` values must satisfy OpenAI's constraints:

- both edges are multiples of 16
- maximum edge length is 3840 px
- long edge to short edge ratio is at most 3:1
- total pixels are between 655,360 and 8,294,400

`EditImage` does not send `mask` in the first pass. Without a mask, all input images are prompt-addressable reference images. Image order matters; write prompts that identify each image's role, such as "use the first image as the style reference and redraw the second image."

## Gemini Options

Gemini options are passed through `WithImageOptions(uniai.ImageOptions{Gemini: ...})`.

For `imagen-3.0-generate-002`:

- `aspect_ratio` or `aspectRatio`
- `safety_filter_level`
- `person_generation`

For `gemini-2.5-flash-image`, `gemini-3-pro-image`, `gemini-3.1-flash-image`, `gemini-nano-banana-2.1`, `gemini-3.1-flash-lite-image`, and `gemini-nano-banana-3`:

- `aspect_ratio` or `aspectRatio`
- `response_modalities` or `responseModalities`
- `image_size` or `imageSize`

`gemini-nano-banana-2.1` (checked 2026-12-21 against its
[model page](https://aistudio.google.com/docs/models/gemini-nano-banana-2.1))
accepts `1K` (default), `2K`, and `4K`, plus the panoramic `1:4`, `4:1`, `1:8`,
and `8:1` aspect ratios. Thinking tokens bill as text output ($7.50/M on
Standard).

`gemini-nano-banana-3` (checked 2026-12-09 against its
[model page](https://aistudio.google.com/docs/models/gemini-nano-banana-3))
accepts `1K` (default), `2K`, `4K`, and `8K`, plus the `1:4`, `4:1`, `1:8`, and
`8:1` aspect ratios. Google asks for a client timeout of at least 300 seconds
for `8K`, so give the request context that much time. Thinking is always on
(default `medium`) and its tokens bill as text output. `uniai` does not send
the model's `thinkingLevel`, `background`, or `task` (upscale, SVG layering)
settings, and it calls `generateContent`, not the Interactions API.

Gemini image editing sends input images as inline image parts to `generateContent`. `EditImage` currently returns one image per request for Gemini; `WithImageEditCount` greater than 1 is rejected on that path.

## Cloudflare Options

Cloudflare options are passed through `WithImageOptions(uniai.ImageOptions{Cloudflare: ...})` and merged into the provider payload.

- `prompt` is set from `uniai.Image(...)` unless already provided.
- `num_images` is set from `WithCount(...)` unless already provided.
- `multipart: true` forces multipart requests.
- Models containing `flux-2-` use multipart requests automatically.
