package bedrock

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"hash/crc32"
	"io"
	"net/http"
	"runtime"
	"strings"
	"testing"
)

type testEventHeader struct {
	name  string
	kind  uint8
	raw   []byte
	str   string
	intV  int64
	bytes []byte
}

func testStringHeader(name, value string) testEventHeader {
	return testEventHeader{name: name, kind: eventHeaderString, str: value}
}

func encodeTestEventHeader(buf *bytes.Buffer, h testEventHeader) {
	buf.WriteByte(uint8(len(h.name)))
	buf.WriteString(h.name)
	buf.WriteByte(h.kind)
	if h.raw != nil {
		buf.Write(h.raw)
		return
	}
	switch h.kind {
	case eventHeaderBoolTrue, eventHeaderBoolFalse:
	case eventHeaderByte:
		buf.WriteByte(byte(h.intV))
	case eventHeaderShort:
		_ = binary.Write(buf, binary.BigEndian, int16(h.intV))
	case eventHeaderInteger:
		_ = binary.Write(buf, binary.BigEndian, int32(h.intV))
	case eventHeaderLong, eventHeaderTimestamp:
		_ = binary.Write(buf, binary.BigEndian, h.intV)
	case eventHeaderByteArray:
		_ = binary.Write(buf, binary.BigEndian, uint16(len(h.bytes)))
		buf.Write(h.bytes)
	case eventHeaderString:
		_ = binary.Write(buf, binary.BigEndian, uint16(len(h.str)))
		buf.WriteString(h.str)
	case eventHeaderUUID:
		buf.Write(h.bytes[:16])
	}
}

func encodeEventStreamFrame(headers []testEventHeader, payload []byte) []byte {
	var hbuf bytes.Buffer
	for _, h := range headers {
		encodeTestEventHeader(&hbuf, h)
	}
	headersBytes := hbuf.Bytes()
	totalLen := uint32(minEventStreamFrameLen + len(headersBytes) + len(payload))
	headersLen := uint32(len(headersBytes))

	var frame bytes.Buffer
	frame.Grow(int(totalLen))

	var preludePrefix [8]byte
	binary.BigEndian.PutUint32(preludePrefix[0:4], totalLen)
	binary.BigEndian.PutUint32(preludePrefix[4:8], headersLen)
	preludeCRC := crc32.ChecksumIEEE(preludePrefix[:])

	frame.Write(preludePrefix[:])
	_ = binary.Write(&frame, binary.BigEndian, preludeCRC)
	frame.Write(headersBytes)
	frame.Write(payload)

	msgCRC := crc32.ChecksumIEEE(frame.Bytes())
	_ = binary.Write(&frame, binary.BigEndian, msgCRC)
	return frame.Bytes()
}

func encodeChunkEventFrame(eventJSON string) []byte {
	payload, _ := json.Marshal(map[string]string{
		"bytes": base64.StdEncoding.EncodeToString([]byte(eventJSON)),
	})
	return encodeEventStreamFrame([]testEventHeader{
		testStringHeader(":message-type", "event"),
		testStringHeader(":event-type", "chunk"),
		testStringHeader(":content-type", "application/json"),
	}, payload)
}

