// Package stream receives live Ramzinex market data over a WebSocket.
//
// Create a client with [New], subscribe, then call [Client.Connect]. A lost
// connection is restored with a growing delay, and all subscriptions with it.
//
// The client stops for good if the server forbids another attempt or breaks the
// protocol. [Options.OnDisconnect] then gets a [Disconnect] with Reconnecting set
// to false, and nothing arrives until Connect is called again.
//
// Handlers and callbacks run one at a time, in the order of the messages, and may
// call all methods. A slow one does not disturb the connection, but delays the
// others, and messages get old while they wait. If 10,000 messages wait, nothing
// is read until there is room, and the server may end the connection. A handler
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

// The library's default of one second is short for a distant server.
const handshakeTimeout = 10 * time.Second

// ErrClosed is returned after [Client.Close].
var ErrClosed = errors.New("ramzinex: stream is closed")

// ErrMessagesLost is passed to [Options.OnError] if the server could not send the
// messages of a subscription that were missed. The next ones arrive as usual, but
// that can take long in a quiet market: read the current state with
// [ramzinex.Client.OrderBook] or [ramzinex.Client.Trades].
var ErrMessagesLost = errors.New("messages may have been lost")

var errNotAccepted = errors.New("the connection ended before the server accepted it")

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

	// OnDisconnect is called when an established connection is lost, or when the
	// client stops for good: then Reconnecting is false, and nothing arrives until
	// Connect is called again. Updates may be missed until the next OnConnect.
	OnDisconnect func(Disconnect)

	// OnError is called for failed connection attempts, for messages that
	// cannot be read, which are dropped, and for subscriptions that the server
	// refuses or ends. A temporary refusal is reported too, and then retried. An
	// attempt that the server ends without an answer is reported when the next
	// one starts.
	//
	// The errors wrap a *Error of the package centrifuge if the server has sent a
	// code, and a TransportError of that package if no connection was possible.
	OnError func(error)
}

// Disconnect describes a lost connection.
type Disconnect struct {
	Code         int // The WebSocket close code, or a small number for a local cause.
	Reason       string
	Reconnecting bool // False if the client has stopped for good. Connect starts it again.
}

// Client is a WebSocket connection with its subscriptions. It is safe for
// concurrent use.
type Client struct {
	// These two know the URL. Package fmt prints only the address of a function.
	opts func() *Options
	conn func() *centrifuge.Client

	stop  context.CancelFunc // Ends a connection attempt.
	queue *queue             // Of all handlers and callbacks.

	mu      sync.Mutex
	state   state
	changed chan struct{} // Closed and replaced when state changes.
	lastErr error         // The latest error since state changed.
	pending net.Conn      // The connection of an attempt without an answer or error yet.
}

type state int

const (
	idle state = iota // Not started, or given up.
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
	// The library would take a comma for a list of endpoints, and it panics if the
	// scheme has capital letters.
	if err != nil || !strings.HasPrefix(opts.URL, "wss://") && !strings.HasPrefix(opts.URL, "ws://") || u.Host == "" || strings.ContainsAny(opts.URL, ",?#") || strings.Contains(opts.URL, redactedText) {
		return nil, errors.New("ramzinex: URL must be a ws or wss URL without a query, fragment or comma")
	}
	life, stop := context.WithCancel(context.Background())
	c := &Client{opts: func() *Options { return &opts }, stop: stop, queue: newQueue(), changed: make(chan struct{})}
	config := centrifuge.Config{
		Name:             "go-ramzinex",
		Version:          ramzinex.Version,
		NetDialContext:   c.dial(life),
		HandshakeTimeout: handshakeTimeout,
	}
	if opts.Dial != nil {
		config.Proxy = func(*http.Request) (*url.URL, error) { return nil, nil }
	}
	conn := centrifuge.NewJsonClient(opts.URL, config)
	c.conn = func() *centrifuge.Client { return conn }
	conn.OnConnected(func(centrifuge.ConnectedEvent) {
		c.setState(connected, nil)
		if opts.OnConnect != nil {
			c.queue.add(call{f: opts.OnConnect})
		}
	})
	conn.OnConnecting(func(e centrifuge.ConnectingEvent) {
		if !c.is(connected) {
			return // Connect was called.
		}
		c.setState(connecting, nil)
		c.disconnected(Disconnect{Code: int(e.Code), Reason: e.Reason, Reconnecting: true})
	})
	conn.OnDisconnected(func(e centrifuge.DisconnectedEvent) {
		c.setState(idle, fmt.Errorf("the connection has ended for good: %w", &centrifuge.Error{Code: e.Code, Message: e.Reason}))
		c.disconnected(Disconnect{Code: int(e.Code), Reason: e.Reason})
	})
	conn.OnError(func(e centrifuge.ErrorEvent) { c.connectionError(e.Error) })
	return c, nil
}

// dial returns the function that opens the connection of each attempt, until life
// ends.
//
// The library reports no error if a connection ends before the server has
// answered the connect command. The next attempt shows that this has happened.
func (c *Client) dial(life context.Context) func(context.Context, string, string) (net.Conn, error) {
	dial := c.opts().Dial
	if dial == nil {
		dial = (&net.Dialer{}).DialContext
	}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		defer context.AfterFunc(life, cancel)()

		c.mu.Lock()
		unanswered := c.pending != nil
		c.mu.Unlock()
		if unanswered {
			c.connectionError(errNotAccepted)
		}
		conn, err := dial(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.state == closed {
			_ = conn.Close()
			return nil, ErrClosed
		}
		c.pending = conn
		return conn, nil
	}
}

// Connect connects and waits until that has succeeded. If ctx ends first,
// Connect returns an error but the client keeps trying until [Client.Close], and
// calling Connect again waits again. OnConnect may run after Connect returns.
func (c *Client) Connect(ctx context.Context) error {
	c.mu.Lock()
	if c.state == idle {
		c.state, c.lastErr = connecting, nil
		// The first attempt blocks. Its failure is reported through OnError.
		go func() { _ = c.conn().Connect() }()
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
	c.queue.close() // First, because another Close may still be at work.
	if !c.setState(closed, nil) {
		return
	}
	c.stop()
	c.conn().Close()
}

// setState reports whether the state was set. A closed client stays closed.
func (c *Client) setState(s state, err error) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.state == closed {
		return false
	}
	if s == closed && c.pending != nil {
		_ = c.pending.Close() // The library would wait for the handshake.
	}
	c.state, c.lastErr, c.pending = s, err, nil
	close(c.changed)
	c.changed = make(chan struct{})
	return true
}

func (c *Client) is(s state) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.state == s
}

func (c *Client) disconnected(d Disconnect) {
	if f := c.opts().OnDisconnect; f != nil {
		c.queue.add(call{f: func() { f(d) }})
	}
}

// connectionError records and reports why an attempt or the connection failed.
func (c *Client) connectionError(err error) {
	c.mu.Lock()
	c.lastErr, c.pending = err, nil
	c.mu.Unlock()
	c.queue.add(c.failure(err))
}

// failure returns the call that reports err.
func (c *Client) failure(err error) call {
	return call{f: func() {
		if f := c.opts().OnError; f != nil {
			f(fmt.Errorf("ramzinex: %w", err))
		}
	}}
}
