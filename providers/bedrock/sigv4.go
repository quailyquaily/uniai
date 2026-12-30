package bedrock

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	bedrockSigningService = "bedrock"
	sigV4Algorithm        = "AWS4-HMAC-SHA256"
	sigV4Termination      = "aws4_request"
	amzDateFormat         = "20060102T150405Z"
	amzDateStampFormat    = "20060102"
)

type awsCredentials struct {
	accessKey    string
	secretKey    string
	sessionToken string
}

func isValidAWSRegion(region string) bool {
	if region == "" {
		return false
	}
	for i := 0; i < len(region); i++ {
		c := region[i]
		isLower := c >= 'a' && c <= 'z'
		isUpper := c >= 'A' && c <= 'Z'
		isDigit := c >= '0' && c <= '9'
		if !isLower && !isUpper && !isDigit && c != '-' {
			return false
		}
	}
	return true
}

func buildBedrockURL(region, modelID, operation string) (*url.URL, error) {
	if !isValidAWSRegion(region) {
		return nil, fmt.Errorf("bedrock invalid aws region %q", region)
	}
	if modelID == "" {
		return nil, fmt.Errorf("bedrock model arn is required")
	}
	if operation == "" {
		return nil, fmt.Errorf("bedrock operation is required")
	}
	escapedPath := "/model/" + awsEscapePath(modelID, true) + "/" + operation
	host := "bedrock-runtime." + region + ".amazonaws.com"
	u, err := url.Parse("https://" + host + escapedPath)
	if err != nil {
		return nil, fmt.Errorf("bedrock build url: %w", err)
	}
	if u.Scheme != "https" || u.Host != host || u.User != nil {
		return nil, fmt.Errorf("bedrock invalid endpoint url")
	}
	if escapedPath != u.Path {
		u.RawPath = escapedPath
	}
	return u, nil
}

// awsEscapePath escapes s per AWS RFC 3986 rules: [A-Za-z0-9-._~] remain
// unescaped and all other bytes are encoded as uppercase %XX. When escapeSlash
// is true, '/' is also escaped as %2F.
func awsEscapePath(s string, escapeSlash bool) string {
	const upperHex = "0123456789ABCDEF"
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if isAWSUnreserved(c) || (c == '/' && !escapeSlash) {
			b.WriteByte(c)
			continue
		}
		b.WriteByte('%')
		b.WriteByte(upperHex[c>>4])
		b.WriteByte(upperHex[c&0x0F])
	}
	return b.String()
}

func isAWSUnreserved(c byte) bool {
	return (c >= 'A' && c <= 'Z') ||
		(c >= 'a' && c <= 'z') ||
		(c >= '0' && c <= '9') ||
		c == '-' ||
		c == '.' ||
		c == '_' ||
		c == '~'
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func hmacSHA256(key, data []byte) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write(data)
	return mac.Sum(nil)
}

// signRequest signs req in place using AWS Signature Version 4 for service
// "bedrock". All application and custom headers must be set on req before
// calling signRequest.
func signRequest(req *http.Request, payloadHash string, creds awsCredentials, region string, now time.Time) {
	utc := now.UTC()
	amzDate := utc.Format(amzDateFormat)
	dateStamp := utc.Format(amzDateStampFormat)

	if h := req.Header.Get("Host"); h != "" && req.Host == "" {
		req.Host = h
	}
	req.Header.Del("Host")
	req.Header.Del("Authorization")
	req.Header.Set("X-Amz-Date", amzDate)
	if creds.sessionToken != "" {
		req.Header.Set("X-Amz-Security-Token", creds.sessionToken)
	} else {
		req.Header.Del("X-Amz-Security-Token")
	}

	host := canonicalHost(req)
	canonicalHeaders, signedHeaders := buildCanonicalHeaders(req, host)

	uriPath := "/"
	var rawQuery string
	if req.URL != nil {
		if ep := req.URL.EscapedPath(); ep != "" {
			uriPath = ep
		}
		rawQuery = canonicalQueryString(req.URL.Query())
	}
	// AWS SigV4 (non-S3) URI-encodes the escaped request path a second time when
	// forming CanonicalURI so percent-encoded path parameters (%3A, %2F) become
	// %253A, %252F in the canonical request.
	canonicalURI := awsEscapePath(uriPath, false)

	canonicalRequest := req.Method + "\n" +
		canonicalURI + "\n" +
		rawQuery + "\n" +
		canonicalHeaders + "\n" +
		signedHeaders + "\n" +
		payloadHash

	credentialScope := dateStamp + "/" + region + "/" + bedrockSigningService + "/" + sigV4Termination
	stringToSign := sigV4Algorithm + "\n" +
		amzDate + "\n" +
		credentialScope + "\n" +
		sha256Hex([]byte(canonicalRequest))

	signingKey := deriveSigV4Key(creds.secretKey, dateStamp, region, bedrockSigningService)
	signature := hex.EncodeToString(hmacSHA256(signingKey, []byte(stringToSign)))

	authHeader := fmt.Sprintf(
		"%s Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		sigV4Algorithm,
		creds.accessKey,
		credentialScope,
		signedHeaders,
		signature,
	)
	req.Header.Set("Authorization", authHeader)
}

