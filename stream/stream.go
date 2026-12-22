// Package stream receives live Ramzinex market data over a WebSocket.
//
// Create a client with [New], subscribe, then call [Client.Connect]. A lost
// connection is restored with a growing delay, and all subscriptions with it.
//
// Handlers and callbacks run one at a time, in the order of the messages. While
// one runs, nothing else is read, not even the server's pings, so hand longer
// work to another goroutine. A handler must not call [Client.Connect]. A handler
// that panics ends the program, like any goroutine: recover inside it if it may.
//
// https://docs.ramzinex.ir/
package stream

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/centrifugal/centrifuge-go"

	"github.com/darhelm/go-ramzinex"
)

// DefaultURL is the public WebSocket endpoint.
const DefaultURL = "wss://websocket.ramzinex.ir/websocket"

const (
	// The library's default of one second is short for a distant server.
	handshakeTimeout = 10 * time.Second

	// The server announces a ping every 25 seconds and keeps to it within half
	// a second. A connection without a ping for 25+10 seconds is replaced. The
	// server itself closes a connection that does not answer a ping within 10
	// seconds, with code 3012, "no pong".
	maxPingDelay = 10 * time.Second
)

// ErrClosed is returned after [Client.Close].
var ErrClosed = errors.New("ramzinex: stream is closed")

// Options configures a [Client]. The zero value works.
type Options struct {
	// URL is the WebSocket endpoint. Default: [DefaultURL].
	URL string

	// Dial opens the network connection, for example through a proxy. Default: a
	// direct connection, or the proxy from the environment as in net/http. The
	// environment is ignored when Dial is set.
	Dial func(ctx context.Context, network, addr string) (net.Conn, error)

	// OnConnect is called after each successful connection, including
	// reconnections.
	OnConnect func()

	// OnDisconnect is called when an established connection is lost, or refused
	// for good. Updates may be missed until the next OnConnect.
	OnDisconnect func(Disconnect)

	// OnError is called for failed connection attempts, for messages that
	// cannot be read, which are dropped, and for subscriptions that the server
	// refuses or ends. A temporary refusal is retried without a call.
	OnError func(error)
}

// Disconnect describes a lost connection.
type Disconnect struct {
	Code         int // The WebSocket close code, or a small number for a local cause.
	Reason       string
	Reconnecting bool // False if the server refused further connections.
}

// Client is a WebSocket connection with its subscriptions. It is safe for
// concurrent use.
type Client struct {
	opts *Options // A pointer, so that package fmt does not show the URL.
	conn *centrifuge.Client
	stop context.CancelFunc // Ends a connection attempt.

	handling sync.Mutex // Held while a handler or callback runs.
	subs     sync.Mutex // Held while a subscription starts. Handlers may need it: never wait for one with it.

	mu      sync.Mutex
	state   state
	lastErr error         // Why the latest connection attempt failed.
	changed chan struct{} // Closed and replaced when state changes.
}

type state int

const (
	idle state = iota // Not started, or refused by the server.
	connecting
	connected
	closed
)

// New returns a client that is not connected yet. Call [Client.Close] when done
// with it, even if it never connected.
func New(opts Options) (*Client, error) {
	if opts.URL == "" {
		opts.URL = DefaultURL
	}
	u, err := url.Parse(opts.URL)
	// The library would take a comma for a list of endpoints.
	if err != nil || u.Scheme != "wss" && u.Scheme != "ws" || u.Host == "" || strings.ContainsAny(opts.URL, ",?#") {
		return nil, errors.New("ramzinex: URL must be a ws or wss URL without a query, fragment or comma")
	}
	life, stop := context.WithCancel(context.Background())
	c := &Client{opts: &opts, stop: stop, changed: make(chan struct{})}
	config := centrifuge.Config{
		Name:               "go-ramzinex",
		Version:            ramzinex.Version,
		NetDialContext:     dialUntil(life, opts.Dial),
		HandshakeTimeout:   handshakeTimeout,
		MaxServerPingDelay: maxPingDelay,

		// The log is used instead of the OnError callbacks of the client and of
		// subscriptions. The library (v0.12.1) calls those while holding its
		// locks if a refresh fails, which blocks handlers for good.
		LogLevel:   centrifuge.LogLevelDebug,
		LogHandler: c.onLog,
	}
	if opts.Dial != nil {
		config.Proxy = func(*http.Request) (*url.URL, error) { return nil, nil }
	}
	c.conn = centrifuge.NewJsonClient(opts.URL, config)
	c.conn.OnConnected(func(centrifuge.ConnectedEvent) {
		c.setState(connected, nil)
		if c.opts.OnConnect != nil {
			c.handle(c.opts.OnConnect)
		}
	})
	c.conn.OnConnecting(func(e centrifuge.ConnectingEvent) {
		if e.Code == 0 {
			return // Connect was called.
		}
		c.setState(connecting, nil)
		c.disconnected(Disconnect{Code: int(e.Code), Reason: e.Reason, Reconnecting: true})
	})
	c.conn.OnDisconnected(func(e centrifuge.DisconnectedEvent) {
		c.setState(idle, fmt.Errorf("refused by the server: %s (code %d)", e.Reason, e.Code))
		c.disconnected(Disconnect{Code: int(e.Code), Reason: e.Reason})
	})
	return c, nil
}

