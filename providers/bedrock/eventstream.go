package bedrock

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"strings"
)

const (
	eventStreamPreludeLen  = 12
	eventStreamCRCLen      = 4
	minEventStreamFrameLen = eventStreamPreludeLen + eventStreamCRCLen // 16
	maxEventStreamFrameLen = 16 * 1024 * 1024                          // 16 MiB
)

const (
	eventHeaderBoolTrue  uint8 = 0
	eventHeaderBoolFalse uint8 = 1
	eventHeaderByte      uint8 = 2
	eventHeaderShort     uint8 = 3
	eventHeaderInteger   uint8 = 4
	eventHeaderLong      uint8 = 5
	eventHeaderByteArray uint8 = 6
	eventHeaderString    uint8 = 7
	eventHeaderTimestamp uint8 = 8
	eventHeaderUUID      uint8 = 9
)

type eventHeaderValue struct {
	kind  uint8
	boolV bool
	intV  int64
	bytes []byte
	str   string
}

func (v eventHeaderValue) StringValue() (string, bool) {
	if v.kind == eventHeaderString {
		return v.str, true
	}
	return "", false
}

type eventStreamMessage struct {
	Headers map[string]eventHeaderValue
	Payload []byte
}

func (m *eventStreamMessage) HeaderString(name string) string {
	if m == nil || len(m.Headers) == 0 {
		return ""
	}
	if v, ok := m.Headers[name]; ok {
		if s, ok := v.StringValue(); ok {
			return s
		}
	}
	return ""
}

type eventStreamDecoder struct {
	r io.Reader
}

type eventStreamReadError struct {
	op  string
	err error
}

func (e *eventStreamReadError) Error() string {
	return fmt.Sprintf("bedrock eventstream %s read: %v", e.op, e.err)
}

func (e *eventStreamReadError) Unwrap() error {
	return e.err
}

func newEventStreamDecoder(r io.Reader) *eventStreamDecoder {
	return &eventStreamDecoder{r: r}
}

// Next decodes the next AWS binary EventStream message from the stream.
// It returns (nil, io.EOF) only on a clean EOF at a message boundary.
func (d *eventStreamDecoder) Next() (*eventStreamMessage, error) {
	var prelude [eventStreamPreludeLen]byte
	if _, err := io.ReadFull(d.r, prelude[:]); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, io.EOF
		}
		return nil, &eventStreamReadError{op: "prelude", err: err}
	}

	totalLen := binary.BigEndian.Uint32(prelude[0:4])
	headersLen := binary.BigEndian.Uint32(prelude[4:8])
	preludeCRC := binary.BigEndian.Uint32(prelude[8:12])

	if totalLen < minEventStreamFrameLen {
		return nil, fmt.Errorf("bedrock eventstream invalid frame length %d (< %d)", totalLen, minEventStreamFrameLen)
	}
	if totalLen > maxEventStreamFrameLen {
		return nil, fmt.Errorf("bedrock eventstream frame length %d exceeds %d byte limit", totalLen, maxEventStreamFrameLen)
	}
	if headersLen > totalLen-minEventStreamFrameLen {
		return nil, fmt.Errorf("bedrock eventstream headers length %d exceeds frame capacity %d", headersLen, totalLen-minEventStreamFrameLen)
	}

	if gotCRC := crc32.ChecksumIEEE(prelude[:8]); gotCRC != preludeCRC {
		return nil, fmt.Errorf("bedrock eventstream prelude crc mismatch: got 0x%08x, want 0x%08x", gotCRC, preludeCRC)
	}

	payloadLen := totalLen - minEventStreamFrameLen - headersLen

	var headersBuf []byte
	if headersLen > 0 {
		headersBuf = make([]byte, headersLen)
		if err := readFullMidFrame(d.r, headersBuf); err != nil {
			return nil, &eventStreamReadError{op: "headers", err: err}
		}
	}

	var payloadBuf []byte
	if payloadLen > 0 {
		payloadBuf = make([]byte, payloadLen)
		if err := readFullMidFrame(d.r, payloadBuf); err != nil {
			return nil, &eventStreamReadError{op: "payload", err: err}
		}
	}

	var msgCRCBuf [eventStreamCRCLen]byte
	if err := readFullMidFrame(d.r, msgCRCBuf[:]); err != nil {
		return nil, &eventStreamReadError{op: "message crc", err: err}
	}
	wantMsgCRC := binary.BigEndian.Uint32(msgCRCBuf[:])

	crc := crc32.NewIEEE()
	_, _ = crc.Write(prelude[:])
	if len(headersBuf) > 0 {
		_, _ = crc.Write(headersBuf)
	}
	if len(payloadBuf) > 0 {
		_, _ = crc.Write(payloadBuf)
	}
	if gotMsgCRC := crc.Sum32(); gotMsgCRC != wantMsgCRC {
		return nil, fmt.Errorf("bedrock eventstream message crc mismatch: got 0x%08x, want 0x%08x", gotMsgCRC, wantMsgCRC)
	}

	headers, err := decodeEventStreamHeaders(headersBuf)
	if err != nil {
		return nil, err
	}

	return &eventStreamMessage{
		Headers: headers,
		Payload: payloadBuf,
	}, nil
}

func readFullMidFrame(r io.Reader, buf []byte) error {
	_, err := io.ReadFull(r, buf)
	if errors.Is(err, io.EOF) {
		return io.ErrUnexpectedEOF
	}
	return err
}

