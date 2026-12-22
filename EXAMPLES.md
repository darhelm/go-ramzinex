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
var apiErr *ramzinex.APIError
if errors.As(err, &apiErr) && apiErr.Code != "" {
	return fmt.Errorf("rejected: %s", apiErr.Message)
}
if err != nil {
	return fmt.Errorf("unknown outcome, check the open orders: %w", err)
}
fmt.Println("placed", id)
```

## Buy at the market price

```go
id, err := client.PlaceOrder(ctx, ramzinex.OrderRequest{
	PairID: 11,
	Side:   ramzinex.SideBuy,
	Type:   ramzinex.OrderTypeMarket,
	Amount: "5000000", // Rial to spend.
})
if err != nil {
	return err
}
order, err := client.Order(ctx, id)
if err != nil {
	return err
}
fmt.Println(order.Filled, order.AveragePrice)
```

## Cancel an order

```go
if err := client.CancelOrder(ctx, id); err != nil {
	return err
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
live, err := stream.New(stream.Options{
	OnDisconnect: func(d stream.Disconnect) { log.Println("disconnected:", d.Reason) },
	OnError:      func(err error) { log.Println(err) },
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
<-ctx.Done()
```