// dialUntil makes connection attempts end with life.
func dialUntil(life context.Context, dial func(context.Context, string, string) (net.Conn, error)) func(context.Context, string, string) (net.Conn, error) {
	if dial == nil {
		dial = (&net.Dialer{}).DialContext
	}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		defer context.AfterFunc(life, cancel)()
		return dial(ctx, network, addr)
	}
}

// Connect connects and waits until that has succeeded. If ctx ends first,
// Connect returns an error but the client keeps trying until [Client.Close], and
// calling Connect again waits again.
func (c *Client) Connect(ctx context.Context) error {
	c.mu.Lock()
	if c.state == idle {
		c.state, c.lastErr = connecting, nil
		// The first attempt blocks. Its failure is reported through OnError.
		go func() { _ = c.conn.Connect() }()
	}
	c.mu.Unlock()
	for {
		c.mu.Lock()
		state, err, changed := c.state, c.lastErr, c.changed
		c.mu.Unlock()
		switch state {
		case connected:
			return nil
		case closed:
			return ErrClosed
		case idle:
			return fmt.Errorf("ramzinex: connect: %w", err)
		}
		select {
		case <-changed:
		case <-ctx.Done():
			c.mu.Lock()
			err = c.lastErr
			c.mu.Unlock()
			if err != nil {
				return fmt.Errorf("ramzinex: connect: %w (last attempt: %w)", ctx.Err(), err)
			}
			return fmt.Errorf("ramzinex: connect: %w", ctx.Err())
		}
	}
}

// Close ends the connection and all subscriptions. No handler is started after
// it returns, but one that is running may still finish. It may be called from a
// handler, and more than once.
func (c *Client) Close() {
	if !c.setState(closed, nil) {
		return
	}
	c.stop()
	// The library (v0.12.1) reads its connection without a lock when it sends a
	// subscribe command or a pong. So no subscribe command may be under way when
	// Disconnect clears the connection. For a pong, or if the connection drops by
	// itself, this cannot be done from here.
	c.subs.Lock() // Later calls of subscribe see the closed state.
	for _, sub := range c.conn.Subscriptions() {
		_ = sub.Unsubscribe() // Waits for its subscribe command.
	}
	c.subs.Unlock()
	_ = c.conn.Disconnect()
	go func() {
		// Wait for a running callback. The library would hold its lock while
		// waiting for it, and deadlock if the callback calls Unsubscribe.
		c.handling.Lock()
		c.handling.Unlock()
		c.conn.Close()
	}()
}

// setState reports whether the state was set. A closed client stays closed.
func (c *Client) setState(s state, err error) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.state == closed {
		return false
	}
	c.state, c.lastErr = s, err
	close(c.changed)
	c.changed = make(chan struct{})
	return true
}

func (c *Client) isClosed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.state == closed
}

// handle runs a handler or callback unless the client is closed.
func (c *Client) handle(f func()) {
	c.handling.Lock()
	defer c.handling.Unlock()
	if !c.isClosed() {
		f()
	}
}

// onLog reports failed connection attempts. It runs on a goroutine of its own.
func (c *Client) onLog(e centrifuge.LogEntry) {
	switch e.Message {
	case "error creating new transport", "error sending connect frame", "connect error":
		err := errors.New(e.Fields["error"])
		c.mu.Lock()
		if c.state == connecting {
			c.lastErr = err
		}
		c.mu.Unlock()
		c.fail(err)
	}
}

func (c *Client) disconnected(d Disconnect) {
	if c.opts.OnDisconnect != nil {
		c.handle(func() { c.opts.OnDisconnect(d) })
	}
}

func (c *Client) fail(err error) {
	if c.opts.OnError != nil {
		c.handle(func() { c.opts.OnError(fmt.Errorf("ramzinex: %w", err)) })
	}
}
