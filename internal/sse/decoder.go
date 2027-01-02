// Package sse incrementally decodes bounded Server-Sent Events.
package sse

import (
	"bytes"
	"errors"
)

// MaxEventBytes limits both individual lines and accumulated data per event.
const MaxEventBytes = 1 << 20

var ErrTooLarge = errors.New("SSE event exceeds size limit")
var ErrTruncated = errors.New("SSE stream ended inside an event")

type Event struct {
	Type string
	Data []byte
}

// Decoder accepts arbitrary chunks, CR/LF/CRLF, comments and multiline data.
// Only a blank line dispatches an event. Callback data is valid until it returns.
type Decoder struct {
	line, data                []byte
	event                     string
	afterCR, started, hasData bool
}

func (d *Decoder) Feed(p []byte, emit func(Event) error) error {
	for _, b := range p {
		if d.afterCR {
			d.afterCR = false
			if b == '\n' {
				continue
			}
		}
		if b == '\r' || b == '\n' {
			d.afterCR = b == '\r'
			if err := d.endLine(emit); err != nil {
				return err
			}
			continue
		}
		if len(d.line) >= MaxEventBytes {
			return ErrTooLarge
		}
		d.line = append(d.line, b)
	}
	return nil
}

func (d *Decoder) endLine(emit func(Event) error) error {
	line := d.line
	if !d.started {
		d.started = true
		line = bytes.TrimPrefix(line, []byte{0xef, 0xbb, 0xbf})
	}
	d.line = d.line[:0]
	if len(line) == 0 {
		if !d.hasData {
			d.event = ""
			return nil
		}
		e := Event{Type: d.event, Data: d.data}
		d.event, d.hasData = "", false
		err := emit(e)
		d.data = d.data[:0]
		return err
	}
	if line[0] == ':' {
		return nil
	}
	field, value, _ := bytes.Cut(line, []byte{':'})
	if len(value) > 0 && value[0] == ' ' {
		value = value[1:]
	}
	switch string(field) {
	case "event":
		d.event = string(value)
	case "data":
		n := len(value)
		if d.hasData {
			n++
		}
		if n > MaxEventBytes-len(d.data) {
			return ErrTooLarge
		}
		if d.hasData {
			d.data = append(d.data, '\n')
		}
		d.hasData = true
		d.data = append(d.data, value...)
	}
	return nil
}

func (d *Decoder) Finish() error {
	if len(d.line) > 0 || d.hasData || d.event != "" {
		return ErrTruncated
	}
	return nil
}
