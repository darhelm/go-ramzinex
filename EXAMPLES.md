# Examples

These snippets use `ctx`, a `context.Context`, and `client`, created as shown in the [README](README.md). The private calls need a
client with credentials.

## Find a market

```go
markets, err := client.Markets(ctx)
if err != nil {
	return err
}
for _, m := range markets {
	if m.Symbol == "btcusdt" {
		fmt.Println(m.ID, m.PricePrecision, m.Base.Precision)
	}
}
```

## Latest prices

```go
tickers, err := client.Tickers(ctx)
if err != nil {
	return err
}
fmt.Println(tickers[11].Close, tickers[11].ChangePercent)
```

## Candles of the last day

```go
now := time.Now()
candles, err := client.Candles(ctx, ramzinex.CandlesRequest{
	Symbol:     "usdtirr",
	Resolution: ramzinex.Resolution1h,
	From:       now.Add(-24 * time.Hour),
	To:         now,
})
if err != nil {
	return err
}
for _, c := range candles {
	fmt.Println(c.Time, c.Open, c.High, c.Low, c.Close)
}
```

## Balances

```go
balances, err := client.Balances(ctx)
if err != nil {
	return err
}
for _, b := range balances {
	fmt.Println(b.CurrencyID, b.Total, b.InOrders)
}
```

## Place a limit order

```go
id, err := client.PlaceOrder(ctx, ramzinex.OrderRequest{
	PairID: 11,
	Side:   ramzinex.SideBuy,
	Type:   ramzinex.OrderTypeLimit,
	Price:  "2900000", // Rial for one tether.
	Amount: "10",      // Tether.
})
if errors.Is(err, ramzinex.ErrOutcomeUnknown) {
	return fmt.Errorf("the order may exist, look for it: %w", err)
}
if err != nil {
	return fmt.Errorf("not placed: %w", err)
}
fmt.Println("placed", id)
```

## Look for an order with an unknown outcome

`orderErr` is the error of `PlaceOrder`, `order` the request and `started` the time just before it was sent.

```go
// The context of the order may have ended, so use a new one.
ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
defer cancel()

var outcome *ramzinex.OutcomeError
if errors.As(orderErr, &outcome) && outcome.OrderID > 0 {
	found, err := client.Order(ctx, outcome.OrderID)
	if err != nil {
		return err
	}
	fmt.Println("placed", found.ID, found.State, found.Filled)
	return nil
}

// All states: an order that was filled at once is not open. Read back to the time
// before the order, allowing for a difference between the clocks.
since := started.Add(-time.Minute)
for offset, reached := 0, false; !reached; {
	page, err := client.Orders(ctx, ramzinex.OrdersQuery{PairIDs: []int64{order.PairID}, Offset: offset, Limit: 50})
	if err != nil {
		return err
	}
	for _, o := range page.Orders {
		if !o.CreatedAt.IsZero() && o.CreatedAt.Before(since) {
			reached = true // This one is older.
		} else if o.Side == order.Side {
			fmt.Println("compare with the request:", o.ID, o.State, o.Price, o.Amount, o.QuoteAmount, o.CreatedAt)
		}
	}
	offset += len(page.Orders)
	if int64(offset) >= page.Total {
		break // These were all orders.
	}
	if len(page.Orders) == 0 {
		return errors.New("the list is incomplete, so a missing order proves nothing")
	}
}

balances, err := client.Balances(ctx)
if err != nil {
	return err
}
fmt.Println("compare with the balances before:", balances)
```

The amount can be a little lower than requested, because the exchange may cut it. For a market buy it is what was bought, not what was
to be spent.

If nothing fits, do not conclude that the order does not exist. It may still be on its way, so look again later. The search also relies
on the newest orders coming first, as in the samples of the documentation, which does not promise it. Placing the order again can
duplicate it.

## Buy at the market price

```go
id, err := client.PlaceOrder(ctx, ramzinex.OrderRequest{
	PairID: 11,
	Side:   ramzinex.SideBuy,
	Type:   ramzinex.OrderTypeMarket,
	Amount: "5000000", // Rial to spend.
})
if err != nil {
	return err // Perhaps placed: see above.
}
order, err := client.Order(ctx, id)
if err != nil {
	return err
}
fmt.Println(order.Filled, order.AveragePrice)
```

## Cancel an order

```go
err := client.CancelOrder(ctx, id)
if errors.Is(err, ramzinex.ErrOutcomeUnknown) {
	return fmt.Errorf("perhaps canceled, check client.Order: %w", err)
}
if err != nil {
	return fmt.Errorf("not canceled: %w", err)
}
```

## List orders

```go
page, err := client.Orders(ctx, ramzinex.OrdersQuery{
	PairIDs: []int64{11},
	State:   ramzinex.OrderStateFilled,
	Limit:   20,
})
if err != nil {
	return err
}
fmt.Println(page.Total, "filled orders")
for _, o := range page.Orders {
	fmt.Println(o.ID, o.Side, o.Filled, o.AveragePrice, o.CreatedAt)
}
```

## Limit the time of a call

```go
ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
defer cancel()

price, err := client.BestPrice(ctx, 11, ramzinex.SideSell)
if errors.Is(err, context.DeadlineExceeded) {
	return errors.New("too slow")
}
if err != nil {
	return err
}
fmt.Println(price)
```

## Live order book

```go
stopped := make(chan string, 1)
live, err := stream.New(stream.Options{
	OnDisconnect: func(d stream.Disconnect) {
		log.Println("disconnected:", d.Reason)
		if !d.Reconnecting { // The server forbids another attempt.
			stopped <- d.Reason
		}
	},
	OnError: func(err error) {
		log.Println(err)
		if errors.Is(err, stream.ErrMessagesLost) {
			log.Println("the last order book may be old: read it with client.OrderBook")
		}
	},
})
if err != nil {
	return err
}
defer live.Close()

_, err = live.SubscribeOrderBook(11, func(book ramzinex.OrderBook) {
	if len(book.Bids) > 0 && len(book.Asks) > 0 {
		fmt.Println(book.Bids[0].Price, book.Asks[0].Price)
	}
})
if err != nil {
	return err
}
if err := live.Connect(ctx); err != nil {
	return err
}
select {
case <-ctx.Done():
	return ctx.Err()
case reason := <-stopped:
	return errors.New("the live data has stopped: " + reason)
}
```

A client that has stopped can be started again with `Connect`. Its subscriptions are kept.
