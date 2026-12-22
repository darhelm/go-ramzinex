package stream

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/centrifugal/centrifuge-go"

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
		sub.Unsubscribe() // From the handler.
		sub.Unsubscribe()
		first <- b // The channel is free only now, not when the server gets the command.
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
	var refusal *centrifuge.Error
	if err := receive(t, e.errors, "error"); !errors.As(err, &refusal) || refusal.Code != 103 || !strings.Contains(err.Error(), "orderbook:11") {
		t.Errorf("got %v", err)
	}
	none(t, e.errors, "second error for one refusal")
	s.subscribe = nil
	waitFor(t, func() bool { // The channel is free again.
		_, err := c.SubscribeOrderBook(11, func(ramzinex.OrderBook) {})
		return err == nil
	})
	for receive(t, s.commands, "subscribe command").Subscribe == nil {
	}
	conn.send(`{"push":{"channel":"orderbook:11","unsubscribe":{"code":2000,"reason":"gone"}}}`)
	if err := receive(t, e.errors, "error"); !strings.Contains(err.Error(), "gone") {
		t.Errorf("got %v", err)
	}
	none(t, e.errors, "second error")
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
	var refusal *centrifuge.Error
	if err := receive(t, e.errors, "error"); !errors.As(err, &refusal) || !refusal.Temporary || !strings.Contains(err.Error(), "orderbook:11") {
		t.Errorf("got %v", err)
	}
	receive(t, s.commands, "second subscribe command")
	conn.send(push("orderbook:11", bookData, 1))
	receive(t, books, "order book")
	none(t, e.errors, "error")
}

// A server may end a subscription with any code, or without one. That is always
// reported, once, and frees the channel.
func TestUnsubscribedByServer(t *testing.T) {
	for _, body := range []string{`{}`, `{"code":0,"reason":"gone"}`, `{"code":100,"reason":"internal server error"}`, `{"code":1999}`, `{"code":2000}`, `{"code":2499}`} {
		s := newServer(t)
		var asked atomic.Int32
		s.subscribe = func(string) string {
			if asked.Add(1) == 1 { // Its report must not hide the one for the end.
				return `"error":{"code":100,"message":"internal server error","temporary":true}`
			}
			return `"subscribe":{}`
		}
		c, e := newClient(t, s.url())
		books := make(chan ramzinex.OrderBook, 8)
		must(t)(c.SubscribeOrderBook(11, func(b ramzinex.OrderBook) { books <- b }))
		conn := connect(t, c, s)
		receive(t, e.errors, "temporary refusal")
		receive(t, s.commands, "subscribe command")
		receive(t, s.commands, "second subscribe command")
		conn.send(push("orderbook:11", bookData, 1))
		receive(t, books, "order book")
		conn.send(`{"push":{"channel":"orderbook:11","unsubscribe":` + body + `}}`)
		if err := receive(t, e.errors, "error"); !strings.Contains(err.Error(), "orderbook:11: subscription ended by the server") {
			t.Errorf("%s: got %v", body, err)
		}
		none(t, e.errors, "second error")
		waitFor(t, func() bool { // The channel is free again.
			_, err := c.SubscribeOrderBook(11, func(ramzinex.OrderBook) {})
			return err == nil
		})
		c.Close()
	}
}

// If the server cannot go on from any position, the subscription goes on with
// live messages only, and says so.
func TestUnrecoverablePosition(t *testing.T) {
	s := newServer(t)
	s.lost.Store(9)
	c, e := newClient(t, s.url())
	books := make(chan ramzinex.OrderBook, 8)
	sub := must(t)(c.SubscribeOrderBook(11, func(b ramzinex.OrderBook) { books <- b }))
	conn := connect(t, c, s)
	if err := receive(t, e.errors, "error"); !errors.Is(err, ErrMessagesLost) || !strings.Contains(err.Error(), "orderbook:11") {
		t.Errorf("got %v", err)
	}
	conn.send(push("orderbook:11", bookData, 10))
	receive(t, books, "order book")
	none(t, e.errors, "second error")
	if _, err := c.SubscribeOrderBook(11, func(ramzinex.OrderBook) {}); err == nil {
		t.Error("the channel is not taken")
	}

	// The same after a reconnection.
	s.lost.Store(12)
	_ = conn.ws.NetConn().Close()
	conn = receive(t, s.conns, "second connection")
	if err := receive(t, e.errors, "error after the reconnection"); !errors.Is(err, ErrMessagesLost) {
		t.Errorf("got %v", err)
	}
	conn.send(push("orderbook:11", bookData, 13))
	receive(t, books, "order book after the reconnection")

	// This time nothing was missed.
	s.lost.Store(13)
	_ = conn.ws.NetConn().Close()
	conn = receive(t, s.conns, "third connection")
	none(t, e.errors, "error without a loss")
	sub.Unsubscribe()
	conn.send(push("orderbook:11", bookData, 14))
	none(t, books, "order book after Unsubscribe")
	none(t, e.errors, "third error")
}

