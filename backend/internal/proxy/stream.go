package proxy

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
)

// Bound a single SSE frame separately from retained content. Exceeding either
// budget never terminates the client stream. Later frames can still report usage.
const (
	maxEventBytes   = 4 << 20
	maxCaptureBytes = 4 << 20
)

type streamReader struct {
	body     io.ReadCloser
	capture  *streamCapture
	log      requestLog
	finished bool
}

func (s *streamReader) Read(p []byte) (int, error) {
	if s.finished {
		return 0, io.EOF
	}
	n, err := s.body.Read(p)
	s.capture.decoder.feed(p[:n])
	if err != nil {
		if !errors.Is(err, io.EOF) {
			s.capture.fail("upstream stream read failed")
		}
		s.finished = true
	}
	return n, err
}

// The caller always closes the stream. Do the database work here so even a
// final Read returning (n, io.EOF) delivers the last bytes before logging.
func (s *streamReader) Close() error {
	if s.capture == nil {
		return nil
	}
	err := s.body.Close()
	if !s.finished {
		s.capture.fail("stream closed before EOF")
	} else if err != nil {
		s.capture.fail("upstream stream close failed")
	}
	s.finished = true
	result, problem := s.capture.finish()
	s.capture = nil
	s.log.write(http.StatusOK, nil, result, problem)
	return err
}

// Decode incrementally across arbitrary TCP boundaries, including broken CRLFs.
// A frame is dispatched on a blank line. Oversize frames are discarded up to
// the next boundary without accumulating the remainder in memory.
type sseDecoder struct {
	line, data                 []byte
	name                       string
	skipLF, dropping, nonempty bool
	err                        string
	emit                       func(string, []byte)
}

func (d *sseDecoder) feed(chunk []byte) {
	for len(chunk) > 0 {
		if d.skipLF {
			d.skipLF = false
			if chunk[0] == '\n' {
				chunk = chunk[1:]
				continue
			}
		}
		i := bytes.IndexAny(chunk, "\r\n")
		end := i
		if end < 0 {
			end = len(chunk)
		}
		d.nonempty = d.nonempty || end > 0
		if len(d.line)+end+len(d.data)+len(d.name) > maxEventBytes {
			d.dropping = true
			d.err = "SSE event exceeds capture limit"
			d.line, d.data, d.name = nil, nil, ""
		}
		if !d.dropping {
			d.line = append(d.line, chunk[:end]...)
		}
		if i < 0 {
			return
		}
		d.skipLF = chunk[i] == '\r'
		chunk = chunk[i+1:]
		d.endLine()
	}
}

func (d *sseDecoder) endLine() {
	if !d.nonempty {
		if !d.dropping && len(d.data) > 0 {
			d.emit(d.name, bytes.TrimSpace(d.data))
		}
		d.data, d.name, d.dropping = d.data[:0], "", false
	} else if !d.dropping {
		field, value, _ := bytes.Cut(d.line, []byte(":"))
		value = bytes.TrimPrefix(value, []byte(" "))
		switch string(field) {
		case "event":
			d.name = string(value)
		case "data":
			if len(d.data) > 0 {
				d.data = append(d.data, '\n')
			}
			d.data = append(d.data, value...)
		}
	}
	d.line, d.nonempty = d.line[:0], false
}

func (d *sseDecoder) finish() {
	if d.nonempty {
		d.endLine()
	}
	d.endLine()
}

type streamCapture struct {
	decoder           sseDecoder
	protocol          string
	problem           string
	terminal, started bool
	truncated         bool
	remaining         int
	usage             object
	providerError     any

	chat      chatCapture
	responses responsesCapture
	anthropic anthropicCapture
}

func newCapture(protocol string) *streamCapture {
	c := &streamCapture{protocol: protocol, remaining: maxCaptureBytes}
	c.decoder.emit = c.event
	return c
}

func (c *streamCapture) fail(message string) {
	if c.problem == "" {
		c.problem = message
	}
}

func (c *streamCapture) reserve(n int) bool {
	if n > c.remaining {
		c.truncated = true
		return false
	}
	c.remaining -= n
	return true
}

func (c *streamCapture) append(b *strings.Builder, v any) {
	if text, ok := v.(string); ok && c.reserve(len(text)) {
		b.WriteString(text)
	}
}

func (c *streamCapture) event(name string, data []byte) {
	if bytes.Equal(data, []byte("[DONE]")) {
		if c.protocol == "openai" {
			c.terminal = true
		}
		return
	}
	var ev object
	if err := json.Unmarshal(data, &ev); err != nil || ev == nil {
		c.fail("invalid SSE JSON")
		return
	}
	if name == "" || name == "message" {
		name, _ = ev["type"].(string)
	}
	if usage, ok := ev["usage"].(object); ok && c.protocol != "anthropic" {
		c.usage = usage
	}
	if name == "error" || ev["error"] != nil || ev["type"] == "error" {
		c.fail("upstream stream error")
		c.providerError = ev["error"]
		if c.protocol == "anthropic" {
			envelope, _ := normalizeAnthropicError(ev, http.StatusOK)
			c.providerError = envelope["error"]
		}
		if c.providerError == nil {
			c.providerError = ev
		}
		return
	}
	switch c.protocol {
	case "anthropic":
		c.anthropic.event(c, name, ev, len(data))
	case "responses":
		c.responses.event(c, name, ev, len(data))
	default:
		c.chat.event(c, ev)
	}
}

func (c *streamCapture) finish() (object, string) {
	c.decoder.finish()
	c.fail(c.decoder.err)
	if !c.terminal || (c.protocol == "anthropic" && !c.started) {
		c.fail("incomplete " + c.protocol + " stream")
	}
	var out object
	switch c.protocol {
	case "anthropic":
		out = c.anthropic.result()
	case "responses":
		out = c.responses.result()
	default:
		out = c.chat.result()
	}
	if c.usage != nil {
		out["usage"] = c.usage
	}
	if c.providerError != nil {
		out["error"] = c.providerError
	}
	if c.truncated || c.decoder.err != "" {
		out["log_truncated"] = true
	}
	return out, c.problem
}

func indexes[T any](items map[int]T) []int {
	return slices.Sorted(maps.Keys(items))
}

func number(v any) int {
	n, _ := v.(float64)
	return int(n)
}

func text(v any) string {
	s, _ := v.(string)
	return s
}
