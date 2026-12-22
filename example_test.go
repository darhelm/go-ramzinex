package ramzinex_test

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/darhelm/go-ramzinex"
)

// The examples have no expected output, so they are compiled but not run.

func Example() {
	client, err := ramzinex.NewClient(ramzinex.Options{})
	if err != nil {
		log.Fatal(err)
	}
	book, err := client.OrderBook(context.Background(), 11)
	if err != nil {
		log.Fatal(err)
	}
	for _, bid := range book.Bids {
		fmt.Println(bid.Price, bid.Amount)
	}
}

func ExampleNewClient() {
	client, err := ramzinex.NewClient(ramzinex.Options{
		APIKey:    os.Getenv("RAMZINEX_API_KEY"),
		APISecret: os.Getenv("RAMZINEX_API_SECRET"),
		Timeout:   5 * time.Second,
	})
	if err != nil {
		log.Fatal(err)
	}
	balances, err := client.Balances(context.Background())
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(balances)
}

func ExampleClient_Candles() {
	var client *ramzinex.Client // See NewClient.
	now := time.Now()
	candles, err := client.Candles(context.Background(), ramzinex.CandlesRequest{
		Symbol:     "usdtirr",
		Resolution: ramzinex.Resolution1h,
		From:       now.Add(-24 * time.Hour),
		To:         now,
	})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(candles)
}

func ExampleClient_PlaceOrder() {
	var client *ramzinex.Client // See NewClient.
	id, err := client.PlaceOrder(context.Background(), ramzinex.OrderRequest{
		PairID: 11,
		Side:   ramzinex.SideBuy,
		Type:   ramzinex.OrderTypeLimit,
		Price:  "2900000",
		Amount: "10",
	})
	var apiErr *ramzinex.APIError
	switch {
	case errors.As(err, &apiErr) && apiErr.Code != "":
		log.Fatal("rejected: ", apiErr.Message)
	case err != nil:
		log.Fatal("unknown outcome, check the open orders: ", err)
	}
	fmt.Println(id)
}

func ExampleClient_Orders() {
	var client *ramzinex.Client // See NewClient.
	page, err := client.Orders(context.Background(), ramzinex.OrdersQuery{
		PairIDs: []int64{11},
		State:   ramzinex.OrderStateFilled,
		Limit:   20,
	})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(page.Total, page.Orders)
}
