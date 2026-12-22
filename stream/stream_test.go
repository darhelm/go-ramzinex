package stream

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/darhelm/go-ramzinex"
)

const (
	bookData = `{"buys":[[2916000,72.1201,210302211.6,false,null,45,1797897999386],[2915000,1e-8,0.02915,false,null,1,1797897999386]],` +
		`"sells":[[2922500,13144015921,1,false,null,1,1797897999386],[2922499,205.3,599989044.7,false,null,66,1797897999386]]}`
	tradesData = `[[2922499,7.174,"2026-12-22 00:05:55","buy",1797897955,"c1cd76d069ed223bdcea3b76405ea095"],` +
		`[2916000,16.3329,"2026-12-22 00:01:29","sell",1797897689,"de6373e54ce0c570f3fe970e5a54ad54"]]`
)

var (
	book = ramzinex.OrderBook{
		Bids: []ramzinex.Level{{Price: "2916000", Amount: "72.1201"}, {Price: "2915000", Amount: "0.00000001"}},
		Asks: []ramzinex.Level{{Price: "2922499", Amount: "205.3"}, {Price: "2922500", Amount: "13144015921"}},
	}
	trades = []ramzinex.Trade{
		{ID: "c1cd76d069ed223bdcea3b76405ea095", Price: "2922499", Amount: "7.174", Side: ramzinex.SideBuy, Time: time.Unix(1797897955, 0).UTC()},
		{ID: "de6373e54ce0c570f3fe970e5a54ad54", Price: "2916000", Amount: "16.3329", Side: ramzinex.SideSell, Time: time.Unix(1797897689, 0).UTC()},
	}
)

func must(t *testing.T) func(*Subscription, error) *Subscription {
	return func(s *Subscription, err error) *Subscription {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
}

func equal(t *testing.T, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}

func TestChannels(t *testing.T) {
	s := newServer(t)
	c, e := newClient(t, s.url())
	books, lists := make(chan ramzinex.OrderBook, 8), make(chan []ramzinex.Trade, 8)
	must(t)(c.SubscribeOrderBook(11, func(b ramzinex.OrderBook) { books <- b })) // Before Connect.
	conn := connect(t, c, s)
	must(t)(c.SubscribeTrades(12, func(l []ramzinex.Trade) { lists <- l })) // And after.
	for range 2 {
		cmd := receive(t, s.commands, "subscribe command")
		if sub := cmd.Subscribe; sub == nil || !sub.Recover || sub.Offset != 0 || sub.Epoch != "" || sub.Channel != "orderbook:11" && sub.Channel != "last-trades:12" {
			t.Errorf("got %+v", cmd)
		}
	}
	// Both messages in one frame.
	conn.send(push("orderbook:11", bookData, 8) + "\n" + push("last-trades:12", tradesData, 9))
	equal(t, receive(t, books, "order book"), book)
	equal(t, receive(t, lists, "trades"), trades)
	conn.send(push("last-trades:12", `[]`, 10))
	if got := receive(t, lists, "empty list"); got == nil || len(got) != 0 {
		t.Errorf("got %v", got)
	}
	conn.send(push("orderbook:99", bookData, 1)) // Not subscribed.
	none(t, books, "order book")
	none(t, e.errors, "error")
}

// The server answers a subscription with its latest message, if it has one.
func TestFirstSnapshot(t *testing.T) {
	s := newServer(t)
	s.subscribe = func(string) string {
		return `"subscribe":{"recoverable":true,"epoch":"17","publications":[{"data":` + bookData + `,"offset":5}],"recovered":true,"offset":5}`
	}
	c, _ := newClient(t, s.url())
	books := make(chan ramzinex.OrderBook, 8)
	must(t)(c.SubscribeOrderBook(11, func(b ramzinex.OrderBook) { books <- b }))
	connect(t, c, s)
	equal(t, receive(t, books, "order book"), book)
}

func TestPong(t *testing.T) {
	s := newServer(t)
	c, _ := newClient(t, s.url())
	conn := connect(t, c, s)
	for range 3 {
		conn.send(`{}`)
		if got := receive(t, s.commands, "pong"); !reflect.DeepEqual(got, command{}) {
			t.Errorf("got %+v, want an empty object", got)
		}
	}
}

func TestReconnect(t *testing.T) {
	for name, end := range map[string]func(*serverConn){
		"no pong": func(c *serverConn) { c.close(3012, "no pong") },
		"dropped": func(c *serverConn) { _ = c.ws.NetConn().Close() },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newServer(t)
			c, e := newClient(t, s.url())
			books := make(chan ramzinex.OrderBook, 8)
			must(t)(c.SubscribeOrderBook(11, func(b ramzinex.OrderBook) { books <- b }))
			conn := connect(t, c, s)
			receive(t, e.connects, "OnConnect")
			receive(t, s.commands, "subscribe command")
			conn.send(push("orderbook:11", bookData, 42))
			receive(t, books, "order book")

			end(conn)
			d := receive(t, e.disconnects, "OnDisconnect")
			if !d.Reconnecting || name == "no pong" && (d.Code != 3012 || d.Reason != "no pong") {
				t.Errorf("got %+v", d)
			}
			receive(t, e.connects, "second OnConnect")
			conn = receive(t, s.conns, "second connection")
			cmd := receive(t, s.commands, "second subscribe command")
			if sub := cmd.Subscribe; sub == nil || sub.Channel != "orderbook:11" || !sub.Recover || sub.Offset != 42 || sub.Epoch != "1790133057" {
				t.Errorf("got %+v, want the position of the last message", cmd.Subscribe)
			}
			conn.send(push("orderbook:11", bookData, 43))
			equal(t, receive(t, books, "order book after the reconnection"), book)
		})
	}
}

