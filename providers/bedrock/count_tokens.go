package bedrock

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/quailyquaily/uniai/chat"
	"github.com/quailyquaily/uniai/internal/httputil"
)

type countTokensRequest struct {
	Input countTokensInput `json:"input"`
}

type countTokensInput struct {
	InvokeModel countTokensInvokeModel `json:"invokeModel"`
}

type countTokensInvokeModel struct {
	Body string `json:"body"`
}

type countTokensResponse struct {
	InputTokens *int `json:"inputTokens"`
}

// CountTokens sends the same native body as InvokeModel to Bedrock Runtime.
// Availability depends on the configured model and region.
func (p *Provider) CountTokens(ctx context.Context, req *chat.Request) (*chat.TokenCount, error) {
	if req == nil {
		return nil, fmt.Errorf("bedrock request is nil")
	}
	if len(req.Tools) > 0 {
		return nil, fmt.Errorf("%w: Bedrock adapter does not support tools", chat.ErrTokenCountUnsupported)
	}
	body, err := buildRequest(req, p.modelArn, true)
	if err != nil {
		return nil, err
	}

	reqBody, err := json.Marshal(countTokensRequest{
		Input: countTokensInput{
			InvokeModel: countTokensInvokeModel{
				Body: base64.StdEncoding.EncodeToString(body),
			},
		},
	})
	if err != nil {
		return nil, err
	}

	resp, err := p.doSignedPost(ctx, "count-tokens", reqBody, map[string]string{
		"Content-Type": "application/json",
	})
	if err != nil {
		var apiErr *bedrockAPIError
		if errors.As(err, &apiErr) && strings.EqualFold(apiErr.code, "ValidationException") {
			message := strings.ToLower(apiErr.message)
			if strings.Contains(message, "count") && (strings.Contains(message, "not support") || strings.Contains(message, "unsupported")) {
				return nil, fmt.Errorf("%w: %w", chat.ErrTokenCountUnsupported, err)
			}
		}
		return nil, err
	}
	defer resp.Body.Close()

	respData, err := httputil.ReadBody(resp.Body)
	if err != nil {
		return nil, err
	}

	var out countTokensResponse
	if err := json.Unmarshal(respData, &out); err != nil {
		return nil, fmt.Errorf("bedrock CountTokens: invalid response: %w", err)
	}
	if out.InputTokens == nil || *out.InputTokens < 0 {
		return nil, fmt.Errorf("bedrock CountTokens: missing or invalid inputTokens")
	}
	return &chat.TokenCount{Model: p.modelArn, InputTokens: *out.InputTokens}, nil
}
