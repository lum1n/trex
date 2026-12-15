package rexdata

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"time"

	"github.com/coder/websocket"

	"trex/internal/rexapi"
)

// Stream is one block's data stream. It survives a dropped connection
// through Resume.
type Stream struct {
	srv      rexapi.Server
	conn     *websocket.Conn
	token    [16]byte
	Nonce    uint64
	Received uint64 // stream bytes handed to the caller, across connections
}

// RejectError is a REJECT from the server.
type RejectError struct{ Reason byte }

func (e *RejectError) Error() string {
	reasons := map[byte]string{
		1: "ticket or token unknown or expired",
		2: "this client already has a connection to that block",
		3: "stream not available",
		4: "limit reached",
		5: "malformed handshake",
		6: "server failed",
		7: "ticket for a different subprotocol",
	}
	if s, ok := reasons[e.Reason]; ok {
		return "data connection rejected: " + s
	}
	return fmt.Sprintf("data connection rejected: reason %d", e.Reason)
}

// Open opens a stream with a ticket from data.connect.
func Open(ctx context.Context, srv rexapi.Server, ticket string) (*Stream, error) {
	raw, err := base64.RawURLEncoding.DecodeString(ticket)
	if err != nil || len(raw) != 16 {
		return nil, fmt.Errorf("bad ticket %q", ticket)
	}
	s := &Stream{srv: srv}
	hello := append([]byte{0x01}, raw...)
	if err := s.handshake(ctx, hello); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Stream) handshake(ctx context.Context, hello []byte) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	conn, err := s.srv.Dial(ctx, "/api/data", rexapi.DataSubprotocol)
	if err != nil {
		return err
	}
	conn.SetReadLimit(1 << 20)
	if err := conn.Write(ctx, websocket.MessageBinary, hello); err != nil {
		conn.CloseNow()
		return err
	}
	_, msg, err := conn.Read(ctx)
	if err != nil {
		conn.CloseNow()
		return fmt.Errorf("data handshake: %w", err)
	}
	switch {
	case len(msg) == 32 && msg[0] == 0x81:
		copy(s.token[:], msg[1:17])
		nonce := binary.LittleEndian.Uint64(msg[24:32])
		if s.Nonce != 0 && nonce != s.Nonce {
			conn.CloseNow()
			return errors.New("resumed stream has a different nonce")
		}
		s.Nonce = nonce
		s.conn = conn
		return nil
	case len(msg) >= 2 && msg[0] == 0x82:
		conn.CloseNow()
		return &RejectError{Reason: msg[1]}
	}
	conn.CloseNow()
	return fmt.Errorf("unexpected data handshake reply (%d bytes)", len(msg))
}

// Read returns the next chunk of the stream.
func (s *Stream) Read(ctx context.Context) ([]byte, error) {
	for {
		typ, msg, err := s.conn.Read(ctx)
		if err != nil {
			return nil, err
		}
		if typ != websocket.MessageBinary {
			continue
		}
		s.Received += uint64(len(msg))
		return msg, nil
	}
}

// Resume reconnects a dropped stream and continues after the bytes received.
func (s *Stream) Resume(ctx context.Context) error {
	if s.conn != nil {
		s.conn.CloseNow()
	}
	msg := make([]byte, 25)
	msg[0] = 0x02
	copy(msg[1:17], s.token[:])
	binary.LittleEndian.PutUint64(msg[17:], s.Received)
	return s.handshake(ctx, msg)
}

// Closed says whether err from Read means the stream is over for good, as
// opposed to a dropped connection that Resume can continue.
func Closed(err error) bool {
	switch websocket.CloseStatus(err) {
	case websocket.StatusNormalClosure, 4000:
		return true
	case 1013, websocket.StatusPolicyViolation, websocket.StatusInternalError:
		return true
	}
	return false
}

// Close ends the stream on the server.
func (s *Stream) Close() {
	if s.conn != nil {
		s.conn.Close(websocket.StatusNormalClosure, "")
	}
}

// Status is the WebSocket close status in err, or -1.
func Status(err error) int { return int(websocket.CloseStatus(err)) }