func TestUnreadableMessages(t *testing.T) {
	s := newServer(t)
	c, e := newClient(t, s.url())
	calls := make(chan any, 8)
	must(t)(c.SubscribeOrderBook(11, func(b ramzinex.OrderBook) { calls <- b }))
	must(t)(c.SubscribeTrades(11, func(l []ramzinex.Trade) { calls <- l }))
	conn := connect(t, c, s)
	receive(t, s.commands, "subscribe command")
	receive(t, s.commands, "subscribe command")
	for channel, messages := range map[string][]string{
		"orderbook:11":   {`null`, `{}`, `[]`, `"x"`, `{"buys":[],"sells":null}`, `{"buys":[["x",1]],"sells":[]}`, `{"buys":[[1]],"sells":[]}`},
		"last-trades:11": {`null`, `{}`, `"x"`, `[[1,2]]`, `[null]`, strings.Replace(tradesData, "7.174", "null", 1)},
	} {
		for _, data := range messages {
			conn.send(push(channel, data, 1))
			if err := receive(t, e.errors, "error for "+data); !strings.Contains(err.Error(), channel) {
				t.Errorf("got %v", err)
			}
		}
	}
	none(t, calls, "handler call")
	conn.send(push("orderbook:11", bookData, 2))
	equal(t, receive(t, calls, "order book"), any(book))
}

func TestHandlersInOrder(t *testing.T) {
	const n = 300
	s := newServer(t)
	c, _ := newClient(t, s.url())
	var running atomic.Int32
	var amounts [2][]string // Without a lock: the race detector checks the promise.
	done := make(chan struct{})
	handler := func(i int) func(ramzinex.OrderBook) {
		return func(b ramzinex.OrderBook) {
			if running.Add(1) != 1 {
				t.Error("handlers overlap")
			}
			amounts[i] = append(amounts[i], b.Bids[0].Amount)
			if len(amounts[0])+len(amounts[1]) == 2*n {
				close(done)
			}
			running.Add(-1)
		}
	}
	must(t)(c.SubscribeOrderBook(1, handler(0)))
	must(t)(c.SubscribeOrderBook(2, handler(1)))
	conn := connect(t, c, s)
	receive(t, s.commands, "subscribe command")
	receive(t, s.commands, "subscribe command")
	for i := range n {
		for pair := 1; pair <= 2; pair++ {
			conn.send(push(fmt.Sprintf("orderbook:%d", pair), fmt.Sprintf(`{"buys":[[1,%d]],"sells":[]}`, i), i+1))
		}
	}
	receive(t, done, "end")
	for _, got := range amounts {
		for i, amount := range got {
			if amount != strconv.Itoa(i) {
				t.Fatalf("message %d is %s", i, amount)
			}
		}
	}
}

