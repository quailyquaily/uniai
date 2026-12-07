// Package apibase resolves the API base URLs that need care before a key is
// attached, such as the Ark base, which must never fall back to OpenAI.
package apibase

import (
	"net/url"
	"path"
	"strings"
)

const (
	// OpenAIDefault is the OpenAI SDK's default base.
	OpenAIDefault = "https://api.openai.com/v1"
	// ArkBeijing is Volcengine Ark's Beijing region. Other regions, such as
	// BytePlus ModelArk (https://ark.ap-southeast.bytepluses.com/api/v3), are
	// selected by passing their base explicitly.
	ArkBeijing = "https://ark.cn-beijing.volces.com/api/v3"
)

// ResolveArk returns base unless it is empty or reaches the OpenAI default
// service, in which case it returns ArkBeijing, so an Ark key is never sent
// to api.openai.com.
func ResolveArk(base string) string {
	if strings.TrimSpace(base) == "" || IsOpenAIDefault(base) {
		return ArkBeijing
	}
	return base
}

// openAIDefaultEndpoints are the endpoint paths, on api.openai.com, that a
// request built from OpenAIDefault reaches.
var openAIDefaultEndpoints = map[string]bool{
	"/v1/chat/completions": true,
	"/v1/models":           true,
}

// IsOpenAIDefault reports whether a request built from base reaches the same
// endpoint as one built from OpenAIDefault.
//
// It builds the request URLs the way they are actually sent instead of
// comparing base strings:
//
//   - The openai-go SDK (option.WithBaseURL) appends "/" to a non-empty base
//     path and resolves the endpoint against it with url.URL.Parse, which
//     applies RFC 3986 reference resolution, including dot-segment removal.
//     So "https://api.openai.com/v1//.." sends to /v1/chat/completions: the
//     ".." removes only the empty segment between the two slashes.
//   - ListModels appends "/models" to the base with trailing slashes trimmed
//     and sends the path as written.
//
// Each resulting path also counts as the default if a server that removes dot
// segments (RFC 3986) or folds repeated slashes and percent-encoding would
// reach the default endpoint. Matching more spellings only keeps a non-OpenAI
// key off OpenAI. Scheme, host (case-insensitive, ignoring a trailing dot),
// and effective port must match; user info, query, and fragment do not change
// the destination and are ignored.
func IsOpenAIDefault(base string) bool {
	base = strings.TrimSpace(base)
	u, err := url.Parse(base)
	if err != nil || u.Host == "" || !sameOrigin(u) {
		return false
	}
	for _, p := range requestPaths(base, u) {
		for _, candidate := range normalizedPaths(p) {
			if openAIDefaultEndpoints[candidate] {
				return true
			}
		}
	}
	return false
}

func requestPaths(base string, u *url.URL) []string {
	var paths []string
	// The SDK's resolution, as in option.WithBaseURL and
	// requestconfig.NewRequestConfig.
	sdkBase := *u
	if sdkBase.Path != "" && !strings.HasSuffix(sdkBase.Path, "/") {
		sdkBase.Path += "/"
	}
	for _, endpoint := range []string{"chat/completions", "models"} {
		if resolved, err := sdkBase.Parse(endpoint); err == nil {
			paths = append(paths, resolved.Path)
		}
	}
	// ListModels' construction.
	if trimmed, err := url.Parse(strings.TrimRight(base, "/")); err == nil {
		if models, err := url.Parse(trimmed.String() + "/models"); err == nil {
			paths = append(paths, models.Path)
		}
	}
	return paths
}

// normalizedPaths returns p as sent, after RFC 3986 dot-segment removal, and
// after path.Clean, which also folds repeated slashes. p is already decoded.
func normalizedPaths(p string) []string {
	if p == "" {
		p = "/"
	}
	root := &url.URL{Path: "/"}
	return []string{p, root.ResolveReference(&url.URL{Path: p}).Path, path.Clean("/" + p)}
}

func sameOrigin(u *url.URL) bool {
	scheme := strings.ToLower(u.Scheme)
	if scheme != "https" {
		return false
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if host != "api.openai.com" {
		return false
	}
	port := strings.TrimLeft(u.Port(), "0")
	return port == "" || port == "443"
}
