package sse

import (
	"bytes"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"
)

func collectEvents(r *Reader) ([]Event, error) {
	var events []Event
	for r.Next() {
		events = append(events, r.Event())
	}
	return events, r.Err()
}

type chunkedReader struct {
	data  []byte
	sizes []int
	step  int
}

func (r *chunkedReader) Read(p []byte) (int, error) {
	if len(r.data) == 0 {
		return 0, io.EOF
	}
	n := 1
	if len(r.sizes) > 0 {
		n = r.sizes[r.step%len(r.sizes)]
		r.step++
	}
	if n > len(p) {
		n = len(p)
	}
	if n > len(r.data) {
		n = len(r.data)
	}
	copy(p, r.data[:n])
	r.data = r.data[n:]
	return n, nil
}

type errAfterReader struct {
	data []byte
	err  error
}

func (r *errAfterReader) Read(p []byte) (int, error) {
	if len(r.data) == 0 {
		return 0, r.err
	}
	n := copy(p, r.data)
	r.data = r.data[n:]
	return n, nil
}

func TestReaderLFAndCRLF(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want []Event
	}{
		{
			name: "LF framing with leading and extra blank lines",
			raw:  "\n\nevent: message_start\ndata: {\"ok\":true}\n\n\ndata: second\n\n",
			want: []Event{
				{Type: "message_start", Data: []byte("{\"ok\":true}\n")},
				{Type: "", Data: []byte("second\n")},
			},
		},
		{
			name: "CRLF framing",
			raw:  "\r\nevent: delta\r\ndata: hello\r\n\r\n\r\ndata: world\r\n\r\n",
			want: []Event{
				{Type: "delta", Data: []byte("hello\n")},
				{Type: "", Data: []byte("world\n")},
			},
		},
		{
			name: "mixed LF and CRLF",
			raw:  "event: mixed\r\ndata: line1\ndata: line2\r\n\n",
			want: []Event{
				{Type: "mixed", Data: []byte("line1\nline2\n")},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := collectEvents(NewReader(strings.NewReader(tc.raw)))
			if err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %#v, want %#v", got, tc.want)
			}
		})
	}
}