func TestUnsubscribe(t *testing.T) {
	s := newServer(t)
	c, e := newClient(t, s.url())
	first, second := make(chan ramzinex.OrderBook, 8), make(chan ramzinex.OrderBook, 8)
	var sub *Subscription
	sub = must(t)(c.SubscribeOrderBook(11, func(b ramzinex.OrderBook) {
		first <- b
		sub.Unsubscribe() // From the handler.
		sub.Unsubscribe()
	}))
	if _, err := c.SubscribeOrderBook(11, func(ramzinex.OrderBook) {}); err == nil {
		t.Error("a duplicate subscription succeeded")
	}
	conn := connect(t, c, s)
	receive(t, s.commands, "subscribe command")
	conn.send(push("orderbook:11", bookData, 1) + "\n" + push("orderbook:11", bookData, 2))
	receive(t, first, "order book")
	if cmd := receive(t, s.commands, "unsubscribe command"); cmd.Unsubscribe == nil || cmd.Unsubscribe.Channel != "orderbook:11" {
		t.Errorf("got %+v", cmd)
	}

	must(t)(c.SubscribeOrderBook(11, func(b ramzinex.OrderBook) { second <- b }))
	receive(t, s.commands, "subscribe command")
	conn.send(push("orderbook:11", bookData, 3))
	receive(t, second, "order book")
	none(t, first, "order book after Unsubscribe")
	none(t, e.errors, "error")
}

func TestSubscriptionEndedByServer(t *testing.T) {
	s := newServer(t)
	s.subscribe = func(string) string { return `"error":{"code":103,"message":"permission denied"}` }
	c, e := newClient(t, s.url())
	must(t)(c.SubscribeOrderBook(11, func(ramzinex.OrderBook) {}))
	conn := connect(t, c, s)
	if err := receive(t, e.errors, "error"); !strings.Contains(err.Error(), "permission denied") {
		t.Errorf("got %v", err)
	}
	s.subscribe = nil
	waitFor(t, func() bool { // The channel is free again.
		_, err := c.SubscribeOrderBook(11, func(ramzinex.OrderBook) {})
		return err == nil
	})
	for receive(t, s.commands, "subscribe command").Subscribe == nil {
	}
	conn.send(`{"push":{"channel":"orderbook:11","unsubscribe":{"code":2000,"reason":"gone"}}}`)
	for {
		if err := receive(t, e.errors, "error"); strings.Contains(err.Error(), "gone") {
			return
		}
	}
}

func TestTemporaryRefusal(t *testing.T) {
	s := newServer(t)
	var asked atomic.Int32
	s.subscribe = func(string) string {
		if asked.Add(1) == 1 {
			return `"error":{"code":100,"message":"internal server error","temporary":true}`
		}
		return `"subscribe":{}`
	}
	c, e := newClient(t, s.url())
	books := make(chan ramzinex.OrderBook, 8)
	must(t)(c.SubscribeOrderBook(11, func(b ramzinex.OrderBook) { books <- b }))
	conn := connect(t, c, s)
	receive(t, s.commands, "subscribe command")
	receive(t, s.commands, "second subscribe command")
	conn.send(push("orderbook:11", bookData, 1))
	receive(t, books, "order book")
	none(t, e.errors, "error")
}

