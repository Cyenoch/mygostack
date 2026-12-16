package ai

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"iter"
	"strconv"
	"time"
)

// SSEFrame holds one parsed WHATWG Server-Sent Event frame.
// Note that Data aliases the reader's reusable buffer and is valid only until
// the iterator advances to the next frame.
type SSEFrame struct {
	Event string
	ID    string
	HasID bool
	Retry time.Duration // -1 when omitted on this frame
	Data  []byte
}

// ReadSSE parses WHATWG Server-Sent Event frames from r without any 64 KiB line limit.
// Comment lines starting with ':' are skipped, multi-line "data:" fields are joined with '\n',
// "data: [DONE]" terminates the stream cleanly, and an unterminated line or undispatched frame
// at EOF yields [ErrStreamTruncated] (unless ctx was canceled).
func ReadSSE(ctx context.Context, r io.Reader) iter.Seq2[SSEFrame, error] {
	return func(yield func(SSEFrame, error) bool) {
		if ctx == nil {
			ctx = context.Background()
		}
		if err := ctx.Err(); err != nil {
			yield(SSEFrame{}, err)
			return
		}
		br := bufio.NewReaderSize(r, 4096)
		var (
			lineScratch []byte
			dataBuf     []byte
			eventType   string
			frameID     string
			hasID       bool
			hasData     bool
			hasField    bool
			retryDur    = time.Duration(-1)
		)

		resetFrame := func() {
			dataBuf = dataBuf[:0]
			eventType = ""
			frameID = ""
			hasID = false
			hasData = false
			hasField = false
			retryDur = -1
		}

		for {
			if err := ctx.Err(); err != nil {
				yield(SSEFrame{}, err)
				return
			}
			line, eof, err := readArbitraryLine(br, &lineScratch)
			if err != nil {
				if cErr := ctx.Err(); cErr != nil {
					yield(SSEFrame{}, cErr)
					return
				}
				yield(SSEFrame{}, err)
				return
			}
			if eof {
				if len(line) > 0 || hasData || hasField {
					if cErr := ctx.Err(); cErr != nil {
						yield(SSEFrame{}, cErr)
						return
					}
					yield(SSEFrame{}, ErrStreamTruncated)
				}
				return
			}

			// Blank line dispatches the accumulated SSE event block.
			if len(line) == 0 {
				if !hasData {
					resetFrame()
					continue
				}
				if bytes.Equal(dataBuf, []byte("[DONE]")) {
					return
				}
				frame := SSEFrame{
					Event: eventType,
					ID:    frameID,
					HasID: hasID,
					Retry: retryDur,
					Data:  dataBuf,
				}
				if !yield(frame, nil) {
					return
				}
				resetFrame()
				continue
			}

			// Comment lines start with ':' (proxy/CDN keepalives).
			if line[0] == ':' {
				continue
			}

			field, val, hasColon := bytes.Cut(line, []byte(":"))
			if hasColon && len(val) > 0 && val[0] == ' ' {
				val = val[1:]
			}

			switch string(field) {
			case "data":
				if !hasData && bytes.Equal(val, []byte("[DONE]")) {
					return
				}
				if hasData {
					dataBuf = append(dataBuf, '\n')
				}
				dataBuf = append(dataBuf, val...)
				hasData = true
				hasField = true
			case "event":
				eventType = string(val)
				hasField = true
			case "id":
				if bytes.IndexByte(val, 0) < 0 {
					frameID = string(val)
					hasID = true
				}
				hasField = true
			case "retry":
				if ms, ok := parseASCIIDigits(val); ok {
					retryDur = time.Duration(ms) * time.Millisecond
				}
				hasField = true
			}
		}
	}
}

// ReadNDJSON parses newline-delimited JSON records from r without any 64 KiB line limit.
// Blank whitespace-only lines between records are ignored. Note that yielded byte slices
// alias an internal buffer and are valid only until the next iteration.
// An unterminated non-blank trailing line at EOF yields [ErrStreamTruncated] unless ctx was canceled.
func ReadNDJSON(ctx context.Context, r io.Reader) iter.Seq2[[]byte, error] {
	return func(yield func([]byte, error) bool) {
		if ctx == nil {
			ctx = context.Background()
		}
		if err := ctx.Err(); err != nil {
			yield(nil, err)
			return
		}
		br := bufio.NewReaderSize(r, 4096)
		var lineScratch []byte
		for {
			if err := ctx.Err(); err != nil {
				yield(nil, err)
				return
			}
			line, eof, err := readArbitraryLine(br, &lineScratch)
			if err != nil {
				if cErr := ctx.Err(); cErr != nil {
					yield(nil, cErr)
					return
				}
				yield(nil, err)
				return
			}
			trimmed := bytes.TrimSpace(line)
			if eof {
				if len(trimmed) > 0 {
					if cErr := ctx.Err(); cErr != nil {
						yield(nil, cErr)
						return
					}
					yield(nil, ErrStreamTruncated)
				}
				return
			}
			if len(trimmed) == 0 {
				continue
			}
			if !yield(trimmed, nil) {
				return
			}
		}
	}
}

