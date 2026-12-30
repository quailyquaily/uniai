package sse

import (
	"bufio"
	"bytes"
	"io"
)

// Event represents a single dispatched Server-Sent Event.
// Data holds the joined data field values, each terminated by '\n', and is
// allocated freshly per dispatched event so callers may retain or mutate it.
type Event struct {
	Type string
	Data []byte
}

// Reader synchronously parses a Server-Sent Events stream from an io.Reader
// without spawning background goroutines or interpreting provider payloads.
//
// Framing rules:
//   - Lines end with LF ("\n") or CRLF ("\r\n").
//   - Blank lines dispatch the accumulated event when at least one data field
//     was seen; blank lines without accumulated data dispatch nothing and reset
//     any pending event name.
//   - Lines starting with ':' are comments and ignored.
//   - "field: value" strips at most one leading ASCII space (' ') from value;
//     a line with no ':' is treated as a field name with an empty value.
//   - "data" appends value + "\n"; "event" sets Type (last wins within a block);
//     "id", "retry", and unknown fields are ignored.
//
// EOF and error rules:
//   - Clean EOF returns Next() == false and Err() == nil.
//   - EOF with an undispatched accumulated event (no trailing blank line) or a
//     mid-line partial drops the incomplete event and returns Next() == false
//     with Err() == nil.
//   - Any non-EOF read error stops scanning and is returned by Err().
type Reader struct {
	br      *bufio.Reader
	evt     Event
	err     error
	eof     bool
	lineBuf []byte
	dataBuf []byte
}

// NewReader returns a synchronous SSE Reader over r.
func NewReader(r io.Reader) *Reader {
	if r == nil {
		return &Reader{eof: true}
	}
	return &Reader{br: bufio.NewReader(r)}
}

// Next advances to the next dispatched event. It returns false when the stream
// reaches EOF or encounters a read error.
func (r *Reader) Next() bool {
	if r.err != nil || r.eof {
		return false
	}

	eventType := ""
	r.dataBuf = r.dataBuf[:0]

	for {
		line, err := r.readLine()
		if err != nil {
			r.evt = Event{}
			if err == io.EOF {
				r.eof = true
			} else {
				r.err = err
			}
			return false
		}

		if len(line) == 0 {
			if len(r.dataBuf) == 0 {
				eventType = ""
				continue
			}
			r.evt = Event{
				Type: eventType,
				Data: bytes.Clone(r.dataBuf),
			}
			return true
		}

		if line[0] == ':' {
			continue
		}

		name, value, hasColon := bytes.Cut(line, []byte(":"))
		if hasColon && len(value) > 0 && value[0] == ' ' {
			value = value[1:]
		}

		switch string(name) {
		case "data":
			r.dataBuf = append(r.dataBuf, value...)
			r.dataBuf = append(r.dataBuf, '\n')
		case "event":
			eventType = string(value)
		default:
			// Ignore id, retry, and unknown fields.
		}
	}
}

// Event returns the most recently dispatched event.
func (r *Reader) Event() Event {
	return r.evt
}

// Err returns the first non-EOF read error encountered by Next.
func (r *Reader) Err() error {
	return r.err
}

// readLine reads a single LF- or CRLF-terminated line without its line ending.
// The returned slice is only valid until the next call to readLine.
func (r *Reader) readLine() ([]byte, error) {
	frag, err := r.br.ReadSlice('\n')
	if err == nil {
		return trimLineEnding(frag), nil
	}
	if err != bufio.ErrBufferFull {
		return nil, err
	}

	r.lineBuf = append(r.lineBuf[:0], frag...)
	for err == bufio.ErrBufferFull {
		frag, err = r.br.ReadSlice('\n')
		r.lineBuf = append(r.lineBuf, frag...)
	}
	if err != nil {
		return nil, err
	}
	return trimLineEnding(r.lineBuf), nil
}

func trimLineEnding(line []byte) []byte {
	if len(line) > 0 && line[len(line)-1] == '\n' {
		line = line[:len(line)-1]
	}
	if len(line) > 0 && line[len(line)-1] == '\r' {
		line = line[:len(line)-1]
	}
	return line
}
