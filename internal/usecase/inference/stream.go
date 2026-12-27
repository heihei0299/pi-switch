package inference

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"

	"github.com/heihei0299/pi-switch/internal/domain/protocol"
	"github.com/heihei0299/pi-switch/internal/domain/provider"
	"github.com/heihei0299/pi-switch/internal/domain/usage"
)

// StreamInput describes the upstream body and conversion plan for one SSE relay.
type StreamInput struct {
	UpstreamStatus   int
	Body             io.ReadCloser
	UpstreamFormat   protocol.Format
	DownstreamFormat protocol.Format
	Converter        protocol.StreamEventConverter
	ModelEntry       *provider.ModelEntry
}

// StreamFacts are the status and usage facts to persist after a relay.
type StreamFacts struct {
	Success bool
	Status  int
	Error   string
	Usage   *usage.UsageSummary
	Cost    *float64
}

// RelayStream relays the SSE body and returns request facts.
func RelayStream(ctx context.Context, input StreamInput, sink StreamSink) StreamFacts {
	defer input.Body.Close()
	if input.Converter == nil {
		return relayPassthrough(ctx, input, sink)
	}
	return relayConverted(ctx, input, sink)
}

func relayPassthrough(ctx context.Context, input StreamInput, sink StreamSink) StreamFacts {
	parser := usage.NewSseUsageParser()
	flusher := sink
	buf := make([]byte, 4096)
	var frames bytes.Buffer
	terminalSeen := false
	logicalFailure := false
	var readErr error
	var frameErr error
	clientCanceled := false
	for {
		n, err := input.Body.Read(buf)
		if n > 0 {
			if ctx.Err() != nil {
				readErr = ctx.Err()
				clientCanceled = true
				_ = input.Body.Close()
				break
			}
			chunk := buf[:n]
			if !consumeSSEFrameSlices(&frames, chunk, func(frame []byte, singleLine bool) {
				data := parseSSEFrameData(frame, singleLine, parser)
				if len(data) == 0 {
					return
				}
				terminal, failed := classifySSEDataBytes(data, input.UpstreamFormat)
				if terminal {
					terminalSeen = true
				}
				if failed {
					logicalFailure = true
				}
			}) {
				frameErr = errSSEFrameTooLarge
			}
			if _, writeErr := sink.Write(chunk); writeErr != nil {
				readErr = writeErr
				clientCanceled = true
				_ = input.Body.Close()
				break
			}
			if flusher != nil {
				flusher.Flush()
			}
			if frameErr != nil {
				_ = input.Body.Close()
				break
			}
		}
		if clientCanceled {
			break
		}
		if err != nil {
			readErr = err
			break
		}
	}
	clientCanceled = clientCanceled || ctx.Err() != nil
	usageSum := parser.Finish()
	streamFailed := clientCanceled || frameErr != nil || logicalFailure || (readErr != nil && !errors.Is(readErr, io.EOF))
	errorMessage := ""
	if frameErr != nil {
		errorMessage = frameErr.Error()
	} else if readErr != nil && !errors.Is(readErr, io.EOF) {
		errorMessage = readErr.Error()
	} else if logicalFailure {
		errorMessage = "upstream stream failed"
	} else if !terminalSeen {
		streamFailed = true
		errorMessage = "upstream stream ended without terminal event"
	}
	status := input.UpstreamStatus
	if streamFailed {
		status = 502
	}
	if clientCanceled {
		status = 499
		if ctx.Err() != nil {
			errorMessage = ctx.Err().Error()
		}
	}
	return StreamFacts{Success: !streamFailed, Status: status, Error: errorMessage, Usage: usageSum, Cost: usage.CalcUsageCost(input.ModelEntry, usageSum)}
}