// If a subscription expires, centrifuge-go v0.12.1 reports the missing token
// while holding the lock of the subscription, and so would block a handler that
// calls Unsubscribe. The exchange has not sent an expiry so far.
func TestExpiringSubscriptionDoesNotBlock(t *testing.T) {
	t.Parallel() // The shortest expiry is one second.
	s := newServer(t)
	s.subscribe = func(string) string { return `"subscribe":{"expires":true,"ttl":1}` }
	c, _ := newClient(t, s.url())
	expired, returned := make(chan struct{}), make(chan struct{})
	var sub *Subscription
	sub = must(t)(c.SubscribeOrderBook(11, func(ramzinex.OrderBook) {
		<-expired
		sub.Unsubscribe()
		close(returned)
	}))
	conn := connect(t, c, s)
	receive(t, s.commands, "subscribe command")
	conn.send(push("orderbook:11", bookData, 1))
	time.AfterFunc(1200*time.Millisecond, func() { close(expired) })
	receive(t, returned, "end of the handler")

	conn.send(`{}`) // The connection still works.
	for !reflect.DeepEqual(receive(t, s.commands, "pong"), command{}) {
	}
}

func TestExpiringConnection(t *testing.T) {
	t.Parallel()
	s := newServer(t)
	s.connect = `"connect":{"client":"29155c4a","expires":true,"ttl":1,"ping":25,"pong":true}`
	c, e := newClient(t, s.url())
	connect(t, c, s)
	if d := receive(t, e.disconnects, "OnDisconnect"); d.Reconnecting {
		t.Errorf("got %+v", d)
	}
	connect(t, c, s) // Connect starts over.
}

func TestRefusedByServer(t *testing.T) {
	s := newServer(t)
	c, e := newClient(t, s.url())
	conn := connect(t, c, s)
	conn.close(3500, "invalid token")
	equal(t, receive(t, e.disconnects, "OnDisconnect"), Disconnect{Code: 3500, Reason: "invalid token"})
	connect(t, c, s) // Connect starts over.
}

func TestConnectFailure(t *testing.T) {
	var up atomic.Bool
	real := newServer(t)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !up.Load() {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		real.serve(w, r)
	}))
	defer s.Close()
	c, e := newClient(t, "ws"+strings.TrimPrefix(s.URL, "http"))

	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	err := c.Connect(ctx)
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "bad handshake") {
		t.Errorf("got %v", err)
	}
	receive(t, e.errors, "OnError")

	up.Store(true)
	connect(t, c, real) // The client has kept trying.
}

// The reason for a failed first attempt must be part of the error, also if the
// server calls it temporary and the client keeps trying.
func TestConnectTemporaryError(t *testing.T) {
	s := newServer(t)
	s.connect = `"error":{"code":100,"message":"internal server error","temporary":true}`
	c, e := newClient(t, s.url())
	ctx, cancel := context.WithCancel(t.Context())
	result := make(chan error, 1)
	go func() { result <- c.Connect(ctx) }()
	if err := receive(t, e.errors, "OnError"); !strings.Contains(err.Error(), "internal server error") {
		t.Errorf("got %v", err)
	}
	cancel()
	if err := receive(t, result, "result of Connect"); !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "internal server error") {
		t.Errorf("got %v", err)
	}
	receive(t, s.conns, "connection")
	receive(t, s.conns, "second attempt")
	none(t, e.disconnects, "OnDisconnect")
}

func TestConnectRefused(t *testing.T) {
	s := newServer(t)
	s.connect = `"error":{"code":101,"message":"unauthorized"}`
	c, _ := newClient(t, s.url())
	ctx, cancel := context.WithTimeout(t.Context(), wait)
	defer cancel()
	if err := c.Connect(ctx); err == nil || ctx.Err() != nil || !strings.Contains(err.Error(), "unauthorized") {
		t.Errorf("got %v", err)
	}
}