func TestReaderCommentsAndIgnoredFields(t *testing.T) {
	raw := strings.Join([]string{
		": keep-alive",
		":",
		"",
		"id: 99",
		"retry: 3000",
		"custom: ignored",
		"bare_unknown",
		"",
		": comment before event",
		"event: update",
		": comment inside event: with colon",
		"id: 100",
		"data: payload",
		"retry: 500",
		"unknown: value",
		"",
	}, "\n") + "\n"

	got, err := collectEvents(NewReader(strings.NewReader(raw)))
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	want := []Event{{Type: "update", Data: []byte("payload\n")}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}

func TestReaderEmptyFieldsAndValueSpacing(t *testing.T) {
	raw := strings.Join([]string{
		"data:",
		"",
		"data: ",
		"",
		"data",
		"",
		"data:  two leading spaces",
		"data:\tleading tab",
		"data:nospace",
		"data: key: value",
		"",
	}, "\n") + "\n"

	got, err := collectEvents(NewReader(strings.NewReader(raw)))
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	want := []Event{
		{Type: "", Data: []byte("\n")},
		{Type: "", Data: []byte("\n")},
		{Type: "", Data: []byte("\n")},
		{Type: "", Data: []byte(" two leading spaces\n\tleading tab\nnospace\nkey: value\n")},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}

func TestReaderMultilineData(t *testing.T) {
	raw := "event: msg\ndata: first\ndata:\ndata: third\ndata\n\n"
	got, err := collectEvents(NewReader(strings.NewReader(raw)))
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	want := []Event{{
		Type: "msg",
		Data: []byte("first\n\nthird\n\n"),
	}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}

func TestReaderEventNameResetAndLastWins(t *testing.T) {
	raw := strings.Join([]string{
		"event: first",
		"event: second",
		"data: one",
		"",
		"data: two",
		"",
		"event: orphan_without_data",
		"",
		"data: three",
		"",
		"event: will_be_cleared_by_colon",
		"event:",
		"data: four",
		"",
		"event: will_be_cleared_by_bare",
		"event",
		"data: five",
		"",
	}, "\n") + "\n"

	got, err := collectEvents(NewReader(strings.NewReader(raw)))
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	want := []Event{
		{Type: "second", Data: []byte("one\n")},
		{Type: "", Data: []byte("two\n")},
		{Type: "", Data: []byte("three\n")},
		{Type: "", Data: []byte("four\n")},
		{Type: "", Data: []byte("five\n")},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}

func TestReaderOneByteFragmentedSplitCRLFAndSplitUTF8(t *testing.T) {
	// Includes 2-byte (é), 3-byte (日本語), and 4-byte (🌍🚀) UTF-8 runes across
	// comments, event names, and data lines, plus CRLF boundaries and >4KiB padding
	// so multi-byte UTF-8 and CRLF also straddle bufio.Reader's 4096-byte buffer boundary.
	padding := strings.Repeat("αβ🌍", 700) // 700 * 8 bytes = 5600 bytes (> 4096)
	raw := ": コメント 🌍\r\n" +
		"event: café-日本語-🚀\r\n" +
		"data: こんにちは 🌍\r\n" +
		"data: " + padding + "\r\n" +
		"\r\n" +
		"data: after-crlf-é\n\n"

	want := []Event{
		{
			Type: "café-日本語-🚀",
			Data: []byte("こんにちは 🌍\n" + padding + "\n"),
		},
		{
			Type: "",
			Data: []byte("after-crlf-é\n"),
		},
	}

	t.Run("1-byte reads", func(t *testing.T) {
		r := NewReader(&chunkedReader{data: []byte(raw), sizes: []int{1}})
		got, err := collectEvents(r)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("1-byte fragmented mismatch")
		}
	})

	t.Run("split every CRLF and multi-byte UTF-8 rune", func(t *testing.T) {
		// Construct explicit chunk sizes that split right after every '\r' and inside every multi-byte UTF-8 byte sequence.
		var sizes []int
		rawBytes := []byte(raw)
		for i := 0; i < len(rawBytes); {
			b := rawBytes[i]
			switch {
			case b == '\r':
				sizes = append(sizes, 1) // split right between '\r' and '\n'
				i++
			case b >= 0xC0:
				sizes = append(sizes, 1) // split inside multi-byte UTF-8 lead/continuation bytes
				i++
			default:
				// Group contiguous ASCII (excluding '\r') up to next special byte.
				j := i + 1
				for j < len(rawBytes) && rawBytes[j] != '\r' && rawBytes[j] < 0x80 {
					j++
				}
				sizes = append(sizes, j-i)
				i = j
			}
		}
		r := NewReader(&chunkedReader{data: rawBytes, sizes: sizes})
		got, err := collectEvents(r)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("split CRLF / UTF-8 mismatch")
		}
	})
}

func TestReaderLargeLine(t *testing.T) {
	// ~1 MiB single data line (exceeds bufio.Scanner's 64 KiB default token limit).
	largePayload := strings.Repeat("0123456789abcdef", 64*1024) // 1 MiB
	raw := "event: large\r\ndata: " + largePayload + "\r\n\r\ndata: tail\n\n"

	r := NewReader(strings.NewReader(raw))
	got, err := collectEvents(r)
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d events, want 2", len(got))
	}
	if got[0].Type != "large" || string(got[0].Data) != largePayload+"\n" {
		t.Fatalf("large event mismatch: type=%q len=%d", got[0].Type, len(got[0].Data))
	}
	if got[1].Type != "" || string(got[1].Data) != "tail\n" {
		t.Fatalf("tail event mismatch: %#v", got[1])
	}
}

func TestReaderEOFAndIncompleteEvents(t *testing.T) {
	t.Run("nil reader", func(t *testing.T) {
		r := NewReader(nil)
		if r.Next() || r.Err() != nil {
			t.Fatalf("expected clean false/nil for nil reader, got err=%v", r.Err())
		}
	})

	t.Run("clean EOF on empty and comment-only streams", func(t *testing.T) {
		for _, raw := range []string{"", "\n\n", ": ping\n\n", "\r\n: keep-alive\r\n\r\n"} {
			r := NewReader(strings.NewReader(raw))
			got, err := collectEvents(r)
			if err != nil || len(got) != 0 {
				t.Fatalf("raw=%q got=%#v err=%v", raw, got, err)
			}
			// Subsequent Next() calls remain false with nil Err().
			if r.Next() || r.Err() != nil {
				t.Fatalf("subsequent Next() should stay false/nil")
			}
		}
	})

	t.Run("undispatched event at EOF dropped", func(t *testing.T) {
		raw := "event: ok\ndata: first\n\nevent: dropped\ndata: incomplete\n"
		got, err := collectEvents(NewReader(strings.NewReader(raw)))
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		want := []Event{{Type: "ok", Data: []byte("first\n")}}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %#v, want %#v", got, want)
		}
	})

	t.Run("mid-line EOF dropped including >4KiB partial line", func(t *testing.T) {
		longPartial := strings.Repeat("x", 8192)
		for _, raw := range []string{
			"data: partial_without_newline",
			"data: first\n\ndata: partial_second",
			"data: first\n\ndata: " + longPartial,
		} {
			got, err := collectEvents(NewReader(strings.NewReader(raw)))
			if err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
			if strings.HasPrefix(raw, "data: first\n\n") {
				want := []Event{{Type: "", Data: []byte("first\n")}}
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("got %#v, want %#v", got, want)
				}
			} else if len(got) != 0 {
				t.Fatalf("expected 0 events, got %#v", got)
			}
		}
	})
}