func relayConverted(ctx context.Context, input StreamInput, sink StreamSink) StreamFacts {
	parser := usage.NewSseUsageParser()
	flusher := sink
	streamFailed := false
	clientCanceled := false
	var streamErr error
	terminalSeen := false
	write := func(line []byte) {
		if clientCanceled {
			return
		}
		if err := ctx.Err(); err != nil {
			streamFailed, clientCanceled, streamErr = true, true, err
			return
		}
		if _, err := sink.Write(line); err != nil {
			streamFailed, clientCanceled, streamErr = true, true, err
			_ = input.Body.Close()
			return
		}
		if flusher != nil {
			flusher.Flush()
		}
	}
	var line bytes.Buffer
	encoder := json.NewEncoder(&line)
	emitValue := func(typ string, value interface{}, failure bool) {
		if failure {
			streamFailed = true
		}
		line.Reset()
		if input.DownstreamFormat == protocol.FormatOpenAIResponses {
			line.WriteString("event: ")
			line.WriteString(typ)
			line.WriteString("\ndata: ")
		} else {
			line.WriteString("data: ")
		}
		if err := encoder.Encode(value); err != nil {
			streamFailed = true
			streamErr = err
			return
		}
		line.WriteByte('\n')
		write(line.Bytes())
	}
	emit := func(event map[string]interface{}) {
		_, hasError := event["error"]
		typ, _ := event["type"].(string)
		emitValue(typ, event, hasError || typ == "response.failed")
	}
	emitTyped := func(event protocol.TypedStreamEvent) {
		emitValue(event.Type, event.Value, event.Failure)
	}
	typedEmitter, _ := input.Converter.(protocol.TypedStreamEventEmitter)
	typedConverter, _ := input.Converter.(protocol.TypedStreamEventConverter)
	var frames bytes.Buffer
	buf := make([]byte, 4096)
	for {
		n, err := input.Body.Read(buf)
		if n > 0 {
			chunk := buf[:n]
			framesOK := consumeSSEFrameSlices(&frames, chunk, func(frame []byte, singleLine bool) {
				data := parseSSEFrameData(frame, singleLine, parser)
				if clientCanceled || len(data) == 0 {
					return
				}
				if bytes.Equal(data, []byte("[DONE]")) {
					if input.UpstreamFormat == protocol.FormatOpenAIChat {
						terminalSeen = true
					}
					return
				}
				if typedEmitter != nil {
					terminal, convErr := typedEmitter.PushTypedEventTo(data, emitTyped)
					if terminal {
						terminalSeen = true
					}
					if convErr != nil {
						streamFailed = true
						streamErr = convErr
					}
					return
				}
				if typedConverter != nil {
					events, terminal, convErr := typedConverter.PushTypedEvent(data)
					if terminal {
						terminalSeen = true
					}
					if convErr != nil {
						streamFailed = true
						streamErr = convErr
						return
					}
					for _, event := range events {
						if clientCanceled {
							break
						}
						emitTyped(event)
					}
					return
				}
				var event map[string]interface{}
				if json.Unmarshal(data, &event) != nil {
					return
				}
				if isTerminalEvent(event, input.UpstreamFormat) {
					terminalSeen = true
				}
				events, err := input.Converter.PushEvent(event)
				if err != nil {
					streamFailed = true
					streamErr = err
					return
				}
				for _, event := range events {
					if clientCanceled {
						break
					}
					emit(event)
				}
			})
			if !framesOK {
				streamFailed = true
				streamErr = errSSEFrameTooLarge
				_ = input.Body.Close()
				break
			}
			if clientCanceled {
				break
			}
		}
		if err != nil {
			if !errors.Is(err, io.EOF) {
				streamFailed = true
				streamErr = err
			}
			break
		}
	}
	if ctx.Err() != nil {
		streamFailed, clientCanceled, streamErr = true, true, ctx.Err()
	}
	if !streamFailed && !terminalSeen {
		streamFailed = true
		streamErr = errors.New("upstream stream ended without terminal event")
	}
	if !streamFailed {
		if typedEmitter != nil {
			typedEmitter.FinishTypedTo(emitTyped)
		} else if typedConverter != nil {
			for _, event := range typedConverter.FinishTyped() {
				if clientCanceled {
					break
				}
				emitTyped(event)
			}
		} else {
			for _, event := range input.Converter.Finish() {
				if clientCanceled {
					break
				}
				emit(event)
			}
		}
		if input.DownstreamFormat != protocol.FormatOpenAIResponses && !streamFailed {
			write([]byte("data: [DONE]\n\n"))
		}
	}
	usageSum := parser.Finish()
	if usageSum == nil {
		if raw, ok := input.Converter.UsagePayload().(map[string]interface{}); ok {
			usageSum = usage.ExtractUsage(map[string]interface{}{"usage": raw})
		}
	}
	status := input.UpstreamStatus
	errorMessage := ""
	if streamFailed {
		status = 502
		if streamErr != nil {
			errorMessage = streamErr.Error()
		} else {
			errorMessage = "upstream stream failed"
		}
	}
	if clientCanceled {
		status = 499
	}
	return StreamFacts{Success: !streamFailed, Status: status, Error: errorMessage, Usage: usageSum, Cost: usage.CalcUsageCost(input.ModelEntry, usageSum)}
}

