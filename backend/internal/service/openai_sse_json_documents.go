package service

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync/atomic"
)

const (
	maxOpenAIConcatenatedJSONDocuments = 16
	maxOpenAIConcatenatedJSONBytes     = 16 * 1024 * 1024
)

// splitOpenAIConcatenatedJSONDocuments recognizes the narrow corruption shape
// produced when multiple complete Responses events arrive in one transport
// message. Other malformed payloads are left untouched for normal error paths.
func splitOpenAIConcatenatedJSONDocuments(payload []byte) ([][]byte, bool) {
	payload = bytes.TrimSpace(payload)
	if len(payload) == 0 || len(payload) > maxOpenAIConcatenatedJSONBytes || json.Valid(payload) {
		return nil, false
	}

	decoder := json.NewDecoder(bytes.NewReader(payload))
	documents := make([][]byte, 0, 2)
	for {
		var raw json.RawMessage
		err := decoder.Decode(&raw)
		if err != nil {
			if err == io.EOF && len(documents) > 1 {
				return documents, true
			}
			return nil, false
		}
		raw = bytes.TrimSpace(raw)
		var envelope struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal(raw, &envelope); err != nil {
			return nil, false
		}
		eventType := strings.TrimSpace(envelope.Type)
		if eventType == "" || strings.ContainsAny(eventType, "\r\n") {
			return nil, false
		}
		if len(documents) == maxOpenAIConcatenatedJSONDocuments {
			return nil, false
		}
		documents = append(documents, raw)
	}
}

type openAISSEJSONDocumentScanner struct {
	scanner  *bufio.Scanner
	pending  []string
	current  string
	buffered []string
	inEvent  bool
}

// errOpenAIInvalidSSEData marks a frame whose data payload was truncated or
// otherwise malformed. The frame must be discarded before it reaches the
// downstream decoder; appending a later response.failed event cannot repair a
// malformed JSON data line that has already been sent.
var errOpenAIInvalidSSEData = errors.New("invalid OpenAI SSE data payload")

type openAISSELineScanner interface {
	Scan() bool
	Text() string
	Err() error
}

func openAISSEScannerHasOpenFrame(scanner openAISSELineScanner) bool {
	if scanner == nil {
		return false
	}
	if framed, ok := scanner.(interface{ HasOpenFrame() bool }); ok {
		return framed.HasOpenFrame()
	}
	return false
}

// validatedOpenAISSELineScanner keeps one complete SSE frame in memory before
// exposing its lines. This preserves the existing line-oriented callers while
// preventing a final partial data line from being written to the client.
type validatedOpenAISSELineScanner struct {
	source      openAISSELineScanner
	pending     []string
	current     string
	frame       []string
	deferredErr error
	frameOpen   atomic.Bool
}

func newValidatedOpenAISSELineScanner(source openAISSELineScanner) *validatedOpenAISSELineScanner {
	return &validatedOpenAISSELineScanner{source: source}
}

func (s *validatedOpenAISSELineScanner) Scan() bool {
	if s == nil {
		return false
	}
	for {
		if len(s.pending) > 0 {
			s.current = s.pending[0]
			s.pending = s.pending[1:]
			return true
		}
		if s.deferredErr != nil {
			return false
		}
		if s.source == nil {
			s.deferredErr = errors.New("nil OpenAI SSE scanner")
			return false
		}

		if s.source.Scan() {
			line := s.source.Text()
			s.frame = append(s.frame, line)
			if line != "" {
				s.frameOpen.Store(true)
				continue
			}
			s.frameOpen.Store(false)
			if err := validateOpenAISSEFrame(s.frame); err != nil {
				s.frame = nil
				s.deferredErr = err
				return false
			}
			s.pending = append(s.pending, s.frame...)
			s.frame = nil
			continue
		}

		// Scanner can return a final token without a trailing newline. Preserve a
		// complete JSON frame and synthesize its missing blank-line boundary so a
		// later failure event cannot merge into the same SSE event. Malformed data
		// is discarded before it reaches the downstream decoder.
		sourceErr := s.source.Err()
		// A transport limit rejects the entire unfinished event. Its buffered
		// prefix may be valid JSON, but it is not a complete upstream frame.
		if errors.Is(sourceErr, errSSETransportLimit) || errors.Is(sourceErr, bufio.ErrTooLong) || errors.Is(sourceErr, errOpenAIFirstOutputScannerLimit) {
			s.frame = nil
			s.frameOpen.Store(false)
			s.deferredErr = sourceErr
			return false
		}
		if len(s.frame) > 0 {
			if err := validateOpenAISSEFrame(s.frame); err != nil {
				s.frame = nil
				s.frameOpen.Store(false)
				if sourceErr != nil {
					s.deferredErr = fmt.Errorf("%w: %w", err, sourceErr)
				} else {
					s.deferredErr = err
				}
				return false
			}
			s.pending = append(s.pending, s.frame...)
			s.pending = append(s.pending, "")
			s.frame = nil
			s.frameOpen.Store(false)
			if sourceErr != nil {
				s.deferredErr = sourceErr
			}
			continue
		}
		s.deferredErr = sourceErr
		return false
	}
}

