package rexapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// fakeServer speaks enough rex.control.v1 for the client.
func fakeServer(t *testing.T) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"rex.control.v1"}})
		if err != nil {
			t.Error(err)
			return
		}
		ctx := context.Background()
		_, hello, err := c.Read(ctx)
		if err != nil || !strings.Contains(string(hello), `"type":"hello"`) {
			t.Errorf("hello %s %v", hello, err)
			return
		}
		c.Write(ctx, websocket.MessageText, []byte(`{"type":"welcome","protocol":"rex.control.v1","limits":{"max_message_bytes":65536},"client":{"id":"client:1","reconnect_token":"tok"},"api_revision":25}`))
		var held []map[string]any
		for {
			_, data, err := c.Read(ctx)
			if err != nil {
				return
			}
			var req map[string]any
			json.Unmarshal(data, &req)
			switch req["method"] {
			case "slow":
				held = append(held, req)
			case "fast":
				// An event first, then answer fast, then the held slow one:
				// responses out of order.
				c.Write(ctx, websocket.MessageText, []byte(`{"type":"event","seq":1,"payload":{"type":"session_event","payload":{"session_id":"session:1","event":{"type":"session_view_changed","payload":{"revision":7}}}}}`))
				c.Write(ctx, websocket.MessageText, []byte(`{"type":"response","id":"`+req["id"].(string)+`","seq":1,"payload":{"v":"fast"}}`))
				for _, h := range held {
					c.Write(ctx, websocket.MessageText, []byte(`{"type":"response","id":"`+h["id"].(string)+`","seq":1,"payload":{"v":"slow"}}`))
				}
			case "fail":
				c.Write(ctx, websocket.MessageText, []byte(`{"type":"response","id":"`+req["id"].(string)+`","seq":1,"error":{"code":"not_found","message":"nope","status":404}}`))
			}
		}
	}))
}

func TestClient(t *testing.T) {
	s := fakeServer(t)
	defer s.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := Dial(ctx, Server{BaseURL: "ws://" + strings.TrimPrefix(s.URL, "http://")}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if c.ClientID != "client:1" {
		t.Fatalf("client id %q", c.ClientID)
	}
	slow := c.Send("slow", nil)
	var fast struct{ V string }
	seq, err := c.CallSeq(ctx, "fast", nil, &fast)
	if err != nil || fast.V != "fast" || seq != 1 {
		t.Fatalf("fast %v %v %d", fast, err, seq)
	}
	var sl struct{ V string }
	if _, err := slow.Wait(ctx, &sl); err != nil || sl.V != "slow" {
		t.Fatalf("slow %v %v", sl, err)
	}
	ev := <-c.Events()
	if ev.Seq != 1 || ev.Session != "session:1" || ev.Type != "session_view_changed" || !strings.Contains(string(ev.Payload), `"revision":7`) {
		t.Fatalf("event %+v", ev)
	}
	err = c.Call(ctx, "fail", nil, nil)
	if !IsCode(err, "not_found") {
		t.Fatalf("error %v", err)
	}
}

func TestParseServer(t *testing.T) {
	for in, want := range map[string]Server{
		"unix:///tmp/x.sock": {Socket: "/tmp/x.sock"},
		"/tmp/y.sock":        {Socket: "/tmp/y.sock"},
		"unix:///Users/me/Library/Application%20Support/rex/server.sock": {Socket: "/Users/me/Library/Application Support/rex/server.sock"},
		"host:7000":          {BaseURL: "ws://host:7000"},
		"https://rex.ts.net": {BaseURL: "wss://rex.ts.net"},
	} {
		got, err := ParseServer(in)
		if err != nil || got != want {
			t.Errorf("ParseServer(%q) = %+v, %v", in, got, err)
		}
	}
}
