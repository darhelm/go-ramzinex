# go-ramzinex

An unofficial Go client for the spot API of the [Ramzinex](https://ramzinex.ir) cryptocurrency exchange.

[![Go Reference](https://pkg.go.dev/badge/github.com/darhelm/go-ramzinex.svg)](https://pkg.go.dev/github.com/darhelm/go-ramzinex)
[![CI](https://github.com/darhelm/go-ramzinex/actions/workflows/ci.yml/badge.svg)](https://github.com/darhelm/go-ramzinex/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

## Install

```sh
go get github.com/darhelm/go-ramzinex
```

Go 1.25 or later is required.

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
else to call.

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
| `OpenOrders` | `POST /v1.0/exchange/users/me/orders3` | yes | All open orders |

### WebSocket

The package `github.com/darhelm/go-ramzinex/stream` receives live updates. No credentials are needed.

| Method | Channel | Description |
|---|---|---|
| `SubscribeOrderBook` | `orderbook:{id}` | The whole order book after each change |
| `SubscribeTrades` | `last-trades:{id}` | The latest trades after each trade |

It answers the server's pings, reconnects after a failure and subscribes again. `Options.OnDisconnect` and `Options.OnConnect`
report interruptions.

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
HTTP 5xx, with a growing random delay or the one from `Retry-After`. Orders and cancellations are sent once and never repeated.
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

`ErrUnauthorized` and `ErrRateLimited` work in the same way. A successful response that cannot be read is a `DecodeError`. If
`PlaceOrder` fails with anything but an `APIError` that has a `Code`, the order may exist: check `OpenOrders` before trying again.

## Notes

- **Units:** prices in markets quoted in rial are in rial. One toman is 10 rial.
- **Numbers:** prices and amounts are decimal strings, digit for digit as sent. They are never converted to floating point.
- **Market orders:** `Amount` is what to spend, in the quote currency, for a buy, and what to sell, in the base currency, for a
  sell.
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
