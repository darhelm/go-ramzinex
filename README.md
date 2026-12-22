# go-ramzinex

An unofficial Go client for the spot API of the [Ramzinex](https://ramzinex.ir) cryptocurrency exchange.

[![Go Reference](https://pkg.go.dev/badge/github.com/darhelm/go-ramzinex.svg)](https://pkg.go.dev/github.com/darhelm/go-ramzinex)
[![CI](https://github.com/darhelm/go-ramzinex/actions/workflows/ci.yml/badge.svg)](https://github.com/darhelm/go-ramzinex/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

## Install

```sh
go get github.com/darhelm/go-ramzinex
```

Go 1.26 or later is required.

## Quick start

Market data needs no credentials:

```go
package main

import (
	"context"
	"fmt"
	"log"

	"github.com/darhelm/go-ramzinex"
)

func main() {
	client, err := ramzinex.NewClient(ramzinex.Options{})
	if err != nil {
		log.Fatal(err)
	}

	const usdtirr = 11 // Pair IDs are listed by client.Markets.
	book, err := client.OrderBook(context.Background(), usdtirr)
	if err != nil {
		log.Fatal(err)
	}
	for _, bid := range book.Bids {
		fmt.Println(bid.Price, bid.Amount)
	}
}
```

More tasks are in [EXAMPLES.md](EXAMPLES.md).

## Authentication

Balances, fees and orders need an API key and its secret key, both created in your Ramzinex account:

```go
client, err := ramzinex.NewClient(ramzinex.Options{
	APIKey:    os.Getenv("RAMZINEX_API_KEY"),
	APISecret: os.Getenv("RAMZINEX_API_SECRET"),
})
```

The client exchanges them for an access token at the first private call and renews the token when it expires. There is nothing
else to call. After a failed login, private calls fail for five seconds before the client tries again. A `Client` and its
`Options` do not show the credentials when they are printed, logged or written as JSON. Of a URL they show only the scheme and host.
Do not print a struct of your own that keeps `Options` in a private field: package `fmt` cannot hide anything there.

## Endpoints

| Method | HTTP endpoint | Auth | Description |
|---|---|---|---|
| `Markets` | `GET /v2.0/exchange/pairs` | no | All markets |
| `Market` | `GET /v2.0/exchange/pairs/{id}` | no | One market |
| `Currencies` | `GET /v2.0/exchange/currencies` | no | All currencies |
| `Currency` | `GET /v2.0/exchange/currencies/{id}` | no | One currency |
| `OrderBook` | `GET /v1.0/exchange/orderbooks/{id}/buys_sells` | no | Order book of one market |
| `OrderBooks` | `GET /v1.0/exchange/orderbooks/buys_sells` | no | Order books of all markets |
| `Trades` | `GET /v1.0/exchange/orderbooks/{id}/trades` | no | Latest trades of a market |
| `Tickers` | `GET /v1.0/exchange/chart/statistics-24` | no | 24-hour statistics of all markets |
| `BestPrice` | `GET /v1.0/exchange/orderbooks/{id}/market_buy_price`, `.../market_sell_price` | no | Highest bid or lowest ask |
| `Candles` | `GET /v1.0/exchange/chart/tv/history` | no | Candles |
| `Balances` | `GET /v1.0/exchange/users/me/funds/summaryDesktop` | yes | Balances in all currencies |
| `AvailableBalance` | `GET /v1.0/exchange/users/me/funds/available/currency/{id}` | yes | Spendable balance |
| `TotalBalance` | `GET /v1.0/exchange/users/me/funds/total/currency/{id}` | yes | Total balance |
| `InOrdersBalance` | `GET /v1.0/exchange/users/me/funds/in_orders/currency/{id}` | yes | Balance held by open orders |
| `Fees` | `GET /v2.0/exchange/user/fee` | yes | Trading fees of the account |
| `PlaceOrder` | `POST /v1.0/exchange/users/me/orders/limit`, `POST /v2.0/exchange/users/me/orders/market` | yes | Place a limit or market order |
| `CancelOrder` | `POST /v1.0/exchange/users/me/orders/{id}/cancel` | yes | Cancel one order |
| `CancelAllOrders` | `POST /v1.0/exchange/users/me/cancelAllOpenOrders` | yes | Cancel all open orders, including margin and bot orders |
| `Order` | `GET /v1.0/exchange/users/me/orders2/{id}` | yes | One order |
| `Orders` | `POST /v1.0/exchange/users/me/orders3` | yes | Orders by market, side and state, in pages |
| `OpenOrders` | `POST /v1.0/exchange/users/me/orders3` | yes | All orders in the state open |

### WebSocket

The package `github.com/darhelm/go-ramzinex/stream` receives live updates. No credentials are needed.

| Method | Channel | Description |
|---|---|---|
| `SubscribeOrderBook` | `orderbook:{id}` | The whole order book after each change |
| `SubscribeTrades` | `last-trades:{id}` | The latest trades after each trade |

It answers the server's pings, reconnects after a failure and subscribes again. `Options.OnDisconnect` and `Options.OnConnect`
report interruptions. `Options.OnError` reports failed attempts and refusals, including those that are tried again.

- **The client can stop for good.** It does so if the server forbids another attempt, with the close code 1009, 3500 to 3999 or
  4500 to 4999, or if it breaks the protocol. `OnDisconnect` then gets `Reconnecting: false`, and nothing arrives until you call
  `Connect` again. Do not wait without checking this: [EXAMPLES.md](EXAMPLES.md) shows how.
- **A single subscription can end too.** `OnError` reports it with the name of the channel. Subscribe again to go on.
- **Missed messages:** if `OnError` gets `ErrMessagesLost`, the server could not send what was missed during an interruption. The
  next change arrives as usual, but the last book you have may be old: read it again with `OrderBook`.
- **Slow handlers:** handlers and callbacks run one after another. A slow one does not disturb the connection, but data gets old
  while it waits. If 10,000 messages wait, nothing more is read until there is room, and the server may end the connection.
- A handler that panics ends the program, as in any goroutine.

## Configuration

| Field of `Options` | Default | Description |
|---|---|---|
| `APIKey`, `APISecret` | none | Credentials for private calls |
| `BaseURL` | `https://api.ramzinex.ir/exchange/api` | API root |
| `MarketDataURL` | `BaseURL` if set, else `https://publicapi.ramzinex.ir/exchange/api` | Root for order books, trades, tickers, best prices and candles |
| `HTTPClient` | own connection pool | Sends the requests; it is copied, not modified |
| `Timeout` | 10 seconds | Limit for each attempt; ignored if `HTTPClient` is set |
| `UserAgent` | `go-ramzinex/<version>` | User-Agent header |
| `MaxRetries` | 2 | Repeats of a failed read; a negative value turns them off |

Every call takes a `context.Context`, which also limits the retries. Reads are repeated after network errors, HTTP 429 and
HTTP 5xx, with a growing random delay or the one from `Retry-After`. If the context would end before the next attempt, the call
returns at once. Orders and cancellations are sent once and never repeated.
A `Client` is safe for concurrent use.

## Error handling

```go
_, err := client.Market(ctx, 999999)
var apiErr *ramzinex.APIError
switch {
case errors.Is(err, ramzinex.ErrNotFound):
	fmt.Println("no such market")
case errors.As(err, &apiErr):
	fmt.Println(apiErr.StatusCode, apiErr.Code, apiErr.Message)
case err != nil:
	fmt.Println(err)
}
```

`ErrUnauthorized` and `ErrRateLimited` work in the same way. A successful response that cannot be read is a `DecodeError`.

### Orders with an unknown outcome

After a timeout, a lost connection, HTTP 408 or 5xx, or a reply that makes no sense, an order may exist although `PlaceOrder`
failed. The error then matches `ErrOutcomeUnknown`; after any other error, no order was placed. The same goes for `CancelOrder`.

The API has no client order ID, so placing the order again can duplicate it. First find out what happened, with a new context:

1. If the error is an `OutcomeError` with an `OrderID`, call `Order`.
2. Otherwise call `Orders` for the market, without a state, and compare the side, time and amount, on all pages back to the time
   before the order. `OpenOrders` is not enough: an order that was filled at once is not in it.
3. Compare the balances with those from before.

Finding nothing right after a timeout proves nothing, as the order may still be on its way. [EXAMPLES.md](EXAMPLES.md) has the code.

For `CancelAllOrders`, a failure reported by the exchange matches it too, because some orders may have been canceled before. Check
`OpenOrders`. Of the replies of the exchange, only HTTP 401, 403 and 429 mean that nothing was canceled.

## Notes

- **Units:** prices in markets quoted in rial are in rial. One toman is 10 rial.
- **Numbers:** prices and amounts are decimal strings with the value that was sent, never converted to floating point.
- **Amounts of orders:** the exchange may cut `Order.Amount` to the precision of the currency: an order for 70.459818 can come back
  as 70.45. `TotalPayment` and `NetReceived` are rounded, up or down, and empty if the exchange sends them in an unknown format.
- **Market orders:** `OrderRequest.Amount` is what to sell, in the base currency, for a sell, and what to spend, in the quote
  currency, for a buy. The documentation says so for markets quoted in rial only. Try a market quoted in tether with little first.
- **Partially filled orders** have a state of their own in the documentation. `OpenOrders` returns only the state open; get the
  others with `Orders` and `OrderStatePartiallyFilled`.
- **Side filter:** the documentation calls the field `isBuy` in one place and `isbuy` in another. The client sends `isBuy`. If the
  exchange ignored it, or another filter, `Orders` returns an error; leave `Side` empty then and filter the result.
- **Symbols:** markets are addressed by ID. Only `Candles` takes `Market.Symbol`, such as `usdtirr`.
- **Rate limits:** Ramzinex documents none.
- **Hosts:** order books, trades, tickers, best prices and candles are served by a separate host. The main host answers 404 for them.
- **Unknown pair:** the market data host answers HTTP 400, not 404. Order books and tickers include some IDs that `Markets` does
  not list.
- **Order book:** the exchange sends asks with the highest price first. The client returns both sides with the best price first.
- **Private calls** follow the [official documentation](https://docs.ramzinex.ir/). They are tested against a local server, not
  against the exchange.

## Development

```sh
go vet ./...
go test -race ./...                        # Local servers only.
go test -tags live -run TestLive ./...     # Reads public data from the exchange.
go test -run '^$' -fuzz FuzzBook ./internal/wire
```

## License

[MIT](LICENSE)
