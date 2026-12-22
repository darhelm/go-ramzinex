# Changelog

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project uses
[Semantic Versioning](https://semver.org/).

## [0.2.0] - 2026-12-22

The API was redesigned. Version 0.1.0 did not compile, and its login and market data
calls used addresses that the exchange does not serve.

### Breaking changes

- Go 1.26 or later is required.
- There is one package. `types` and `utils` are gone.
- Every call takes a `context.Context` first and returns the data itself, not a response with a status.
- Prices and amounts are decimal strings, not `float64`. Times are `time.Time`.
- Fields of `Client` are private, and `Request` and `ApiRequest` are gone.
- Login is automatic. `Authenticate` is gone.

Before:

```go
client, err := ramzinex.NewClient(ramzinex.ClientOptions{ApiKey: key, PrivateToken: secret})
_, err = client.Authenticate()
order, err := client.CreateLimitOrder(types.CreateOrderParams{PairId: 11, Amount: 10, Price: 2900000, Type: "buy"})
fmt.Println(order.Data.OrderId)
```

After:

```go
client, err := ramzinex.NewClient(ramzinex.Options{APIKey: key, APISecret: secret})
id, err := client.PlaceOrder(ctx, ramzinex.OrderRequest{
	PairID: 11, Side: ramzinex.SideBuy, Type: ramzinex.OrderTypeLimit, Price: "2900000", Amount: "10",
})
fmt.Println(id)
```

| 0.1.0 | 0.2.0 |
|---|---|
| `ClientOptions` | `Options` |
| `ClientOptions.HttpClient`, `BaseUrl`, `ApiKey` | `Options.HTTPClient`, `BaseURL`, `APIKey` |
| `ClientOptions.PrivateToken` | `Options.APISecret` |
| `Client.Authentication2`, `Authenticate` | removed, automatic |
| `Request`, `ApiRequest` | removed |
| `GetMarketsInformation` | `Markets` |
| `GetMarketInformation` | `Market` |
| `GetOrderBook`, `GetOrderBooks` | `OrderBook`, `OrderBooks` |
| `GetTickers` | `Tickers` |
| `GetTopAskOrBid` | `BestPrice` |
| `GetRecentTrades` | `Trades` |
| `GetAvailableBalanceForCurrency` | `AvailableBalance` |
| `GetTotalBalanceForCurrency` | `TotalBalance` |
| `GetFrozenBalanceForCurrency` | `InOrdersBalance` |
| `GetWallets` | `Balances` |
| `CreateLimitOrder`, `CreateMarketOrder` | `PlaceOrder` |
| `CancelOrder` | `CancelOrder`, returns only an error |
| `CancelAllOpenOrders` | `CancelAllOrders` |
| `GetOrderStatus` | `Order` |
| `GetOrdersHistory` | `Orders` |
| `GetOpenOrders` | `OpenOrders`, returns all pages |
| `GetUserTrades` | `Orders` with `State: OrderStateFilled` |
| `GoRamzinexError`, `RequestError` | the plain cause, for `errors.Is` and `errors.As`, or `DecodeError` |
| `APIError` | `APIError` with `StatusCode`, `Code`, `Message` and `Body` |
| types in `types` | types in the root package |
| `utils.StructToURLParams` | removed |

### Added

- The package `stream` with live order books and trades over a WebSocket. It tells when the client has stopped for good, when a
  subscription has ended and when messages were lost, and slow handlers do not disturb the connection.
- `Currencies`, `Currency`, `Candles` and `Fees`.
- Retries for reads. Orders and cancellations are never repeated.
- `ErrOutcomeUnknown` and `OutcomeError` for orders and cancellations that may have taken effect although the call failed.
- A pause of five seconds after a failed login.
- `Client` and `Options` hide credentials when they are printed, logged or written as JSON, and
  `NewClient` refuses options that were written this way.
- The errors `ErrNoCredentials`, `ErrUnauthorized`, `ErrRateLimited` and `ErrNotFound`.
- Validation of orders before they are sent.
- Tests, examples and continuous integration.

### Fixed

- The package compiles. `OrderStatusResponse` was declared twice.
- Order books, trades, tickers and best prices use the host that serves them. They failed with HTTP 404.
- Login uses the documented path, and the `x-api-key` header has no `Bearer` prefix.
- `Market` and `OrderBooks` returned empty data, because the responses are wrapped differently than expected.
- The balance held by open orders is no longer the total balance.
- `BestPrice` reads both response formats and rejects an unknown side.
- `Orders` sends a POST request with a JSON body, as documented, and can filter sell orders.
- A failure sent with HTTP 200 is an error. It was taken for a success.
- Market data without required values, or for another market or currency than requested, is an error.
- Error messages are read as text or as an object with English and Persian texts.
- An amount step or price below 1 is no longer lost in an integer or a `float64`.
- The access token is renewed when it expires.

### Security

- Credentials are not forwarded when a redirect leads to another host or to plain HTTP.
- The size of a response is limited, and requests have a timeout by default.

[0.2.0]: https://github.com/darhelm/go-ramzinex/releases/tag/v0.2.0