// DecodeJSONEvent decodes a canonical JSON wire payload into an [Event].
func DecodeJSONEvent(payload []byte) (Event, error) {
	var ev Event
	if err := json.Unmarshal(payload, &ev); err != nil {
		return Event{}, err
	}
	if ev.Kind == 0 {
		return Event{}, errors.New("ai: missing event kind")
	}
	return ev, nil
}

// DecodeSSEEvents maps [ReadSSE] frames containing canonical JSON payloads into [Event] values.
func DecodeSSEEvents(frames iter.Seq2[SSEFrame, error]) iter.Seq2[Event, error] {
	return func(yield func(Event, error) bool) {
		for frame, err := range frames {
			if err != nil {
				yield(Event{}, err)
				return
			}
			ev, decErr := DecodeJSONEvent(frame.Data)
			if decErr != nil {
				yield(Event{}, decErr)
				return
			}
			if frame.HasID && ev.EventID == "" {
				ev.EventID = frame.ID
			}
			if !yield(ev, nil) {
				return
			}
		}
	}
}

func parseEventKindString(s string) (EventKind, bool) {
	switch s {
	case "run_start":
		return EventRunStart, true
	case "reasoning_delta":
		return EventReasoningDelta, true
	case "reasoning_done":
		return EventReasoningDone, true
	case "text_start":
		return EventTextStart, true
	case "text_delta":
		return EventTextDelta, true
	case "text_done":
		return EventTextDone, true
	case "tool_call_start":
		return EventToolCallStart, true
	case "tool_call_delta":
		return EventToolCallDelta, true
	case "tool_call_done":
		return EventToolCallDone, true
	case "tool_result":
		return EventToolResult, true
	case "data":
		return EventData, true
	case "source":
		return EventSource, true
	case "attachment":
		return EventAttachment, true
	case "usage":
		return EventUsage, true
	case "run_finish":
		return EventRunFinish, true
	default:
		return 0, false
	}
}

func parseFinishReasonString(s string) FinishReason {
	switch s {
	case "", "stop":
		return FinishStop
	case "tool_calls":
		return FinishToolCalls
	case "length":
		return FinishLength
	case "content_filter":
		return FinishContentFilter
	case "interrupt":
		return FinishInterrupt
	default:
		return FinishStop
	}
}

// readArbitraryLine reads until '\n' without size limits, returning eof=true ONLY when
// io.EOF is reached before encountering '\n'. Trailing "\r\n" or "\n" is stripped.
func readArbitraryLine(br *bufio.Reader, scratch *[]byte) (line []byte, eof bool, err error) {
	frag, err := br.ReadSlice('\n')
	if err == nil {
		return trimCRLF(frag), false, nil
	}
	if errors.Is(err, io.EOF) {
		return frag, true, nil
	}
	if !errors.Is(err, bufio.ErrBufferFull) {
		return nil, false, err
	}

	buf := (*scratch)[:0]
	buf = append(buf, frag...)
	for {
		frag, err = br.ReadSlice('\n')
		buf = append(buf, frag...)
		if err == nil {
			*scratch = buf
			return trimCRLF(buf), false, nil
		}
		if errors.Is(err, io.EOF) {
			*scratch = buf
			return buf, true, nil
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			*scratch = buf
			return nil, false, err
		}
	}
}

func trimCRLF(b []byte) []byte {
	if n := len(b); n > 0 && b[n-1] == '\n' {
		b = b[:n-1]
	}
	if n := len(b); n > 0 && b[n-1] == '\r' {
		b = b[:n-1]
	}
	return b
}

func parseASCIIDigits(b []byte) (int64, bool) {
	if len(b) == 0 {
		return 0, false
	}
	for _, c := range b {
		if c < '0' || c > '9' {
			return 0, false
		}
	}
	v, err := strconv.ParseInt(string(b), 10, 64)
	return v, err == nil && v >= 0
}
