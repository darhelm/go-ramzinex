package stream

import (
	"encoding/json"
	"errors"
	"fmt"
	"sync/atomic"

	"github.com/centrifugal/centrifuge-go"

	"github.com/darhelm/go-ramzinex"
	"github.com/darhelm/go-ramzinex/internal/wire"
)

// minUnsubscribeCode is the first code of those with which a server ends a
// subscription that it had accepted.
const minUnsubscribeCode = 2000

// Subscription is one subscribed channel.
type Subscription struct {
	client *Client
	sub    *centrifuge.Subscription
	ended  atomic.Bool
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
	channel := fmt.Sprintf("%s:%d", kind, pairID)
	s := &Subscription{client: c}
	asked := false
	sub, err := c.conn().NewSubscription(channel, centrifuge.SubscriptionConfig{
		// Asking to recover from the start makes the server send the latest
		// message at once. Without it, nothing arrives until the next change,
		// which can take hours in a quiet market.
		//
		// The library asks again only if the server refuses the last position
		// (error 112), and does not report that. The exchange has not done so.
		GetState: func(centrifuge.SubscriptionGetStateEvent) (centrifuge.StreamPosition, error) {
			if asked {
				s.fail(fmt.Errorf("%s: the server cannot continue from the last message, some may be lost", channel))
			}
			asked = true
			return centrifuge.StreamPosition{}, nil
		},
	})
	if err != nil {
		return nil, fmt.Errorf("ramzinex: subscribe to %s: %w", channel, err)
	}
	s.sub = sub
	sub.OnPublication(func(e centrifuge.PublicationEvent) {
		value, err := decode(e.Data)
		if err != nil {
			s.fail(fmt.Errorf("%s: cannot read message: %w", channel, err))
			return
		}
		c.call(func() {
			if !s.ended.Load() {
				handler(value)
			}
		})
	})
	sub.OnError(func(e centrifuge.SubscriptionErrorEvent) {
		s.fail(fmt.Errorf("%s: %w", channel, e.Error))
	})
	sub.OnUnsubscribed(func(e centrifuge.UnsubscribedEvent) {
		// Lower codes follow a call of OnError, Unsubscribe or Close.
		if e.Code >= minUnsubscribeCode {
			s.fail(fmt.Errorf("%s: subscription ended by the server: %s (code %d)", channel, e.Reason, e.Code))
		}
		s.Unsubscribe()
	})
	if err := sub.Subscribe(); err != nil {
		return nil, ErrClosed // Close was called meanwhile.
	}
	return s, nil
}

func (s *Subscription) fail(err error) {
	if !s.ended.Load() {
		s.client.fail(err)
	}
}

// Unsubscribe ends the subscription. The handler is not started after it
// returns, but one that is running may still finish. It may be called from a
// handler, and more than once.
func (s *Subscription) Unsubscribe() {
	s.ended.Store(true)
	_ = s.sub.Unsubscribe() // Fails only if the client is closed.
	_ = s.client.conn().RemoveSubscription(s.sub)
}