func extractData(frame []byte) string {
	data := extractDataBytes(frame)
	if len(data) == 0 {
		return ""
	}
	return string(data)
}

// extractDataBytes returns the first non-empty data field without copying it
// out of the frame; callers consume it before the next frame is scanned.
func extractDataBytes(frame []byte) []byte {
	for len(frame) > 0 {
		line := frame
		if end := bytes.IndexByte(frame, '\n'); end >= 0 {
			line = frame[:end]
			frame = frame[end+1:]
		} else {
			frame = nil
		}
		line = bytes.TrimSuffix(line, []byte("\r"))
		if bytes.HasPrefix(line, []byte("data:")) {
			if data := bytes.TrimSpace(line[len("data:"):]); len(data) > 0 {
				return data
			}
		}
	}
	return nil
}

// shortcut: frames over 1 MiB are rejected; raise this only if a provider requires larger SSE events.
const maxSSEFrameBytes = 1 << 20

var errSSEFrameTooLarge = errors.New("upstream SSE frame exceeds 1 MiB")

func consumeSSEFrames(buf *bytes.Buffer, chunk []byte, onData func(string)) bool {
	return consumeSSEFrameBytes(buf, chunk, func(data []byte) {
		onData(string(data))
	})
}

// consumeSSEFrameBytes scans chunks for complete SSE frames without a
// per-byte append and passes the data field without converting it to a string.
func consumeSSEFrameBytes(buf *bytes.Buffer, chunk []byte, onData func([]byte)) bool {
	return consumeSSEFrameSlices(buf, chunk, func(frame []byte, _ bool) {
		onData(extractDataBytes(frame))
	})
}

// parseSSEFrameData feeds every data field of a frame to the usage parser and
// returns the first one for event classification or conversion.
func parseSSEFrameData(frame []byte, singleLine bool, parser *usage.SseUsageParser) (first []byte) {
	if singleLine {
		if data := sseDataLine(frame); len(data) > 0 {
			parser.HandleData(data)
			return data
		}
		return nil
	}
	for len(frame) > 0 {
		line := frame
		if end := bytes.IndexByte(frame, '\n'); end >= 0 {
			line = frame[:end]
			frame = frame[end+1:]
		} else {
			frame = nil
		}
		if len(line) > 0 && line[len(line)-1] == '\r' {
			line = line[:len(line)-1]
		}
		data := sseDataLine(line)
		if len(data) == 0 {
			continue
		}
		parser.HandleData(data)
		if first == nil {
			first = data
		}
	}
	return first
}

func sseDataLine(line []byte) []byte {
	if len(line) < len("data:") || line[0] != 'd' || line[1] != 'a' || line[2] != 't' || line[3] != 'a' || line[4] != ':' {
		return nil
	}
	return trimSSESpace(line[len("data:"):])
}

// trimSSESpace keeps the Unicode trimming behavior of bytes.TrimSpace while
// avoiding its general UTF-8 walk for the ASCII whitespace used by SSE.
func trimSSESpace(data []byte) []byte {
	start := 0
	for start < len(data) && isASCIIWhitespace(data[start]) {
		start++
	}
	end := len(data)
	for end > start && isASCIIWhitespace(data[end-1]) {
		end--
	}
	data = data[start:end]
	if len(data) > 0 && (data[0] >= 0x80 || data[len(data)-1] >= 0x80) {
		return bytes.TrimSpace(data)
	}
	return data
}

func isASCIIWhitespace(b byte) bool {
	switch b {
	case ' ', '\t', '\n', '\v', '\f', '\r':
		return true
	}
	return false
}

