package stream

import (
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/darhelm/go-ramzinex"
)

// snapshot answers a subscription with the latest message.
func snapshot(string) string {
	return `"subscribe":{"recoverable":true,"positioned":true,"epoch":"17","offset":5,"was_recovering":true,"recovered":true,"publications":[{"data":` + bookData + `,"offset":5}]}`
}

// Handlers that together take longer than the server's answers may take do not
// disturb the connection.
func TestSlowHandlers(t *testing.T) {
	const channels = 30
	for name, slow := range map[string]func(call int32){
		"all": func(int32) { time.Sleep(200 * time.Millisecond) },
		"one": func(call int32) {
			if call == 1 {
				time.Sleep(6 * time.Second)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newServer(t)
			s.subscribe = snapshot
			c, e := newClient(t, s.url())
			var calls, ended atomic.Int32
			var got [channels]atomic.Int32
			for i := range channels {
				must(t)(c.SubscribeOrderBook(int64(i+1), func(ramzinex.OrderBook) {
					slow(calls.Add(1))
					got[i].Add(1)
					ended.Add(1)
				}))
			}
			connect(t, c, s)
			waitFor(t, func() bool { return ended.Load() >= channels || len(e.disconnects) > 0 })
			none(t, e.disconnects, "OnDisconnect")
			none(t, e.errors, "error")
			for i := range got {
				if n := got[i].Load(); n != 1 {
					t.Errorf("channel %d got %d books", i+1, n)
				}
			}
			none(t, s.conns, "second connection")
		})
	}
}

// blocked returns a queue whose first call waits for release.
func blocked(t *testing.T, limit int) (q *queue, release chan struct{}) {
	q, release = newQueue(), make(chan struct{})
	q.limit = limit
	started := make(chan struct{})
	q.add(call{f: func() { close(started); <-release }})
	receive(t, started, "first call")
	return q, release
}

// addLate adds a message to a full queue and returns when it waits for room.
func addLate(t *testing.T, q *queue, sub *Subscription, f func()) (added chan struct{}) {
	added = make(chan struct{})
	go func() {
		q.add(call{f: f, sub: sub, message: true})
		close(added)
	}()
	none(t, added, "room in a full queue")
	return added
}

func TestQueueLimit(t *testing.T) {
	q, release := blocked(t, 2)
	got := make(chan int, 8)
	message := func(i int) call { return call{f: func() { got <- i }, message: true} }
	q.add(message(1))
	q.add(message(2))
	added := addLate(t, q, nil, func() { got <- 4 })
	event := message(3)
	event.message = false
	q.add(event) // Never waits.
	close(release)
	receive(t, added, "room")
	order := []int{receive(t, got, "call"), receive(t, got, "call"), receive(t, got, "call"), receive(t, got, "call")}
	slices.Sort(order[2:]) // There may be room before or after the event.
	if !slices.Equal(order, []int{1, 2, 3, 4}) {
		t.Errorf("got %v", order)
	}
	waitFor(t, func() bool { // Without calls there is no goroutine.
		q.mu.Lock()
		defer q.mu.Unlock()
		return !q.running && q.messages == 0
	})
}