// The end of a subscription is reported even if it is refused for the moment.
func TestUnsubscribedWhileRefused(t *testing.T) {
	s := newServer(t)
	s.subscribe = func(string) string {
		return `"error":{"code":100,"message":"internal server error","temporary":true}`
	}
	c, e := newClient(t, s.url())
	must(t)(c.SubscribeOrderBook(11, func(ramzinex.OrderBook) {}))
	conn := connect(t, c, s)
	receive(t, e.errors, "refusal")
	conn.send(`{"push":{"channel":"orderbook:11","unsubscribe":{"code":2000,"reason":"gone"}}}`)
	for !strings.Contains(receive(t, e.errors, "error for the end").Error(), "gone") {
	}
	none(t, e.errors, "error after the end")
}

// A subscription that the user has ended does not start anew.
func TestNoRestartAfterUnsubscribe(t *testing.T) {
	c, e := newClient(t, "ws://127.0.0.1:1")
	sub := must(t)(c.SubscribeOrderBook(11, func(ramzinex.OrderBook) {}))
	sub.Unsubscribe()
	sub.restart(func([]byte) {}) // As the library may do at the same time.
	must(t)(c.SubscribeOrderBook(11, func(ramzinex.OrderBook) {}))
	none(t, e.errors, "error")
}

func TestRestartFails(t *testing.T) {
	c, e := newClient(t, "ws://127.0.0.1:1")
	sub := must(t)(c.SubscribeOrderBook(11, func(ramzinex.OrderBook) {}))
	must(t)(c.SubscribeOrderBook(12, func(ramzinex.OrderBook) {}))
	sub.channel = "orderbook:12" // As if someone else had taken the channel meanwhile.
	sub.restart(func([]byte) {})
	if err := receive(t, e.errors, "error"); !strings.Contains(err.Error(), "subscribe to orderbook:12") {
		t.Errorf("got %v", err)
	}
}

// The user may give up while the subscription starts anew.
func TestUnsubscribeDuringUnrecoverablePosition(t *testing.T) {
	s := newServer(t)
	s.lost.Store(9)
	go func() {
		for { // The buffer would fill up.
			select {
			case <-s.commands:
			case <-t.Context().Done():
				return
			}
		}
	}()
	c, e := newClient(t, s.url())
	connect(t, c, s)
	for i := range 40 {
		sub := must(t)(c.SubscribeOrderBook(int64(i+1), func(ramzinex.OrderBook) {}))
		time.Sleep(time.Duration(i%8) * 50 * time.Millisecond / 2) // The library waits up to 200 ms.
		sub.Unsubscribe()
		must(t)(c.SubscribeOrderBook(int64(i+1), func(ramzinex.OrderBook) {})).Unsubscribe()
	}
	for len(e.errors) > 0 {
		if err := <-e.errors; !errors.Is(err, ErrMessagesLost) {
			t.Error(err)
		}
	}
}