// consumeSSEFrameSlices scans chunks for complete SSE frames without a per-byte
// append and passes each frame without copying or string conversion.
func consumeSSEFrameSlices(buf *bytes.Buffer, chunk []byte, onFrame func([]byte, bool)) bool {
	for len(chunk) > 0 {
		if buf.Len() == 0 {
			if frameEnd, next, singleLine, ok := findSSEFrameEnd(chunk); ok {
				if next > maxSSEFrameBytes {
					return false
				}
				onFrame(chunk[:frameEnd], singleLine)
				chunk = chunk[next:]
				continue
			}
			if len(chunk) > maxSSEFrameBytes {
				return false
			}
			_, _ = buf.Write(chunk)
			return true
		}
		if buf.Len() >= maxSSEFrameBytes {
			return false
		}
		room := maxSSEFrameBytes - buf.Len()
		n := min(len(chunk), room)
		_, _ = buf.Write(chunk[:n])
		chunk = chunk[n:]
		raw := buf.Bytes()
		consumed := 0
		for {
			frameEnd, next, singleLine, ok := findSSEFrameEnd(raw[consumed:])
			if !ok {
				break
			}
			onFrame(raw[consumed:consumed+frameEnd], singleLine)
			consumed += next
		}
		if consumed > 0 {
			buf.Next(consumed)
		}
	}
	return true
}

// findSSEFrameEnd returns the frame end and the position after the earliest
// SSE separator. A newline lookup checks the adjacent separator bytes in one
// pass, avoiding a second scan for the next line break.
func findSSEFrameEnd(data []byte) (frameEnd, next int, singleLine, ok bool) {
	pos := 0
	for pos < len(data) {
		index := bytes.IndexByte(data[pos:], '\n')
		if index < 0 {
			return 0, 0, false, false
		}
		end := pos + index
		// A CRLFCRLF separator may start immediately before this newline.
		if end >= 1 && data[end-1] == '\r' && end+2 < len(data) && data[end+1] == '\r' && data[end+2] == '\n' {
			return end - 1, end + 3, pos == 0, true
		}
		if end+1 < len(data) && data[end+1] == '\n' {
			return end, end + 2, pos == 0, true
		}
		// Or it may start immediately after this newline.
		if end+4 < len(data) && data[end+1] == '\r' && data[end+2] == '\n' && data[end+3] == '\r' && data[end+4] == '\n' {
			return end + 1, end + 5, false, true
		}
		pos = end + 1
	}
	return 0, 0, false, false
}

func isSSEDone(data []byte) bool {
	return len(data) == 6 && data[0] == '[' && data[1] == 'D' && data[2] == 'O' && data[3] == 'N' && data[4] == 'E' && data[5] == ']'
}

// classifySSEData returns the terminal and failure signals of one SSE data
// payload with a single JSON decode. Payloads that cannot name the relevant
// members are rejected before decoding, so keepalives and ordinary deltas
// cost no allocations.
func classifySSEData(data string, format protocol.Format) (terminal, failed bool) {
	return classifySSEDataBytes([]byte(data), format)
}

func classifySSEDataBytes(data []byte, format protocol.Format) (terminal, failed bool) {
	if len(data) == 0 {
		return false, false
	}
	if isSSEDone(data) {
		return format == protocol.FormatOpenAIChat, false
	}
	switch format {
	case protocol.FormatOpenAIResponses, protocol.FormatAnthropic:
		if !bytes.Contains(data, []byte(`"type"`)) && bytes.IndexByte(data, '\\') < 0 {
			return false, false
		}
	default:
		if !bytes.Contains(data, []byte(`"error"`)) && bytes.IndexByte(data, '\\') < 0 {
			return false, false
		}
	}
	var event map[string]json.RawMessage
	if json.Unmarshal(data, &event) != nil {
		return false, false
	}
	if format == protocol.FormatOpenAIResponses {
		var typ string
		if raw, ok := event["type"]; ok {
			_ = json.Unmarshal(raw, &typ)
		}
		switch typ {
		case "response.completed", "response.incomplete":
			return true, false
		case "response.failed":
			return true, true
		}
		return false, false
	}
	if format == protocol.FormatAnthropic {
		var typ string
		if raw, ok := event["type"]; ok {
			_ = json.Unmarshal(raw, &typ)
		}
		return typ == "message_stop", typ == "error"
	}
	_, failed = event["error"]
	return false, failed
}

func isTerminalEvent(event map[string]interface{}, format protocol.Format) bool {
	typ, _ := event["type"].(string)
	switch format {
	case protocol.FormatOpenAIResponses:
		return typ == "response.completed" || typ == "response.incomplete" || typ == "response.failed"
	case protocol.FormatAnthropic:
		return typ == "message_stop"
	default:
		return false
	}
}

func isSSEFailure(data string, format protocol.Format) bool {
	_, failed := classifySSEData(data, format)
	return failed
}

func isSSETerminal(data string, format protocol.Format) bool {
	terminal, _ := classifySSEData(data, format)
	return terminal
}