func decodeEventStreamHeaders(buf []byte) (map[string]eventHeaderValue, error) {
	if len(buf) == 0 {
		return nil, nil
	}
	headers := make(map[string]eventHeaderValue)
	off := 0
	for off < len(buf) {
		nameLen := int(buf[off])
		off++
		if nameLen == 0 {
			return nil, fmt.Errorf("bedrock eventstream header name is empty")
		}
		if off+nameLen > len(buf) {
			return nil, fmt.Errorf("bedrock eventstream truncated header name: %w", io.ErrUnexpectedEOF)
		}
		name := string(buf[off : off+nameLen])
		off += nameLen

		if off >= len(buf) {
			return nil, fmt.Errorf("bedrock eventstream missing header value type for %q: %w", name, io.ErrUnexpectedEOF)
		}
		valType := buf[off]
		off++

		var val eventHeaderValue
		val.kind = valType

		switch valType {
		case eventHeaderBoolTrue:
			val.boolV = true
		case eventHeaderBoolFalse:
			val.boolV = false
		case eventHeaderByte:
			if off+1 > len(buf) {
				return nil, fmt.Errorf("bedrock eventstream truncated byte header %q: %w", name, io.ErrUnexpectedEOF)
			}
			val.intV = int64(int8(buf[off]))
			off++
		case eventHeaderShort:
			if off+2 > len(buf) {
				return nil, fmt.Errorf("bedrock eventstream truncated short header %q: %w", name, io.ErrUnexpectedEOF)
			}
			val.intV = int64(int16(binary.BigEndian.Uint16(buf[off : off+2])))
			off += 2
		case eventHeaderInteger:
			if off+4 > len(buf) {
				return nil, fmt.Errorf("bedrock eventstream truncated int32 header %q: %w", name, io.ErrUnexpectedEOF)
			}
			val.intV = int64(int32(binary.BigEndian.Uint32(buf[off : off+4])))
			off += 4
		case eventHeaderLong, eventHeaderTimestamp:
			if off+8 > len(buf) {
				return nil, fmt.Errorf("bedrock eventstream truncated 64-bit header %q: %w", name, io.ErrUnexpectedEOF)
			}
			val.intV = int64(binary.BigEndian.Uint64(buf[off : off+8]))
			off += 8
		case eventHeaderByteArray:
			if off+2 > len(buf) {
				return nil, fmt.Errorf("bedrock eventstream truncated byte array length for %q: %w", name, io.ErrUnexpectedEOF)
			}
			n := int(binary.BigEndian.Uint16(buf[off : off+2]))
			off += 2
			if off+n > len(buf) {
				return nil, fmt.Errorf("bedrock eventstream truncated byte array value for %q: %w", name, io.ErrUnexpectedEOF)
			}
			b := make([]byte, n)
			copy(b, buf[off:off+n])
			val.bytes = b
			off += n
		case eventHeaderString:
			if off+2 > len(buf) {
				return nil, fmt.Errorf("bedrock eventstream truncated string length for %q: %w", name, io.ErrUnexpectedEOF)
			}
			n := int(binary.BigEndian.Uint16(buf[off : off+2]))
			off += 2
			if off+n > len(buf) {
				return nil, fmt.Errorf("bedrock eventstream truncated string value for %q: %w", name, io.ErrUnexpectedEOF)
			}
			val.str = string(buf[off : off+n])
			off += n
		case eventHeaderUUID:
			if off+16 > len(buf) {
				return nil, fmt.Errorf("bedrock eventstream truncated uuid header %q: %w", name, io.ErrUnexpectedEOF)
			}
			b := make([]byte, 16)
			copy(b, buf[off:off+16])
			val.bytes = b
			off += 16
		default:
			return nil, fmt.Errorf("bedrock eventstream unknown header value type %d for %q", valType, name)
		}

		headers[name] = val
	}
	return headers, nil
}

func decodeStreamChunkPayload(payload []byte) ([]byte, error) {
	if len(payload) == 0 {
		return nil, fmt.Errorf("bedrock eventstream empty chunk payload")
	}
	var envelope struct {
		Bytes *string `json:"bytes"`
	}
	if err := json.Unmarshal(payload, &envelope); err != nil {
		return nil, fmt.Errorf("bedrock eventstream invalid chunk json: %w", err)
	}
	if envelope.Bytes == nil {
		return nil, fmt.Errorf("bedrock eventstream chunk missing bytes field")
	}
	decoded, err := base64.StdEncoding.DecodeString(*envelope.Bytes)
	if err != nil {
		decoded, err = base64.RawStdEncoding.DecodeString(*envelope.Bytes)
		if err != nil {
			return nil, fmt.Errorf("bedrock eventstream invalid chunk base64: %w", err)
		}
	}
	return decoded, nil
}

func decodeStreamException(msg *eventStreamMessage) error {
	code := sanitizeAWSErrorCode(msg.HeaderString(":exception-type"))
	if code == "" {
		code = sanitizeAWSErrorCode(msg.HeaderString(":error-code"))
	}
	jsonCode, message := extractErrorCodeAndMessage(msg.Payload)
	if code == "" && jsonCode != "" {
		code = jsonCode
	}
	if code == "" {
		if et := sanitizeAWSErrorCode(msg.HeaderString(":event-type")); et != "" && !strings.EqualFold(et, "exception") {
			code = et
		} else {
			code = "Exception"
		}
	}
	if message == "" {
		message = boundErrorText(msg.HeaderString(":error-message"))
	}
	return &bedrockAPIError{
		code:    code,
		message: message,
	}
}
