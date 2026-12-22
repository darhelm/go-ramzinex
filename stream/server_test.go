package stream

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

const wait = 5 * time.Second // For things that must happen.

// server speaks the exchange's protocol: JSON commands and replies, more than
// one per frame if batched, and "{}" as ping and pong.
type server struct {
	*httptest.Server
	t *testing.T

	// connect answers a connect command. If it is empty, there is no answer.
	connect string

	// hangUp ends a connection instead of answering its connect command, if it
	// returns true.
	hangUp func(*serverConn) bool

	// lost makes a server with recovery that no longer has the messages after any
	// position. It refuses to go on from one (error 112) if the client asks for
	// that, and else goes on without the messages, now at the given offset.
	lost atomic.Int64

	// subscribe answers a subscribe command. Default: an empty success.
	subscribe func(channel string) string

	conns    chan *serverConn
	commands chan command // Everything but connect.
}

type command struct {
	ID          int
	Connect     json.RawMessage
	Unsubscribe *struct{ Channel string }
	Subscribe   *struct {
		Channel string
		Recover bool
		Epoch   string
		Offset  int
		Flag    int
	}
}

type serverConn struct {
	t  *testing.T
	mu sync.Mutex
	ws *websocket.Conn
}

func newServer(t *testing.T) *server {
	s := &server{t: t, connect: `"connect":{"client":"29155c4a","ping":25,"pong":true}`, conns: make(chan *serverConn, 16), commands: make(chan command, 256)}
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.Close)
	return s
}

func (s *server) url() string { return "ws" + strings.TrimPrefix(s.URL, "http") }

func (s *server) serve(w http.ResponseWriter, r *http.Request) {
	ws, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer func() { _ = ws.Close() }()
	conn := &serverConn{t: s.t, ws: ws}
	for {
		_, frame, err := ws.ReadMessage()
		if err != nil {
			return
		}
		decoder := json.NewDecoder(strings.NewReader(string(frame)))
		for decoder.More() {
			var c command
			if err := decoder.Decode(&c); err != nil {
				s.t.Errorf("client sent %s: %v", frame, err)
				return
			}
			switch {
			case c.Connect != nil:
				if s.hangUp != nil && s.hangUp(conn) {
					return
				}
				if s.connect != "" {
					conn.send(fmt.Sprintf(`{"id":%d,%s}`, c.ID, s.connect))
				}
				s.conns <- conn
				continue
			case c.Subscribe != nil:
				reply := `"subscribe":{"recoverable":true,"epoch":"1790133057","offset":7,"positioned":true}`
				if s.subscribe != nil {
					reply = s.subscribe(c.Subscribe.Channel)
				}
				if offset := s.lost.Load(); offset > 0 {
					reply = fmt.Sprintf(`"subscribe":{"recoverable":true,"epoch":"1790133057","offset":%d,"positioned":true,"was_recovering":%v}`, offset, c.Subscribe.Recover)
					if c.Subscribe.Recover && c.Subscribe.Flag&2 != 0 {
						reply = `"error":{"code":112,"message":"unrecoverable position"}`
					}
				}
				conn.send(fmt.Sprintf(`{"id":%d,%s}`, c.ID, reply))
			case c.Unsubscribe != nil:
				conn.send(fmt.Sprintf(`{"id":%d,"unsubscribe":{}}`, c.ID))
			}
			s.commands <- c
		}
	}
}

func (c *serverConn) send(frame string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	_ = c.ws.WriteMessage(websocket.TextMessage, []byte(frame)) // The client may be gone.
}

func (c *serverConn) close(code int, reason string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	_ = c.ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(code, reason), time.Now().Add(time.Second))
	_ = c.ws.Close()
}

func push(channel, data string, offset int) string {
	return fmt.Sprintf(`{"push":{"channel":%q,"pub":{"data":%s,"offset":%d}}}`, channel, data, offset)
}

// receive returns the next value or fails the test.
func receive[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(wait):
		t.Fatalf("no %s", what)
		panic("unreachable")
	}
}

func none[T any](t *testing.T, ch <-chan T, what string) {
	t.Helper()
	select {
	case v := <-ch:
		t.Errorf("unexpected %s: %v", what, v)
	case <-time.After(30 * time.Millisecond):
	}
}

// events collects the callbacks of a client.
type events struct {
	connects    chan struct{}
	disconnects chan Disconnect
	errors      chan error
}

func newClient(t *testing.T, url string) (*Client, *events) {
	t.Helper()
	e := &events{make(chan struct{}, 64), make(chan Disconnect, 64), make(chan error, 64)}
	c, err := New(Options{
		URL:          url,
		Dial:         dialLoopback,
		OnConnect:    func() { e.connects <- struct{}{} },
		OnDisconnect: func(d Disconnect) { e.disconnects <- d },
		OnError:      func(err error) { e.errors <- err },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c, e
}

// dialLoopback keeps the tests away from any real server.
func dialLoopback(ctx context.Context, network, addr string) (net.Conn, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		return nil, fmt.Errorf("tests must not connect to %s", addr)
	}
	return (&net.Dialer{}).DialContext(ctx, network, addr)
}

func connect(t *testing.T, c *Client, s *server) *serverConn {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), wait)
	defer cancel()
	if err := c.Connect(ctx); err != nil {
		t.Fatal(err)
	}
	return receive(t, s.conns, "connection")
}