func (s *validatedOpenAISSELineScanner) Text() string {
	if s == nil {
		return ""
	}
	return s.current
}

func (s *validatedOpenAISSELineScanner) Err() error {
	if s == nil {
		return errors.New("nil OpenAI SSE scanner")
	}
	return s.deferredErr
}

func (s *validatedOpenAISSELineScanner) HasOpenFrame() bool {
	return s != nil && s.frameOpen.Load()
}

func validateOpenAISSEFrame(lines []string) error {
	if len(lines) == 0 {
		return nil
	}
	dataLines := make([]string, 0, 1)
	for _, line := range lines {
		if data, ok := extractOpenAISSEDataLine(line); ok {
			dataLines = append(dataLines, data)
		}
	}
	if len(dataLines) == 0 {
		return nil
	}
	data := strings.Join(dataLines, "\n")
	if strings.TrimSpace(data) == "[DONE]" || json.Valid([]byte(data)) {
		return nil
	}
	return errOpenAIInvalidSSEData
}

func newOpenAISSEJSONDocumentScanner(scanner *bufio.Scanner) *openAISSEJSONDocumentScanner {
	return &openAISSEJSONDocumentScanner{scanner: scanner}
}

// Some relays use an empty data field as a heartbeat. JSON clients try to
// decode it, even when the event is named "keepalive". Look ahead only for
// these prefixes because a blank line inside a multiline payload is legitimate.
// Pass through oversized prefixes and explicitly typed responses/errors.
func (s *openAISSEJSONDocumentScanner) nextLine() (string, bool) {
	if len(s.buffered) > 0 {
		line := s.buffered[0]
		s.buffered[0] = ""
		s.buffered = s.buffered[1:]
		return line, true
	}
	const maxPrefixBytes = 8 * 1024
	const maxPrefixLines = 16
	var prefix []string
	size := 0
	sawEmpty := false
	for s.scanner.Scan() {
		line := s.scanner.Text()
		if !s.inEvent {
			if line == "" && sawEmpty {
				prefix = prefix[:0]
				size, sawEmpty = 0, false
				continue
			}
			if len(prefix) < maxPrefixLines && size+len(line) <= maxPrefixBytes {
				data, isData := extractOpenAISSEDataLine(line)
				empty := (isData && data == "") || line == "data"
				event, _ := extractOpenAISSEEventLine(line)
				if empty || event == "keepalive" || event == "ping" || event == "message" ||
					(len(prefix) > 0 && strings.HasPrefix(line, ":")) ||
					strings.HasPrefix(line, "id:") || strings.HasPrefix(line, "retry:") {
					sawEmpty = sawEmpty || empty
					size += len(line)
					prefix = append(prefix, line)
					continue
				}
			}
		}
		s.inEvent = line != "" && (s.inEvent || !strings.HasPrefix(line, ":"))
		if len(prefix) == 0 {
			return line, true
		}
		s.buffered = append(prefix[1:], line)
		return prefix[0], true
	}
	if len(prefix) > 0 && !sawEmpty {
		s.buffered = prefix[1:]
		return prefix[0], true
	}
	return "", false
}

func (s *openAISSEJSONDocumentScanner) Scan() bool {
	if len(s.pending) > 0 {
		s.current = s.pending[0]
		s.pending = s.pending[1:]
		return true
	}
	if s.scanner == nil {
		return false
	}
	line, ok := s.nextLine()
	if !ok {
		return false
	}

	data, ok := extractOpenAISSEDataLine(line)
	if !ok {
		s.current = line
		return true
	}
	if len(data) > maxOpenAIConcatenatedJSONBytes {
		s.current = line
		return true
	}
	documents, repaired := splitOpenAIConcatenatedJSONDocuments([]byte(data))
	if !repaired {
		s.current = line
		return true
	}

	expanded := make([]string, 0, len(documents)*3)
	for i, document := range documents {
		if i > 0 {
			var envelope struct {
				Type string `json:"type"`
			}
			_ = json.Unmarshal(document, &envelope)
			expanded = append(expanded, "event: "+strings.TrimSpace(envelope.Type))
		}
		expanded = append(expanded, "data: "+string(document), "")
	}
	s.current = expanded[0]
	s.pending = expanded[1:]
	s.inEvent = false
	return true
}

func (s *openAISSEJSONDocumentScanner) Text() string {
	return s.current
}

func (s *openAISSEJSONDocumentScanner) Err() error {
	if s.scanner == nil {
		return nil
	}
	return s.scanner.Err()
}