func encodeChunkStream(events ...string) []byte {
	var buf bytes.Buffer
	for _, ev := range events {
		buf.Write(encodeChunkEventFrame(ev))
	}
	return buf.Bytes()
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

type trackingReadCloser struct {
	io.Reader
	closed bool
}

func (r *trackingReadCloser) Close() error {
	r.closed = true
	return nil
}

type oneByteReader struct {
	r io.Reader
}

func (o *oneByteReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	return o.r.Read(p[:1])
}

func TestEventStreamDecoderValidFramesViaOneByteReader(t *testing.T) {
	uuidBytes := []byte("0123456789abcdef")
	frame1 := encodeEventStreamFrame([]testEventHeader{
		{name: "b-true", kind: eventHeaderBoolTrue},
		{name: "b-false", kind: eventHeaderBoolFalse},
		{name: "i8", kind: eventHeaderByte, intV: -7},
		{name: "i16", kind: eventHeaderShort, intV: -1234},
		{name: "i32", kind: eventHeaderInteger, intV: 987654},
		{name: "i64", kind: eventHeaderLong, intV: -9876543210},
		{name: "raw", kind: eventHeaderByteArray, bytes: []byte{1, 2, 3}},
		testStringHeader(":message-type", "event"),
		testStringHeader(":event-type", "chunk"),
		{name: "ts", kind: eventHeaderTimestamp, intV: 1798718400000},
		{name: "id", kind: eventHeaderUUID, bytes: uuidBytes},
	}, []byte(`{"bytes":"aGVsbG8="}`))

	frame2 := encodeEventStreamFrame(nil, nil) // valid empty-header, empty-payload 16-byte frame

	var stream bytes.Buffer
	stream.Write(frame1)
	stream.Write(frame2)

	dec := newEventStreamDecoder(&oneByteReader{r: &stream})

	msg1, err := dec.Next()
	if err != nil {
		t.Fatalf("frame 1 decode failed: %v", err)
	}
	if !msg1.Headers["b-true"].boolV || msg1.Headers["b-false"].boolV {
		t.Fatalf("unexpected bool headers: %+v", msg1.Headers)
	}
	if msg1.Headers["i8"].intV != -7 || msg1.Headers["i16"].intV != -1234 ||
		msg1.Headers["i32"].intV != 987654 || msg1.Headers["i64"].intV != -9876543210 ||
		msg1.Headers["ts"].intV != 1798718400000 {
		t.Fatalf("unexpected integer headers: %+v", msg1.Headers)
	}
	if !bytes.Equal(msg1.Headers["raw"].bytes, []byte{1, 2, 3}) ||
		!bytes.Equal(msg1.Headers["id"].bytes, uuidBytes) {
		t.Fatalf("unexpected byte/uuid headers: %+v", msg1.Headers)
	}
	if msg1.HeaderString(":event-type") != "chunk" {
		t.Fatalf("unexpected :event-type: %q", msg1.HeaderString(":event-type"))
	}
	chunk, err := decodeStreamChunkPayload(msg1.Payload)
	if err != nil || string(chunk) != "hello" {
		t.Fatalf("chunk = %q, err = %v", chunk, err)
	}

	msg2, err := dec.Next()
	if err != nil {
		t.Fatalf("frame 2 decode failed: %v", err)
	}
	if len(msg2.Headers) != 0 || len(msg2.Payload) != 0 {
		t.Fatalf("expected empty frame 2, got %+v", msg2)
	}

	if msg3, err := dec.Next(); !errors.Is(err, io.EOF) || msg3 != nil {
		t.Fatalf("expected clean io.EOF at boundary, got msg=%+v err=%v", msg3, err)
	}
}

func TestEventStreamDecoderRejectsBadCRCsAndInvalidLengths(t *testing.T) {
	t.Run("bad prelude CRC", func(t *testing.T) {
		frame := encodeChunkEventFrame(`{"type":"ping"}`)
		frame[11] ^= 0xFF
		_, err := newEventStreamDecoder(bytes.NewReader(frame)).Next()
		if err == nil || !strings.Contains(err.Error(), "prelude crc") {
			t.Fatalf("expected prelude crc error, got %v", err)
		}
	})

	t.Run("bad message CRC", func(t *testing.T) {
		frame := encodeChunkEventFrame(`{"type":"ping"}`)
		frame[len(frame)-1] ^= 0xFF
		_, err := newEventStreamDecoder(bytes.NewReader(frame)).Next()
		if err == nil || !strings.Contains(err.Error(), "message crc") {
			t.Fatalf("expected message crc error, got %v", err)
		}
	})

	t.Run("total length under 16", func(t *testing.T) {
		var prelude [12]byte
		binary.BigEndian.PutUint32(prelude[0:4], 15)
		binary.BigEndian.PutUint32(prelude[4:8], 0)
		binary.BigEndian.PutUint32(prelude[8:12], crc32.ChecksumIEEE(prelude[:8]))
		_, err := newEventStreamDecoder(bytes.NewReader(prelude[:])).Next()
		if err == nil || !strings.Contains(err.Error(), "invalid frame length") {
			t.Fatalf("expected invalid frame length error, got %v", err)
		}
	})

	t.Run("headers length exceeds frame capacity", func(t *testing.T) {
		var prelude [12]byte
		binary.BigEndian.PutUint32(prelude[0:4], 32)
		binary.BigEndian.PutUint32(prelude[4:8], 17)
		binary.BigEndian.PutUint32(prelude[8:12], crc32.ChecksumIEEE(prelude[:8]))
		_, err := newEventStreamDecoder(bytes.NewReader(prelude[:])).Next()
		if err == nil || !strings.Contains(err.Error(), "headers length") {
			t.Fatalf("expected headers length error, got %v", err)
		}
	})

	t.Run("oversized length rejected without large allocation", func(t *testing.T) {
		var prelude [12]byte
		binary.BigEndian.PutUint32(prelude[0:4], 0x7FFFFFFF) // ~2 GiB
		binary.BigEndian.PutUint32(prelude[4:8], 0)
		binary.BigEndian.PutUint32(prelude[8:12], crc32.ChecksumIEEE(prelude[:8]))

		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		_, err := newEventStreamDecoder(bytes.NewReader(prelude[:])).Next()
		runtime.ReadMemStats(&after)

		if err == nil || !strings.Contains(err.Error(), "exceeds") {
			t.Fatalf("expected oversized frame error, got %v", err)
		}
		if delta := after.TotalAlloc - before.TotalAlloc; delta > 64*1024 {
			t.Fatalf("unexpected allocation %d bytes before length rejection", delta)
		}
	})

	t.Run("unknown header value type", func(t *testing.T) {
		frame := encodeEventStreamFrame([]testEventHeader{
			{name: "bad", kind: 99, raw: []byte{}},
		}, nil)
		_, err := newEventStreamDecoder(bytes.NewReader(frame)).Next()
		if err == nil || !strings.Contains(err.Error(), "unknown header value type") {
			t.Fatalf("expected unknown header value type error, got %v", err)
		}
	})
}

func TestEventStreamDecoderRejectsPrematureEOF(t *testing.T) {
	fullFrame := encodeChunkEventFrame(`{"type":"content_block_delta","delta":{"type":"text_delta","text":"hi"}}`)
	// Every truncation from 1 byte up to len(fullFrame)-1 must return a non-EOF error.
	for cut := 1; cut < len(fullFrame); cut++ {
		_, err := newEventStreamDecoder(bytes.NewReader(fullFrame[:cut])).Next()
		if err == nil || err == io.EOF {
			t.Fatalf("cut=%d/%d: expected premature EOF error, got %v", cut, len(fullFrame), err)
		}
	}
}

func TestDecodeStreamChunkPayloadValidation(t *testing.T) {
	for _, bad := range []string{
		``,
		`not-json`,
		`{}`,
		`{"bytes":null}`,
		`{"bytes":"***not-base64***"}`,
	} {
		if _, err := decodeStreamChunkPayload([]byte(bad)); err == nil {
			t.Fatalf("expected chunk decode error for %q", bad)
		}
	}
	// RawStdEncoding (unpadded) fallback should also work.
	got, err := decodeStreamChunkPayload([]byte(`{"bytes":"aGVsbG8"}`))
	if err != nil || string(got) != "hello" {
		t.Fatalf("raw base64 fallback failed: got=%q err=%v", got, err)
	}
}