// Close and Unsubscribe drop what waits, and release a message without room.
func TestQueueEnd(t *testing.T) {
	for _, name := range []string{"close", "end"} {
		q, release := blocked(t, 1)
		sub, other := &Subscription{}, make(chan struct{}, 1)
		late := func() { t.Errorf("%s: a call was started", name) }
		q.add(call{f: late, sub: sub, message: true})
		q.add(call{f: late, sub: sub})
		added := addLate(t, q, sub, late)
		if name == "close" {
			q.close()
		} else {
			q.end(sub)
			q.add(call{f: func() { other <- struct{}{} }}) // Not affected.
		}
		receive(t, added, "release")
		q.add(call{f: late, sub: sub})
		close(release)
		if name == "end" {
			receive(t, other, "other call")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// While the handlers are busy and the queue is full, the client can be closed,
// also from a handler, and then nothing is left.
func TestCloseWithFullQueue(t *testing.T) {
	before := connectionGoroutines()
	for _, inside := range []bool{false, true} {
		s := newServer(t)
		c, _ := newClient(t, s.url())
		c.queue.limit = 3
		inHandler, release := make(chan struct{}), make(chan struct{})
		var calls atomic.Int32
		must(t)(c.SubscribeOrderBook(11, func(ramzinex.OrderBook) {
			if calls.Add(1) > 1 {
				t.Error("handler started after Close")
				return
			}
			close(inHandler)
			<-release
			if inside {
				c.Close()
			}
		}))
		conn := connect(t, c, s)
		receive(t, s.commands, "subscribe command")
		for i := range 20 {
			conn.send(push("orderbook:11", bookData, i+1))
		}
		receive(t, inHandler, "order book")
		waitFor(t, func() bool {
			c.queue.mu.Lock()
			defer c.queue.mu.Unlock()
			return c.queue.messages == 3
		})
		if !inside {
			c.Close()
		}
		close(release)
	}
	waitFor(t, func() bool { return connectionGoroutines() <= before })
}

// Messages that cannot be read count too.
func TestUnreadableMessagesAreLimited(t *testing.T) {
	s := newServer(t)
	inCallback, release := make(chan struct{}, 64), make(chan struct{})
	c, err := New(Options{URL: s.url(), Dial: dialLoopback, OnError: func(error) { inCallback <- struct{}{}; <-release }})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	defer close(release)
	c.queue.limit = 3
	must(t)(c.SubscribeOrderBook(11, func(ramzinex.OrderBook) {}))
	conn := connect(t, c, s)
	receive(t, s.commands, "subscribe command")
	for i := range 20 {
		conn.send(push("orderbook:11", `{}`, i+1))
	}
	receive(t, inCallback, "OnError")
	time.Sleep(30 * time.Millisecond)
	c.queue.mu.Lock()
	defer c.queue.mu.Unlock()
	if n := len(c.queue.calls); n != 3 {
		t.Errorf("%d calls wait", n)
	}
}

// A handler may wait for a connection.
func TestConnectInHandler(t *testing.T) {
	s := newServer(t)
	result := make(chan error, 8)
	var c *Client
	c, err := New(Options{URL: s.url(), Dial: dialLoopback, OnDisconnect: func(Disconnect) { result <- c.Connect(t.Context()) }})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	must(t)(c.SubscribeOrderBook(11, func(ramzinex.OrderBook) {}))
	conn := connect(t, c, s)
	receive(t, s.commands, "subscribe command")
	for _, code := range []int{3005, 3500} { // The second one stops the client.
		conn.close(code, "bye")
		if err := receive(t, result, "result of Connect"); err != nil {
			t.Error(err)
		}
		conn = receive(t, s.conns, "connection")
		if cmd := receive(t, s.commands, "subscribe command"); cmd.Subscribe == nil {
			t.Errorf("got %+v", cmd)
		}
	}
}

// After Unsubscribe or Close has returned, no handler starts. One that was
// started just before may still run.
func TestNothingStartsAfterEnd(t *testing.T) {
	s := newServer(t)
	s.subscribe = snapshot
	for round := range 60 {
		c, _ := newClient(t, s.url())
		var calls atomic.Int32
		sub := must(t)(c.SubscribeOrderBook(11, func(ramzinex.OrderBook) { calls.Add(1) }))
		conn := connect(t, c, s)
		var wg sync.WaitGroup
		wg.Go(func() {
			conn.send(strings.Repeat(push("orderbook:11", bookData, 6)+"\n", 200))
		})
		waitFor(t, func() bool { return calls.Load() > 0 })
		if round%2 == 0 {
			c.Close()
		} else {
			sub.Unsubscribe()
		}
		n := calls.Load()
		wg.Wait()
		time.Sleep(2 * time.Millisecond)
		if late := calls.Load() - n; late > 1 {
			t.Fatalf("round %d: %d handlers started", round, late)
		}
		c.Close()
		for len(s.commands) > 0 {
			<-s.commands
		}
	}
}

// A handler can end its goroutine, for example with t.Fatal.
func TestHandlerThatEndsItsGoroutine(t *testing.T) {
	q, done := newQueue(), make(chan struct{})
	q.add(call{f: runtime.Goexit})
	q.add(call{f: func() { close(done) }})
	receive(t, done, "next call")
}

// Close ends the queue even if another Close is still at work.
func TestSecondClose(t *testing.T) {
	c, _ := newClient(t, "ws://127.0.0.1:1")
	c.setState(closed, nil) // The other one is here.
	c.Close()
	c.queue.mu.Lock()
	defer c.queue.mu.Unlock()
	if !c.queue.closed {
		t.Error("handlers can start after Close has returned")
	}
}
