package types

type Symbol struct {
	En string `json:"en"`
	Fa string `json:"fa"`
}

type CurrencyInfo struct {
	Id        int    `json:"id"`
	Symbol    Symbol `json:"symbol"`
	Precision int    `json:"precision"`
}

// MarketInformation describes a single market available on Tabdeal,
// including symbol information, trading permissions, supported order types,
// and the complete set of validation filters associated with the market.
//
// This structure maps directly to the result returned by Tabdeal's
// market-information endpoint.
type MarketInformation struct {
	Id            int          `json:"id"`
	Name          Symbol       `json:"name"`
	Logo          string       `json:"logo"`
	QuoteCurrency CurrencyInfo `json:"quote_currency"`
	BaseCurrency  CurrencyInfo `json:"base_currency"`
	Slug          string       `json:"slug"`
	CryptoBox     int          `json:"crypto_box"`
	Precision     *int         `json:"precision,omitempty"`
}

type AllPairsData struct {
	Pairs []MarketInformation `json:"pairs"`
}

type AllPairsResponse struct {
	Status int          `json:"status"`
	Data   AllPairsData `json:"data"`
}

type SinglePairData struct {
	Pair MarketInformation `json:"pair"`
}

type SinglePairResponse struct {
	Status int            `json:"status"`
	Data   SinglePairData `json:"data"`
}

type OrderBookData struct {
	Buys  [][]interface{} `json:"buys"`
	Sells [][]interface{} `json:"sells"`
}

type OrderBookResponse struct {
	Data   OrderBookData `json:"data"`
	Status int           `json:"status"`
}

type AllOrderBooksResponse struct {
	Data   map[string]OrderBookData `json:"data"`
	Status int                      `json:"status"`
}

// Trade describes a single executed trade on Tabdeal's spot market.
// Tabdeal returns price, quantity, and quote quantity as strings,
// along with timestamp and taker/maker information.
type Trade struct {
	Data   [][]interface{} `json:"data"`
	Status int             `json:"status"`
}

type Tickers struct {
	Open          float64 `json:"open"`
	Close         float64 `json:"close"`
	Highest       float64 `json:"highest"`
	Lowest        float64 `json:"lowest"`
	BaseVolume    float64 `json:"baseVolume"`
	QuoteVolume   float64 `json:"quoteVolume"`
	ChangePercent float64 `json:"changePercent"`
}

type TickersResponse struct {
	Data   map[string]Tickers `json:"data"`
	Status int                `json:"status"`
}
