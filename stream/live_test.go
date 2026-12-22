//go:build live

package stream

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/darhelm/go-ramzinex"
)

var liveDial func(ctx context.Context, network, addr string) (net.Conn, error)

// TestLiveStream reads public channels of the real exchange.
func TestLiveStream(t *testing.T) {
	failed := make(chan error, 16)
	c, err := New(Options{
		Dial:         liveDial,
		OnDisconnect: func(d Disconnect) { t.Errorf("disconnected: %+v", d) },
		OnError:      func(err error) { failed <- err },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	books, lists := make(chan ramzinex.OrderBook, 64), make(chan []ramzinex.Trade, 64)
	must(t)(c.SubscribeOrderBook(11, func(b ramzinex.OrderBook) { books <- b }))
	must(t)(c.SubscribeTrades(11, func(l []ramzinex.Trade) { lists <- l }))
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	if err := c.Connect(ctx); err != nil {
		t.Fatal(err)
	}
	book, trades := receive(t, books, "order book"), receive(t, lists, "trades")
	t.Logf("%d bids, %d asks, %d trades", len(book.Bids), len(book.Asks), len(trades))
	if len(book.Bids) == 0 || len(book.Asks) == 0 || len(trades) == 0 {
		t.Error("nothing received")
	}
	select {
	case err := <-failed:
		t.Error(err)
	default:
	}
}
