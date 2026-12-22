package ramzinex

// Version is the version of this package.
const Version = "0.2.0"

// Default API hosts. Ramzinex serves live market data from its own host.
const (
	DefaultBaseURL       = "https://api.ramzinex.ir/exchange/api"
	DefaultMarketDataURL = "https://publicapi.ramzinex.ir/exchange/api"
)

// Order sides.
const (
	SideBuy  = "buy"
	SideSell = "sell"
)

// Order types.
const (
	OrderTypeLimit  = "limit"
	OrderTypeMarket = "market"
)

// Order states, used in [Order] and [OrdersQuery].
const (
	OrderStateOpen            = 1
	OrderStateCanceled        = 2
	OrderStateFilled          = 3
	OrderStatePartiallyFilled = 4
)

// Candle resolutions.
const (
	Resolution1m  = "1"
	Resolution5m  = "5"
	Resolution15m = "15"
	Resolution30m = "30"
	Resolution1h  = "60"
	Resolution2h  = "120"
	Resolution4h  = "240"
	Resolution12h = "720"
	Resolution1d  = "1D"
	Resolution1w  = "1W"
)