// After a reconnection, the server tells whether it could send what was missed.
func TestMessagesLost(t *testing.T) {
	for name, tt := range map[string]struct {
		reply string
		lost  bool
	}{
		"lost":           {`"epoch":"17","offset":9,"was_recovering":true`, true},
		"other epoch":    {`"epoch":"18","offset":6,"was_recovering":true`, true},
		"nothing missed": {`"epoch":"17","offset":6,"was_recovering":true`, false},
		"recovered":      {`"epoch":"17","offset":9,"was_recovering":true,"recovered":true,"publications":[{"data":` + bookData + `,"offset":9}]`, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newServer(t)
			var asked atomic.Int32
			s.subscribe = func(string) string {
				if asked.Add(1) == 1 { // Nothing can be lost at the start.
					return `"subscribe":{"recoverable":true,"positioned":true,"epoch":"17","offset":5,"was_recovering":true}`
				}
				return `"subscribe":{"recoverable":true,"positioned":true,` + tt.reply + `}`
			}
			c, e := newClient(t, s.url())
			books := make(chan ramzinex.OrderBook, 8)
			must(t)(c.SubscribeOrderBook(11, func(b ramzinex.OrderBook) { books <- b }))
			conn := connect(t, c, s)
			receive(t, s.commands, "subscribe command")
			conn.send(push("orderbook:11", bookData, 6))
			receive(t, books, "order book")
			none(t, e.errors, "error")
			_ = conn.ws.NetConn().Close()
			conn = receive(t, s.conns, "second connection")
			if tt.lost {
				if err := receive(t, e.errors, "error"); !errors.Is(err, ErrMessagesLost) || !strings.Contains(err.Error(), "orderbook:11") {
					t.Errorf("got %v", err)
				}
			}
			receive(t, s.commands, "second subscribe command")
			conn.send(push("orderbook:11", bookData, 10))
			receive(t, books, "order book after the reconnection")
			none(t, e.errors, "error")
		})
	}
}

// A server may end the connection without a code.
func TestDisconnectWithoutCode(t *testing.T) {
	for name, end := range map[string]func(*serverConn){
		"push":  func(c *serverConn) { c.send(`{"push":{"disconnect":{"reason":"bye"}}}`) },
		"close": func(c *serverConn) { c.close(3001, `{"reason":"bye","reconnect":true}`) },
	} {
		t.Run(name, func(t *testing.T) {
			s := newServer(t)
			var down atomic.Bool
			s.hangUp = func(c *serverConn) bool { return down.Load() }
			c, e := newClient(t, s.url())
			conn := connect(t, c, s)
			receive(t, e.connects, "OnConnect")
			none(t, e.disconnects, "OnDisconnect")
			down.Store(true)
			end(conn)
			if d := receive(t, e.disconnects, "OnDisconnect"); d != (Disconnect{Reason: "bye", Reconnecting: true}) {
				t.Errorf("got %+v", d)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
			defer cancel()
			if err := c.Connect(ctx); !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("Connect returned %v while disconnected", err)
			}
			down.Store(false)
			connect(t, c, s)
			receive(t, e.connects, "second OnConnect")
			none(t, e.disconnects, "second OnDisconnect")
		})
	}
}

// The exchange has not sent an expiry so far. If it does, the missing token must
// not block a handler that calls Unsubscribe.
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