// Connect and Close return at once if the server accepts the connection but
// never answers the handshake, or the connect command after it.
func TestSilentServer(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	s := newServer(t)
	s.connect = ""
	for name, url := range map[string]string{"handshake": "ws://" + listener.Addr().String(), "connect command": s.url()} {
		c, _ := newClient(t, url)
		ctx, cancel := context.WithTimeout(t.Context(), 40*time.Millisecond)
		start := time.Now()
		if err := c.Connect(ctx); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("%s: got %v", name, err)
		}
		cancel()
		result := make(chan error, 1)
		go func() { result <- c.Connect(context.Background()) }()
		c.Close()
		if err := receive(t, result, "result of Connect"); !errors.Is(err, ErrClosed) {
			t.Errorf("%s: got %v", name, err)
		}
		if took := time.Since(start); took > 2*time.Second { // The library's own limits are 5 and 10 seconds.
			t.Errorf("%s: took %v", name, took)
		}
	}
}

// A ping that is a little late does not end the connection.
func TestLatePing(t *testing.T) {
	t.Parallel()
	s := newServer(t)
	s.connect = `"connect":{"client":"29155c4a","ping":1,"pong":true}`
	c, e := newClient(t, s.url())
	connect(t, c, s)
	select {
	case d := <-e.disconnects:
		t.Errorf("got %+v", d)
	case <-time.After(1500 * time.Millisecond):
	}
}

