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
	const btcusdt = 12
	must(t)(c.SubscribeOrderBook(btcusdt, func(b ramzinex.OrderBook) { books <- b }))
	must(t)(c.SubscribeTrades(btcusdt, func(l []ramzinex.Trade) { lists <- l }))
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	if err := c.Connect(ctx); err != nil {
		t.Fatal(err)
	}
	book := receive(t, books, "order book")
	t.Logf("%d bids, %d asks", len(book.Bids), len(book.Asks))
	if len(book.Bids) == 0 || len(book.Asks) == 0 {
		t.Error("empty order book")
	}
	select {
	case trades := <-lists:
		t.Logf("%d trades", len(trades))
	case <-time.After(2 * time.Second):
		t.Log("no recent trades") // The market is quiet.
	}
	select {
	case err := <-failed:
		t.Error(err)
	default:
	}
}