func TestUnsubscribeInOnError(t *testing.T) {
	t.Parallel()
	s := newServer(t)
	s.subscribe = func(string) string { return `"subscribe":{"expires":true,"ttl":1}` }
	var sub atomic.Pointer[Subscription]
	returned := make(chan error, 8)
	c, err := New(Options{URL: s.url(), Dial: dialLoopback, OnError: func(err error) {
		sub.Load().Unsubscribe()
		returned <- err
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	sub.Store(must(t)(c.SubscribeOrderBook(11, func(ramzinex.OrderBook) {})))
	conn := connect(t, c, s)
	receive(t, s.commands, "subscribe command")
	receive(t, returned, "end of OnError")
	if cmd := receive(t, s.commands, "unsubscribe command"); cmd.Unsubscribe == nil {
		t.Errorf("got %+v", cmd)
	}
	conn.send(`{}`) // The connection still works.
	receive(t, s.commands, "pong")
	none(t, returned, "second error")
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
	for range 2 { // One error for each attempt.
		if err := receive(t, e.errors, "next OnError"); errors.Is(err, errNotAccepted) {
			t.Errorf("got %v", err)
		}
	}
	none(t, e.disconnects, "OnDisconnect")
}

// After a connection is lost, Connect waits for the next one.
func TestConnectWhileReconnecting(t *testing.T) {
	s := newServer(t)
	var down atomic.Bool
	c, err := New(Options{URL: s.url(), Dial: func(ctx context.Context, network, addr string) (net.Conn, error) {
		if down.Load() {
			return nil, errors.New("no network")
		}
		return dialLoopback(ctx, network, addr)
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	conn := connect(t, c, s)
	down.Store(true)
	_ = conn.ws.NetConn().Close()
	waitFor(t, func() bool {
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
		defer cancel()
		err := c.Connect(ctx)
		return errors.Is(err, context.DeadlineExceeded) && strings.Contains(err.Error(), "no network")
	})
	down.Store(false)
	connect(t, c, s)
}

// hangUps are ways to end a connection before it is accepted, after which the
// client tries again.
var hangUps = map[string]func(*serverConn){
	"dropped":    func(c *serverConn) { _ = c.ws.NetConn().Close() },
	"close 3005": func(c *serverConn) { c.close(3005, "again") },
	"close 1011": func(c *serverConn) { c.close(1011, "internal error") },
	"push 3001":  func(c *serverConn) { c.send(`{"push":{"disconnect":{"code":3001,"reason":"shutdown"}}}`) },
	"push":       func(c *serverConn) { c.send(`{"push":{"disconnect":{}}}`) },
}

// A server may accept the WebSocket and end it before it answers. Every such
// attempt is reported once, and Connect names the reason.
func TestHangUpBeforeAnswer(t *testing.T) {
	for name, hangUp := range hangUps {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newServer(t)
			var attempts atomic.Int32
			s.hangUp = func(c *serverConn) bool {
				if attempts.Add(1) > 2 {
					return false
				}
				hangUp(c)
				return true
			}
			c, e := newClient(t, s.url())
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			result := make(chan error, 1)
			go func() { result <- c.Connect(ctx) }()
			if err := receive(t, e.errors, "OnError"); !errors.Is(err, errNotAccepted) {
				t.Errorf("got %v", err)
			}
			cancel()
			if err := receive(t, result, "result of Connect"); !errors.Is(err, errNotAccepted) || !errors.Is(err, context.Canceled) {
				t.Errorf("Connect returned %v", err)
			}
			connect(t, c, s)
			if err := receive(t, e.errors, "second OnError"); !errors.Is(err, errNotAccepted) {
				t.Errorf("got %v", err)
			}
			none(t, e.errors, "third error for two attempts")
			none(t, e.disconnects, "OnDisconnect")
		})
	}
}

func TestHangUpDuringReconnection(t *testing.T) {
	for name, hangUp := range hangUps {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newServer(t)
			var attempts atomic.Int32
			s.hangUp = func(c *serverConn) bool {
				if attempts.Add(1) != 2 {
					return false
				}
				hangUp(c)
				return true
			}
			c, e := newClient(t, s.url())
			conn := connect(t, c, s)
			receive(t, e.connects, "OnConnect")
			none(t, e.errors, "error")
			_ = conn.ws.NetConn().Close()
			receive(t, e.disconnects, "OnDisconnect")
			if err := receive(t, e.errors, "OnError"); !errors.Is(err, errNotAccepted) {
				t.Errorf("got %v", err)
			}
			receive(t, e.connects, "second OnConnect")
			none(t, e.errors, "second error for one attempt")
			none(t, e.disconnects, "second OnDisconnect")
		})
	}
}

// A close code that forbids another attempt ends Connect.
func TestHangUpForGood(t *testing.T) {
	s := newServer(t)
	s.hangUp = func(c *serverConn) bool { c.close(3500, "invalid token"); return true }
	c, e := newClient(t, s.url())
	ctx, cancel := context.WithTimeout(t.Context(), wait)
	defer cancel()
	var cause *centrifuge.Error
	if err := c.Connect(ctx); ctx.Err() != nil || !errors.As(err, &cause) || cause.Code != 3500 {
		t.Errorf("got %v", err)
	}
	receive(t, e.disconnects, "OnDisconnect")
	none(t, e.errors, "error")
}

// The reports of attempts that were not accepted follow the same rules as other
// callbacks: they wait for a running handler, and may end the client.
func TestHangUpCallbacks(t *testing.T) {
	s := newServer(t)
	s.hangUp = func(c *serverConn) bool { hangUps["dropped"](c); return true }
	for _, end := range []string{"Close", "Unsubscribe", "Connect"} {
		var c *Client
		var sub *Subscription
		done := make(chan struct{}, 8)
		c, err := New(Options{URL: s.url(), Dial: dialLoopback, OnError: func(error) {
			switch end {
			case "Close":
				c.Close()
			case "Unsubscribe":
				sub.Unsubscribe()
			case "Connect": // It cannot succeed from here, but must end with its context.
				ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
				defer cancel()
				if err := c.Connect(ctx); err == nil {
					t.Error("Connect succeeded")
				}
			}
			done <- struct{}{}
		}})
		if err != nil {
			t.Fatal(err)
		}
		sub = must(t)(c.SubscribeOrderBook(11, func(ramzinex.OrderBook) {}))
		go func() { _ = c.Connect(t.Context()) }()
		receive(t, done, "end of OnError with "+end)
		if end == "Close" {
			time.Sleep(300 * time.Millisecond) // Longer than the first delays.
			none(t, done, "OnError after Close")
		} else {
			receive(t, done, "next OnError with "+end)
		}
		c.Close()
	}

	// While a handler runs, the report waits, and Close drops it.
	c, e := newClient(t, s.url())
	inHandler, release := make(chan struct{}), make(chan struct{})
	c.queue.add(call{f: func() { close(inHandler); <-release }})
	receive(t, inHandler, "handler")
	go func() { _ = c.Connect(t.Context()) }()
	time.Sleep(500 * time.Millisecond)
	none(t, e.errors, "OnError while a handler runs")
	c.Close()
	close(release)
	none(t, e.errors, "OnError after Close")
}

// Connect names only a cause of the attempts since the last connection.
func TestOldCauseIsForgotten(t *testing.T) {
	s := newServer(t)
	var dials atomic.Int32
	c, err := New(Options{URL: s.url(), Dial: func(ctx context.Context, network, addr string) (net.Conn, error) {
		switch dials.Add(1) {
		case 1:
			return nil, errors.New("old cause")
		case 2:
			return dialLoopback(ctx, network, addr)
		}
		<-ctx.Done()
		return nil, ctx.Err()
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	conn := connect(t, c, s)
	_ = conn.ws.NetConn().Close()
	waitFor(t, func() bool { return dials.Load() == 3 })
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if err := c.Connect(ctx); !errors.Is(err, context.DeadlineExceeded) || strings.Contains(err.Error(), "last attempt") {
		t.Errorf("got %v", err)
	}
}

func TestConnectRefused(t *testing.T) {
	s := newServer(t)
	s.connect = `"error":{"code":101,"message":"unauthorized"}`
	c, _ := newClient(t, s.url())
	ctx, cancel := context.WithTimeout(t.Context(), wait)
	defer cancel()
	var refusal *centrifuge.Error
	if err := c.Connect(ctx); ctx.Err() != nil || !errors.As(err, &refusal) || refusal.Code != 101 || refusal.Message != "unauthorized" {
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

// Close ends a connection on which the server never answers the handshake.
func TestCloseDuringHandshake(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	c, _ := newClient(t, "ws://"+listener.Addr().String())
	go func() { _ = c.Connect(context.Background()) }()
	conn, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.Read(make([]byte, 16)); err != nil { // The handshake has begun.
		t.Fatal(err)
	}
	c.Close()
	_ = conn.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := io.Copy(io.Discard, conn); errors.Is(err, os.ErrDeadlineExceeded) {
		t.Error("the connection is still open")
	}
}

// A dial that ends after Close does not leave a connection behind.
func TestCloseDuringDial(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0") // Never answers.
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	var closed atomic.Bool
	dialing, release := make(chan struct{}), make(chan struct{})
	c, err := New(Options{URL: "ws://" + listener.Addr().String(), Dial: func(_ context.Context, network, addr string) (net.Conn, error) {
		close(dialing)
		<-release
		conn, err := dialLoopback(context.Background(), network, addr) // It ignores its context.
		return closeRecorder{conn, &closed}, err
	}})
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = c.Connect(context.Background()) }()
	receive(t, dialing, "dial")
	c.Close()
	close(release)
	start := time.Now()
	waitFor(t, closed.Load)
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("took %v", took)
	}
}

// A connection on which the announced pings do not come is replaced.
func TestMissingPings(t *testing.T) {
	t.Parallel()
	s := newServer(t)
	s.connect = `"connect":{"client":"29155c4a","ping":1,"pong":true}`
	c, e := newClient(t, s.url())
	connect(t, c, s)
	select {
	case d := <-e.disconnects:
		if !d.Reconnecting {
			t.Errorf("got %+v", d)
		}
	case <-time.After(15 * time.Second): // One second, and ten that the library allows.
		t.Fatal("the connection was kept")
	}
	receive(t, s.conns, "second connection")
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

// TestMain sets a proxy that does not exist. net/http reads the environment only
// once, and never uses a proxy for loopback addresses.
func TestMain(m *testing.M) {
	_ = os.Setenv("HTTP_PROXY", "http://127.0.0.1:2")
	os.Exit(m.Run())
}

func TestDialIgnoresProxy(t *testing.T) {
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
		var once sync.Once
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
			OnError:   func(error) { once.Do(func() { more(101) }) }, // Trades cannot be read from a book.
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

// A message that waits for its turn is dropped by Unsubscribe and by Close.
func TestNoHandlerWhileMessageWaits(t *testing.T) {
	run := func(name, data string, end func(*Client, *Subscription)) {
		s := newServer(t)
		inCallback, release := make(chan error, 8), make(chan struct{})
		c, err := New(Options{URL: s.url(), Dial: dialLoopback, OnError: func(err error) { inCallback <- err; <-release }})
		if err != nil {
			t.Fatal(err)
		}
		books := make(chan ramzinex.OrderBook, 1)
		sub := must(t)(c.SubscribeOrderBook(11, func(b ramzinex.OrderBook) { books <- b }))
		must(t)(c.SubscribeTrades(12, func([]ramzinex.Trade) {}))
		conn := connect(t, c, s)
		receive(t, s.commands, "subscribe command")
		receive(t, s.commands, "subscribe command")
		conn.send(`{"push":{"channel":"last-trades:12","unsubscribe":{"code":2000,"reason":"gone"}}}` + "\n" + push("orderbook:11", data, 1))
		receive(t, inCallback, "OnError")
		time.Sleep(30 * time.Millisecond) // Until the message waits.
		end(c, sub)
		close(release)
		none(t, books, "order book after "+name)
		none(t, inCallback, "error after "+name)
		c.Close()
	}
	for _, data := range []string{bookData, `{}`} { // Readable and not.
		run("Unsubscribe", data, func(_ *Client, sub *Subscription) { sub.Unsubscribe() })
		run("Close", data, func(c *Client, _ *Subscription) { c.Close() })
	}
}

func TestSubscribeAfterClose(t *testing.T) {
	for range 50 { // The library is closed in the background.
		c, err := New(Options{})
		if err != nil {
			t.Fatal(err)
		}
		c.Close()
		if _, err := c.SubscribeTrades(11, func([]ramzinex.Trade) {}); !errors.Is(err, ErrClosed) {
			t.Fatalf("got %v", err)
		}
	}
	// As if Close was called while SubscribeTrades runs.
	c, _ := newClient(t, "ws://127.0.0.1:1")
	c.conn().Close()
	if _, err := c.SubscribeTrades(11, func([]ramzinex.Trade) {}); !errors.Is(err, ErrClosed) {
		t.Errorf("got %v", err)
	}
}

// All callbacks and handlers of a client run one at a time.
func TestCallbacksDoNotOverlap(t *testing.T) {
	s := newServer(t)
	var running atomic.Int32
	var count int // Without a lock: the race detector checks the promise.
	calls := make(chan string, 1024)
	call := func(name string) {
		if running.Add(1) != 1 {
			t.Error("callbacks overlap")
		}
		count++
		time.Sleep(time.Millisecond)
		running.Add(-1)
		calls <- name
	}
	dials := 0
	c, err := New(Options{
		URL: s.url(),
		Dial: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if dials++; dials%2 == 1 {
				return nil, errors.New("no network")
			}
			return dialLoopback(ctx, network, addr)
		},
		OnConnect:    func() { call("connect") },
		OnDisconnect: func(Disconnect) { call("disconnect") },
		OnError:      func(error) { call("error") },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	must(t)(c.SubscribeOrderBook(11, func(ramzinex.OrderBook) { call("book") }))
	must(t)(c.SubscribeTrades(11, func([]ramzinex.Trade) { call("trades") }))
	conn := connect(t, c, s)
	seen := map[string]int{}
	for round := range 2 {
		receive(t, s.commands, "subscribe command")
		receive(t, s.commands, "subscribe command")
		for i := range 10 {
			conn.send(push("orderbook:11", bookData, i+1) + "\n" + push("last-trades:11", tradesData, i+1) + "\n" + push("last-trades:11", `{}`, i+1))
		}
		for i := 0; i < 30; {
			name := receive(t, calls, "call")
			seen[name]++
			if name == "book" || name == "trades" || name == "error" {
				i++
			}
		}
		if round == 0 {
			_ = conn.ws.NetConn().Close()
			conn = receive(t, s.conns, "second connection")
		}
	}
	for name, least := range map[string]int{"connect": 1, "disconnect": 1, "error": 20, "book": 19, "trades": 19} {
		if seen[name] < least {
			t.Errorf("%s: %d calls, want at least %d", name, seen[name], least)
		}
	}
}

// The connection may drop while subscribe commands and pongs are sent.
func TestDropDuringTraffic(t *testing.T) {
	s := newServer(t)
	c, e := newClient(t, s.url())
	go func() {
		for {
			select {
			case <-e.connects:
			case <-e.disconnects:
			case <-e.errors:
			case <-t.Context().Done():
				return
			}
		}
	}()
	books := make(chan ramzinex.OrderBook, 1024)
	must(t)(c.SubscribeOrderBook(1000, func(b ramzinex.OrderBook) { books <- b }))
	conn := connect(t, c, s)
	for round := range 4 {
		var wg sync.WaitGroup
		for i := range 8 {
			wg.Go(func() {
				sub, err := c.SubscribeTrades(int64(round*8+i+1), func([]ramzinex.Trade) {})
				if err != nil {
					t.Error(err)
				} else if i%2 == 0 {
					sub.Unsubscribe()
				}
			})
		}
		wg.Go(func() {
			for range 5 {
				conn.send(`{}`)
			}
			_ = conn.ws.NetConn().Close()
		})
		wg.Wait()
		conn = receive(t, s.conns, "new connection")
	}
	// The first subscription has survived.
	waitFor(t, func() bool {
		conn.send(push("orderbook:1000", bookData, 1))
		return len(books) > 0
	})
}

type closeRecorder struct {
	net.Conn
	closed *atomic.Bool
}

func (c closeRecorder) Close() error {
	c.closed.Store(true)
	return c.Conn.Close()
}

// The connection is closed when Close returns, even if a handler is running, so
// that a program can exit right after it.
func TestCloseEndsConnection(t *testing.T) {
	s := newServer(t)
	var closed atomic.Bool
	inHandler, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	c, err := New(Options{URL: s.url(), Dial: func(ctx context.Context, network, addr string) (net.Conn, error) {
		conn, err := dialLoopback(ctx, network, addr)
		return closeRecorder{conn, &closed}, err
	}})
	if err != nil {
		t.Fatal(err)
	}
	must(t)(c.SubscribeOrderBook(11, func(ramzinex.OrderBook) { close(inHandler); <-release }))
	conn := connect(t, c, s)
	receive(t, s.commands, "subscribe command")
	conn.send(push("orderbook:11", bookData, 1))
	receive(t, inHandler, "order book")
	c.Close()
	if !closed.Load() {
		t.Error("the connection is still open")
	}
}

// The reason for a failed dial reaches both OnError and the caller of Connect.
func TestDialError(t *testing.T) {
	failed := make(chan error, 64)
	c, err := New(Options{
		URL:     "ws://127.0.0.1:1",
		Dial:    func(context.Context, string, string) (net.Conn, error) { return nil, errors.New("no network") },
		OnError: func(err error) { failed <- err },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	ctx, cancel := context.WithCancel(t.Context())
	result := make(chan error, 1)
	go func() { result <- c.Connect(ctx) }()
	var cause centrifuge.TransportError
	if err := receive(t, failed, "OnError"); !errors.As(err, &cause) || !strings.Contains(err.Error(), "no network") {
		t.Errorf("OnError got %v", err)
	}
	cancel()
	if err := receive(t, result, "result of Connect"); !errors.As(err, &cause) || !errors.Is(err, context.Canceled) {
		t.Errorf("Connect returned %v", err)
	}
}

// The handshake may take longer than a second.
func TestSlowHandshake(t *testing.T) {
	t.Parallel()
	real := newServer(t)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(1200 * time.Millisecond)
		real.serve(w, r)
	}))
	defer s.Close()
	c, e := newClient(t, "ws"+strings.TrimPrefix(s.URL, "http"))
	connect(t, c, real)
	none(t, e.errors, "error")
}

func TestFormattingHidesPassword(t *testing.T) {
	opts := Options{URL: "wss://user:hunter2@127.0.0.1/ws"}
	c, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	type bare Client
	full := opts
	full.Dial, full.OnConnect = dialLoopback, func() {}
	type holder struct {
		O Options
		P *Options
		C *Client
	}
	invalid := Options{URL: "wss://user:hunter2@127.0.0.1:x"}
	query := Options{URL: "wss://127.0.0.1?token=hunter2"}
	for name, value := range map[string]any{
		"options": opts, "pointer": &opts, "invalid": invalid, "query": query, "client": c, "fields": (*bare)(c),
		"no scheme": Options{URL: "user:hunter2@127.0.0.1"}, "token": Options{URL: "wss://hunter2@127.0.0.1/hunter2#hunter2"},
		"subscription": must(t)(c.SubscribeTrades(11, func([]ramzinex.Trade) {})), "with functions": full, "in a struct": holder{full, &full, c},
	} {
		text := fmt.Sprintf("%v %+v %#v %s %q %x %d %t", value, value, value, value, value, value, value, value)
		if name != "fields" { // Without the methods, as for a copy in a private field.
			var log bytes.Buffer
			slog.New(slog.NewTextHandler(&log, nil)).Info("x", "value", value)
			slog.New(slog.NewJSONHandler(&log, nil)).Info("x", "value", value)
			data, err := json.Marshal(value)
			if err != nil || strings.Contains(log.String(), "ERROR") {
				t.Errorf("%s: %v, %s", name, err, log.String())
			}
			text += log.String() + string(data)
		}
		if strings.Contains(text, "hunter2") || strings.Contains(text, fmt.Sprintf("%x", "hunter2")) {
			t.Errorf("%s shows the password: %s", name, text)
		}
	}
	var read Options
	if err := json.Unmarshal([]byte(`{"URL":"wss://a:b@c.test"}`), &read); err != nil || read.URL != "wss://a:b@c.test" {
		t.Errorf("read %q, %v", read.URL, err)
	}
	if got := fmt.Sprint(c); got != "stream.Client(wss://127.0.0.1/[redacted])" {
		t.Errorf("got %s", got)
	}
	if got := fmt.Sprint((*Client)(nil), Options{}); !strings.HasPrefix(got, "stream.Client(nil) {URL: ") {
		t.Errorf("got %s", got)
	}
}

// Close must not block a callback that is running, nor wait for it.
func TestCloseWhileCallbackRuns(t *testing.T) {
	before := connectionGoroutines()
	s := newServer(t)
	inCallback, closed, returned := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var sub *Subscription
	c, err := New(Options{URL: s.url(), Dial: dialLoopback, OnDisconnect: func(Disconnect) {
		close(inCallback)
		<-closed
		time.Sleep(20 * time.Millisecond) // Until the library is closing too.
		sub.Unsubscribe()
		close(returned)
	}})
	if err != nil {
		t.Fatal(err)
	}
	sub = must(t)(c.SubscribeOrderBook(11, func(ramzinex.OrderBook) {}))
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
	const n = 20
	for range n {
		c, err := New(Options{})
		if err != nil {
			t.Fatal(err)
		}
		c.Close()
		c.Close()
	}
	// More would be left if clients kept theirs. Other tests may leave a few.
	waitFor(t, func() bool { return connectionGoroutines() < n })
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
		if strings.Contains(g, "centrifuge-go") || strings.Contains(g, "(*queue).run") {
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
	for _, u := range []string{"https://websocket.ramzinex.ir", "WSS://websocket.ramzinex.ir", "websocket.ramzinex.ir", "wss://", "ws://a/,ws://b/", "ws://%zz", "wss://a?", "wss://a/?b=c", "wss://a#", "wss://a/#b", "wss://a/[redacted]"} {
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