func TestReaderReadError(t *testing.T) {
	boom := errors.New("socket reset")

	t.Run("error after dispatched event", func(t *testing.T) {
		r := NewReader(&errAfterReader{
			data: []byte("event: first\ndata: ok\n\ndata: partial"),
			err:  boom,
		})
		if !r.Next() {
			t.Fatalf("expected first event, err=%v", r.Err())
		}
		if r.Event().Type != "first" || string(r.Event().Data) != "ok\n" {
			t.Fatalf("unexpected first event: %#v", r.Event())
		}
		if r.Next() {
			t.Fatalf("expected false on read error, got %#v", r.Event())
		}
		if !errors.Is(r.Err(), boom) {
			t.Fatalf("Err() = %v, want %v", r.Err(), boom)
		}
		// Repeated Next() calls preserve Err() without reading again.
		if r.Next() || !errors.Is(r.Err(), boom) {
			t.Fatalf("Err() after retry = %v, want %v", r.Err(), boom)
		}
	})

	t.Run("error mid large line", func(t *testing.T) {
		r := NewReader(&errAfterReader{
			data: []byte("data: " + strings.Repeat("a", 10000)),
			err:  boom,
		})
		if r.Next() {
			t.Fatalf("unexpected event on error")
		}
		if !errors.Is(r.Err(), boom) {
			t.Fatalf("Err() = %v, want %v", r.Err(), boom)
		}
	})
}

func TestReaderReturnsFreshDataCopyPerEvent(t *testing.T) {
	raw := "data: alpha\n\ndata: beta\n\n"
	r := NewReader(strings.NewReader(raw))

	if !r.Next() {
		t.Fatal("missing first event")
	}
	first := r.Event().Data
	firstCopy := bytes.Clone(first)
	// Mutate caller's slice before advancing.
	first[0] = 'Z'

	if !r.Next() {
		t.Fatal("missing second event")
	}
	second := r.Event().Data
	if string(second) != "beta\n" {
		t.Fatalf("second event corrupted: %q", second)
	}
	if first[0] != 'Z' || string(first[1:]) != string(firstCopy[1:]) {
		t.Fatalf("first slice was overwritten by second Next(): %q", first)
	}
}