func TestDialIgnoresProxy(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:2")
	addrs := make(chan string, 8)
	c, err := New(Options{URL: "ws://stream.example", Dial: func(_ context.Context, _, addr string) (net.Conn, error) {
		addrs <- addr
		return nil, errors.New("no network")
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	go func() { _ = c.Connect(context.Background()) }()
	if got := receive(t, addrs, "connection attempt"); got != "stream.example:80" {
		t.Errorf("dialed %s", got)
	}
}

func TestConnectCanceled(t *testing.T) {
	c, _ := newClient(t, newServer(t).url())
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := c.Connect(ctx); err != nil && !errors.Is(err, context.Canceled) {
		t.Errorf("got %v", err)
	}
}

func TestCloseDuringTraffic(t *testing.T) {
	s := newServer(t)
	warmUp := connectionGoroutines()
	for range 5 {
		c, _ := newClient(t, s.url())
		var closed atomic.Bool
		handled := make(chan struct{}, 4096)
		must(t)(c.SubscribeOrderBook(11, func(ramzinex.OrderBook) {
			if closed.Load() {
				t.Error("handler started after Close")
			}
			handled <- struct{}{}
			if len(handled) == 20 {
				c.Close() // From the handler. It must not deadlock.
				closed.Store(true)
			}
		}))
		conn := connect(t, c, s)
		// Close has sent an unsubscribe command in the round before.
		for receive(t, s.commands, "subscribe command").Subscribe == nil {
		}
		for i := range 200 {
			conn.send(push("orderbook:11", bookData, i+1))
		}
		waitFor(t, closed.Load)
		c.Close()
		if err := c.Connect(t.Context()); !errors.Is(err, ErrClosed) {
			t.Errorf("Connect after Close: got %v", err)
		}
		if _, err := c.SubscribeTrades(11, func([]ramzinex.Trade) {}); !errors.Is(err, ErrClosed) {
			t.Errorf("SubscribeTrades after Close: got %v", err)
		}
	}
	waitFor(t, func() bool { return connectionGoroutines() <= warmUp })
}

// Close must neither race with subscribe commands nor wait for a handler that
// subscribes or closes. The race detector checks the first.
func TestCloseDuringSubscribe(t *testing.T) {
	s := newServer(t)
	go func() {
		for { // The buffer would fill up.
			select {
			case <-s.commands:
			case <-s.conns:
			case <-t.Context().Done():
				return
			}
		}
	}()
	s.subscribe = func(channel string) string {
		return `"subscribe":{"recoverable":true,"epoch":"1","offset":7,"positioned":true,"publications":[{"offset":7,"data":` + bookData + `}]}`
	}
	for round := range 50 {
		var c *Client
		more := func(id int64) {
			sub, err := c.SubscribeTrades(id, func([]ramzinex.Trade) {})
			if err != nil && !errors.Is(err, ErrClosed) {
				t.Error(err)
			}
			if err == nil && id%2 == 0 {
				sub.Unsubscribe()
			}
		}
		c, err := New(Options{
			URL: s.url(), Dial: dialLoopback,
			OnConnect: func() { more(100) },
			OnError:   func(error) { more(101) }, // Trades cannot be read from a book.
		})
		if err != nil {
			t.Fatal(err)
		}
		must(t)(c.SubscribeOrderBook(1, func(ramzinex.OrderBook) {
			more(200)
			if round%2 == 0 {
				c.Close()
			}
		}))
		if err := c.Connect(t.Context()); err != nil && !errors.Is(err, ErrClosed) {
			t.Fatal(err)
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			var wg sync.WaitGroup
			for i := range 6 {
				wg.Go(func() { more(int64(i + 2)) })
			}
			wg.Go(c.Close)
			wg.Wait()
		}()
		receive(t, done, "end of Close")
	}
}

// A handler that subscribes while Close runs elsewhere gets ErrClosed.
func TestSubscribeInHandlerDuringClose(t *testing.T) {
	s := newServer(t)
	inHandler, closed, result := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	c, _ := newClient(t, s.url())
	must(t)(c.SubscribeOrderBook(11, func(ramzinex.OrderBook) {
		close(inHandler)
		<-closed
		_, err := c.SubscribeTrades(11, func([]ramzinex.Trade) {})
		result <- err
	}))
	conn := connect(t, c, s)
	receive(t, s.commands, "subscribe command")
	conn.send(push("orderbook:11", bookData, 1))
	receive(t, inHandler, "order book")
	go func() { c.Close(); close(closed) }() // Must not wait for the handler.
	if err := receive(t, result, "result of the handler"); !errors.Is(err, ErrClosed) {
		t.Errorf("got %v", err)
	}
}

// Unsubscribe may be called while a message waits for its turn.
func TestUnsubscribeWithMessageWaiting(t *testing.T) {
	s := newServer(t)
	inCallback, release := make(chan struct{}), make(chan struct{})
	c, err := New(Options{URL: s.url(), Dial: dialLoopback, OnError: func(error) { close(inCallback); <-release }})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	books := make(chan ramzinex.OrderBook, 1)
	sub := must(t)(c.SubscribeOrderBook(11, func(b ramzinex.OrderBook) { books <- b }))
	conn := connect(t, c, s)
	receive(t, s.commands, "subscribe command")
	go c.fail(errors.New("busy")) // As for a failed connection attempt.
	receive(t, inCallback, "OnError")
	conn.send(push("orderbook:11", bookData, 1))
	time.Sleep(30 * time.Millisecond) // Until the message waits.
	sub.Unsubscribe()
	close(release)
	none(t, books, "order book after Unsubscribe")
}

func TestFormattingHidesPassword(t *testing.T) {
	opts := Options{URL: "wss://user:hunter2@127.0.0.1/ws"}
	c, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	type bare Client
	invalid := Options{URL: "wss://user:hunter2@127.0.0.1:x"}
	query := Options{URL: "wss://127.0.0.1?token=hunter2"}
	for name, value := range map[string]any{
		"options": opts, "pointer": &opts, "invalid": invalid, "query": query, "client": c, "fields": (*bare)(c),
	} {
		text := fmt.Sprintf("%v %+v %#v", value, value, value)
		if name != "fields" { // Without the methods, as for a copy in a private field.
			text += fmt.Sprintf("%s %q %d", value, value, value)
			var log bytes.Buffer
			slog.New(slog.NewTextHandler(&log, nil)).Info("x", "value", value)
			slog.New(slog.NewJSONHandler(&log, nil)).Info("x", "value", value)
			text += log.String()
		}
		if strings.Contains(text, "hunter2") {
			t.Errorf("%s shows the password: %s", name, text)
		}
	}
	if got := fmt.Sprint(c); got != "stream.Client(wss://user:xxxxx@127.0.0.1/ws)" {
		t.Errorf("got %s", got)
	}
	if got := fmt.Sprint((*Client)(nil), Options{}); !strings.HasPrefix(got, "stream.Client(nil) {URL: ") {
		t.Errorf("got %s", got)
	}
}

// The library must not be closed while a callback that calls into it is running:
// it would wait for the callback while holding the lock the callback needs.
func TestCloseWhileCallbackRuns(t *testing.T) {
	before := connectionGoroutines()
	s := newServer(t)
	inCallback, closed, returned := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var c *Client
	c, err := New(Options{URL: s.url(), Dial: dialLoopback, OnDisconnect: func(Disconnect) {
		close(inCallback)
		<-closed
		time.Sleep(20 * time.Millisecond)
		_ = c.conn.State() // As in a call to Unsubscribe that began before Close.
		close(returned)
	}})
	if err != nil {
		t.Fatal(err)
	}
	connect(t, c, s).close(3500, "refused")
	receive(t, inCallback, "OnDisconnect")
	c.Close() // Does not wait for the callback.
	close(closed)
	receive(t, returned, "end of the callback")
	waitFor(t, func() bool { return connectionGoroutines() <= before })
}

func TestNoCallbackAfterClose(t *testing.T) {
	s := newServer(t)
	c, e := newClient(t, s.url())
	connect(t, c, s)
	receive(t, e.connects, "OnConnect")
	c.Close()
	none(t, e.disconnects, "OnDisconnect")
	none(t, e.errors, "error")
}

func TestCloseUnused(t *testing.T) {
	before := connectionGoroutines()
	c, err := New(Options{})
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	c.Close()
	waitFor(t, func() bool { return connectionGoroutines() <= before })
}

func TestCloseWhileConnecting(t *testing.T) {
	before := connectionGoroutines()
	dialing, ended := make(chan struct{}, 1), make(chan struct{}, 1)
	c, err := New(Options{URL: "ws://127.0.0.1:1", Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
		dialing <- struct{}{}
		<-ctx.Done() // Ends when the client is closed.
		ended <- struct{}{}
		return nil, ctx.Err()
	}})
	if err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() { result <- c.Connect(context.Background()) }()
	receive(t, dialing, "connection attempt")
	c.Close()
	receive(t, ended, "end of the connection attempt")
	if err := receive(t, result, "result of Connect"); !errors.Is(err, ErrClosed) {
		t.Errorf("got %v", err)
	}
	waitFor(t, func() bool { return connectionGoroutines() <= before })
}

// connectionGoroutines counts the goroutines that belong to clients.
func connectionGoroutines() int {
	buf := make([]byte, 1<<20)
	n := 0
	for g := range strings.SplitSeq(string(buf[:runtime.Stack(buf, true)]), "\n\n") {
		if strings.Contains(g, "centrifuge-go") {
			n++
		}
	}
	return n
}

func waitFor(t *testing.T, done func() bool) {
	t.Helper()
	// Some goroutines of the library live for 5 seconds after a command.
	for deadline := time.Now().Add(3 * wait); !done(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("condition not met")
		}
	}
}

func TestInvalidArguments(t *testing.T) {
	for _, u := range []string{"https://websocket.ramzinex.ir", "websocket.ramzinex.ir", "wss://", "ws://a/,ws://b/", "ws://%zz", "wss://a?", "wss://a/?b=c", "wss://a#", "wss://a/#b"} {
		if _, err := New(Options{URL: u}); err == nil {
			t.Errorf("%s: no error", u)
		}
	}
	c, _ := newClient(t, "ws://127.0.0.1:1")
	if _, err := c.SubscribeOrderBook(0, func(ramzinex.OrderBook) {}); err == nil {
		t.Error("pair ID 0: no error")
	}
	if _, err := c.SubscribeTrades(11, nil); err == nil {
		t.Error("nil handler: no error")
	}
}
