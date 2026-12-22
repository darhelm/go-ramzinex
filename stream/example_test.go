package stream_test

import (
	"context"
	"fmt"
	"log"

	"github.com/darhelm/go-ramzinex"
	"github.com/darhelm/go-ramzinex/stream"
)

func Example() {
	stopped := make(chan string, 1)
	client, err := stream.New(stream.Options{
		OnDisconnect: func(d stream.Disconnect) {
			log.Println("disconnected:", d.Reason)
			if !d.Reconnecting { // The server forbids another attempt.
				stopped <- d.Reason
			}
		},
		OnError: func(err error) { log.Println(err) },
	})
	if err != nil {
		log.Fatal(err)
	}
	defer client.Close()

	_, err = client.SubscribeOrderBook(11, func(book ramzinex.OrderBook) {
		if len(book.Bids) > 0 && len(book.Asks) > 0 {
			fmt.Println(book.Bids[0].Price, book.Asks[0].Price)
		}
	})
	if err != nil {
		log.Fatal(err)
	}
	if err := client.Connect(context.Background()); err != nil {
		log.Fatal(err)
	}
	log.Println("the live data has stopped:", <-stopped)
}