func deriveSigV4Key(secret, dateStamp, region, service string) []byte {
	kDate := hmacSHA256([]byte("AWS4"+secret), []byte(dateStamp))
	kRegion := hmacSHA256(kDate, []byte(region))
	kService := hmacSHA256(kRegion, []byte(service))
	return hmacSHA256(kService, []byte(sigV4Termination))
}

func canonicalHost(req *http.Request) string {
	host := req.Host
	if host == "" && req.URL != nil {
		host = req.URL.Host
	}
	scheme := ""
	if req.URL != nil {
		scheme = req.URL.Scheme
	}
	if h, port, err := net.SplitHostPort(host); err == nil {
		if (strings.EqualFold(scheme, "https") && port == "443") ||
			(strings.EqualFold(scheme, "http") && port == "80") {
			return h
		}
	}
	return host
}

func shouldIgnoreHeaderForSigning(lowerKey string) bool {
	switch lowerKey {
	case "", "authorization", "user-agent", "x-amzn-trace-id", "expect", "transfer-encoding", "host", "content-length":
		return true
	default:
		return false
	}
}

func buildCanonicalHeaders(req *http.Request, host string) (canonicalHeaders, signedHeaders string) {
	grouped := make(map[string][]string, len(req.Header)+2)
	grouped["host"] = []string{trimExcessSpaces(host)}
	if req.ContentLength > 0 {
		grouped["content-length"] = []string{strconv.FormatInt(req.ContentLength, 10)}
	}

	for k, vals := range req.Header {
		lower := strings.ToLower(strings.TrimSpace(k))
		if shouldIgnoreHeaderForSigning(lower) || len(vals) == 0 {
			continue
		}
		cleaned := grouped[lower]
		for _, v := range vals {
			cleaned = append(cleaned, trimExcessSpaces(v))
		}
		grouped[lower] = cleaned
	}

	keys := make([]string, 0, len(grouped))
	for k := range grouped {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var b strings.Builder
	for _, k := range keys {
		b.WriteString(k)
		b.WriteByte(':')
		b.WriteString(strings.Join(grouped[k], ","))
		b.WriteByte('\n')
	}
	return b.String(), strings.Join(keys, ";")
}

func trimExcessSpaces(s string) string {
	s = strings.TrimSpace(s)
	if !strings.Contains(s, "  ") && !strings.ContainsAny(s, "\t\r\n") {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	inSpace := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == ' ' || c == '\t' || c == '\r' || c == '\n' {
			if !inSpace {
				b.WriteByte(' ')
				inSpace = true
			}
			continue
		}
		inSpace = false
		b.WriteByte(c)
	}
	return b.String()
}

func canonicalQueryString(values url.Values) string {
	if len(values) == 0 {
		return ""
	}
	type pair struct {
		k string
		v string
	}
	pairs := make([]pair, 0, len(values))
	for k, vs := range values {
		ek := awsEscapePath(k, true)
		if len(vs) == 0 {
			pairs = append(pairs, pair{k: ek, v: ""})
			continue
		}
		for _, v := range vs {
			pairs = append(pairs, pair{k: ek, v: awsEscapePath(v, true)})
		}
	}
	sort.Slice(pairs, func(i, j int) bool {
		if pairs[i].k != pairs[j].k {
			return pairs[i].k < pairs[j].k
		}
		return pairs[i].v < pairs[j].v
	})
	var b strings.Builder
	for i, p := range pairs {
		if i > 0 {
			b.WriteByte('&')
		}
		b.WriteString(p.k)
		b.WriteByte('=')
		b.WriteString(p.v)
	}
	return b.String()
}
