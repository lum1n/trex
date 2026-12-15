// Package rexdata reads a terminal's data stream (rex.data.terminal.v1).
package rexdata

import (
	"bytes"
	"encoding/json"
	"strconv"
)

// Message is one Rex message from the stream, an APC
// `ESC _ rex1;<nonce>;<json> ESC \` that carries the channel nonce.
type Message struct {
	Type         string   `json:"type"`
	Cols         int      `json:"cols"`
	Rows         int      `json:"rows"`
	CellWidthPx  int      `json:"cell_width_px"`
	CellHeightPx int      `json:"cell_height_px"`
	Owner        *string  `json:"owner"`
	Foreground   string   `json:"foreground"`
	Background   string   `json:"background"`
	Cursor       string   `json:"cursor"`
	Palette      []string `json:"palette"`
	Scheme       string   `json:"scheme"`
	ExitCode     *int     `json:"exit_code"`
	Raw          json.RawMessage
}

// Splitter separates Rex messages from program output. Feed it the stream
// in any chunking; it calls Output for program bytes and Msg for each Rex
// message, in stream order. Look-alike APCs with another nonce pass through
// as output.
type Splitter struct {
	prefix []byte // "\x1b_rex1;<nonce>;"
	held   []byte // a possible prefix cut at a chunk end
	inMsg  bool
	body   []byte
	Output func([]byte)
	Msg    func(Message)
}

// NewSplitter makes a splitter for a channel nonce.
func NewSplitter(nonce uint64, output func([]byte), msg func(Message)) *Splitter {
	return &Splitter{
		prefix: []byte("\x1b_rex1;" + strconv.FormatUint(nonce, 10) + ";"),
		Output: output,
		Msg:    msg,
	}
}

const maxBody = 1 << 20

// Write feeds stream bytes.
func (s *Splitter) Write(p []byte) {
	if len(s.held) > 0 {
		p = append(s.held, p...)
		s.held = nil
	}
	for len(p) > 0 {
		if s.inMsg {
			// Look for ESC \ ; the body may also end with ESC at a chunk end.
			i := bytes.Index(p, []byte("\x1b\\"))
			if i < 0 {
				if p[len(p)-1] == 0x1b {
					s.body = append(s.body, p[:len(p)-1]...)
					s.held = []byte{0x1b}
				} else {
					s.body = append(s.body, p...)
				}
				if len(s.body) > maxBody {
					// Not a real message; give up on it.
					s.inMsg = false
					s.body = nil
				}
				return
			}
			s.body = append(s.body, p[:i]...)
			p = p[i+2:]
			s.inMsg = false
			s.emitMsg(s.body)
			s.body = nil
			continue
		}
		i := bytes.IndexByte(p, 0x1b)
		if i < 0 {
			s.Output(p)
			return
		}
		if i > 0 {
			s.Output(p[:i])
			p = p[i:]
		}
		// p starts with ESC: is it our prefix?
		n := len(s.prefix)
		if len(p) < n {
			if bytes.Equal(p, s.prefix[:len(p)]) {
				s.held = append([]byte(nil), p...)
				return
			}
		} else if bytes.Equal(p[:n], s.prefix) {
			s.inMsg = true
			p = p[n:]
			continue
		}
		// Not ours: pass the ESC through and keep scanning after it.
		s.Output(p[:1])
		p = p[1:]
	}
}

func (s *Splitter) emitMsg(body []byte) {
	var m Message
	if json.Unmarshal(body, &m) != nil {
		return
	}
	m.Raw = append(json.RawMessage(nil), body...)
	if s.Msg != nil {
		s.Msg(m)
	}
}
