package stream

import (
	"encoding/json"
	"errors"
	"fmt"
	"sync"

	"github.com/centrifugal/centrifuge-go"

	"github.com/darhelm/go-ramzinex"
	"github.com/darhelm/go-ramzinex/internal/wire"
)

// Subscription is one subscribed channel.
type Subscription struct {
	client  *Client
	channel string
	ended   bool // Unsubscribe was called. Guarded by the mutex of the queue.

	mu  sync.Mutex
	sub *centrifuge.Subscription // Nil after the end. Replaced if the server refuses every position.
}

// SubscribeOrderBook calls handler with the whole order book of a market, up to
// 50 levels per side, after each change. It can be called before
// [Client.Connect]. A market can have one order book subscription at a time.
//
// The server also sends the latest book at the start, unless that was minutes
// ago. It accepts unknown pair IDs, for which nothing ever arrives.
func (c *Client) SubscribeOrderBook(pairID int64, handler func(ramzinex.OrderBook)) (*Subscription, error) {
	return subscribe(c, "orderbook", pairID, handler, func(data []byte) (book ramzinex.OrderBook, err error) {
		var w wire.Book
		if err = json.Unmarshal(data, &w); err == nil {
			err = w.Check()
		}
		if err == nil {
			book.Bids, book.Asks = wire.Sides[ramzinex.Level](w)
		}
		return book, err
	})
}

// SubscribeTrades calls handler with the latest trades of a market, at most 50,
// newest first, after each new trade. Consecutive lists overlap: compare the
// trade IDs to find the new ones. It can be called before [Client.Connect]. A
// market can have one trades subscription at a time.
//
// The server also sends the latest list at the start, unless that was minutes
// ago. It accepts unknown pair IDs, for which nothing ever arrives.
func (c *Client) SubscribeTrades(pairID int64, handler func([]ramzinex.Trade)) (*Subscription, error) {
	return subscribe(c, "last-trades", pairID, handler, func(data []byte) ([]ramzinex.Trade, error) {
		var list []wire.Trade
		if err := json.Unmarshal(data, &list); err != nil {
			return nil, err
		}
		if list == nil {
			return nil, errors.New("no list of trades")
		}
		trades := make([]ramzinex.Trade, len(list))
		for i, w := range list {
			trades[i] = ramzinex.Trade(w)
		}
		return trades, nil
	})
}

func subscribe[T any](c *Client, kind string, pairID int64, handler func(T), decode func([]byte) (T, error)) (*Subscription, error) {
	if pairID <= 0 {
		return nil, fmt.Errorf("ramzinex: pair ID must be positive, got %d", pairID)
	}
	if handler == nil {
		return nil, errors.New("ramzinex: handler is nil")
	}
	if c.is(closed) {
		return nil, ErrClosed
	}
	s := &Subscription{client: c, channel: fmt.Sprintf("%s:%d", kind, pairID)}
	receive := func(data []byte) {
		value, err := decode(data)
		if err != nil {
			failure := s.failure(fmt.Errorf("cannot read message: %w", err))
			failure.message = true
			c.queue.add(failure)
			return
		}
		c.queue.add(call{f: func() { handler(value) }, sub: s, message: true})
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.start(receive, true); err != nil {
		return nil, err
	}
	return s, nil
}

// start subscribes to the channel. If latest is set, it asks for the latest
// message at once. Without it, nothing arrives until the next change, which can
// take hours in a quiet market. s.mu must be held.
func (s *Subscription) start(receive func(data []byte), latest bool) error {
	var config centrifuge.SubscriptionConfig
	if latest {
		// The latest message comes with a request to recover from the start. The
		// library asks again if the server refuses the last position (error 112).
		// It would do so for ever, without a report, if the server refused the
		// start too. The exchange has not refused any so far.
		asked := false
		config.GetState = func(centrifuge.SubscriptionGetStateEvent) (centrifuge.StreamPosition, error) {
			if asked {
				s.restart(receive)
			}
			asked = true
			return centrifuge.StreamPosition{}, nil
		}
	}
	c := s.client
	sub, err := c.conn().NewSubscription(s.channel, config)
	if err != nil {
		return fmt.Errorf("ramzinex: subscribe to %s: %w", s.channel, err)
	}
	s.sub = sub

	// The library calls all of these from one goroutine.
	var (
		refusal *centrifuge.Error          // The latest one that was reported.
		last    *centrifuge.StreamPosition // Of the latest message.
	)
	lost := !latest
	sub.OnSubscribed(func(e centrifuge.SubscribedEvent) {
		if e.WasRecovering && !e.Recovered && last != nil && (e.StreamPosition == nil || *e.StreamPosition != *last) {
			lost = true
		}
		if lost {
			c.queue.add(s.failure(ErrMessagesLost))
		}
		lost, refusal, last = false, nil, e.StreamPosition
	})
	sub.OnPublication(func(e centrifuge.PublicationEvent) {
		if last != nil && e.Offset > 0 {
			last.Offset = e.Offset
		}
		receive(e.Data)
	})
	sub.OnError(func(e centrifuge.SubscriptionErrorEvent) {
		_ = errors.As(e.Error, &refusal)
		c.queue.add(s.failure(e.Error))
	})
	sub.OnUnsubscribed(func(e centrifuge.UnsubscribedEvent) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.sub != sub {
			return // Ended by Unsubscribe, or replaced.
		}
		// A final refusal ends the subscription too, but was reported already.
		if refusal == nil || refusal.Code != e.Code || refusal.Message != e.Reason {
			c.queue.add(s.failure(fmt.Errorf("subscription ended by the server: %s (code %d)", e.Reason, e.Code)))
		}
		s.remove()
	})
	if err := sub.Subscribe(); err != nil {
		return ErrClosed // Close was called meanwhile.
	}
	return nil
}

// restart replaces the subscription by one that does not ask for old messages.
func (s *Subscription) restart(receive func(data []byte)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sub == nil {
		return // It has ended.
	}
	s.remove()
	if err := s.start(receive, false); err != nil {
		s.client.queue.add(s.failure(err))
	}
}

// failure returns the call that reports err.
func (s *Subscription) failure(err error) call {
	c := s.client.failure(fmt.Errorf("%s: %w", s.channel, err))
	c.sub = s
	return c
}

// Unsubscribe ends the subscription. The handler is not started after it
// returns, but one that is running may still finish. It may be called from a
// handler, and more than once.
func (s *Subscription) Unsubscribe() {
	s.client.queue.end(s)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.remove()
}

// remove frees the channel. s.mu must be held.
func (s *Subscription) remove() {
	if s.sub != nil {
		_ = s.sub.Unsubscribe() // Fails only if the client is closed.
		_ = s.client.conn().RemoveSubscription(s.sub)
		s.sub = nil
	}
}
