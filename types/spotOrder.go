package types

type OrderInfo struct {
	OrderId int64 `json:"order_id"`
}

// CreateOrderResponse contains the complete details of an order
// immediately after it is submitted to Tabdeal. This includes the
// initial order fields as well as any execution fills generated at
// the time of placement.
type CreateOrderResponse struct {
	Status int64     `json:"status"`
	Data   OrderInfo `json:"data"`
}

// CreateOrderParams defines the parameters required to create a new
// order on Tabdeal. The meaning of fields depends on the order type:
//
//   - LIMIT orders require price and quantity.
//   - MARKET orders require quantity only.
//   - STOP or STOP-LIMIT orders may require stopPrice.
//
// Side and type must correspond to the allowed values returned by
// Tabdeal's market-information endpoint.
//
// newClientOrderId may be supplied to assign a custom tracking ID
// to the order.
type CreateOrderParams struct {
	PairId int64   `json:"pair_id"`
	Price  float64 `json:"price,omitempty"`
	Amount float64 `json:"amount"`
	Type   string  `json:"type"`
}

// OrderStatusResponse provides detailed information about a specific
// order, as returned by Tabdeal's order-status query endpoint.
// Includes order fields plus the fee associated with completed orders.
type OrderStatusResponse struct {
}

// GetOpenOrdersParams defines the optional parameters used when
// requesting the list of currently open orders. When a symbol is
// provided, only orders in that market are returned.
type GetOrderStatusParams struct {
	Offset int64   `json:"offset,omitempty"`
	Limit  int64   `json:"limit,omitempty"`
	Pairs  []int64 `json:"pairs,omitempty"`
	IsBuy  bool    `json:"isBuy,omitempty"`
	States int64   `json:"states,omitempty"`
}

type PairObj struct {
	Sell                float64   `json:"sell"`
	Buy                 float64   `json:"buy"`
	PairID              int       `json:"pair_id"`
	Name                Lang      `json:"name"`
	Icon                string    `json:"icon"`
	Logo                string    `json:"logo"`
	WebLink             string    `json:"web_link"`
	BasePrecision       int       `json:"base_precision"`
	QuotePrecision      int       `json:"quote_precision"`
	BaseCurrencyID      int       `json:"base_currency_id"`
	BaseCurrencySymbol  Lang      `json:"base_currency_symbol"`
	QuoteCurrencyID     int       `json:"quote_currency_id"`
	QuoteCurrencySymbol Lang      `json:"quote_currency_symbol"`
	Financial           Financial `json:"financial"`
	PriceStep           int       `json:"price_step"`
	AmountStep          int       `json:"amount_step"`
	TVSymbol            TVSymbol  `json:"tv_symbol"`
	ShowOrder           int       `json:"show_order"`
	URLName             string    `json:"url_name"`
	CryptoBox           int       `json:"crypto_box"`
	PricePrecision      int       `json:"price_precision"`
	IsDelist            int       `json:"is_delist"`
}

type Lang struct {
	En string `json:"en"`
	Fa string `json:"fa"`
}

type Financial struct {
	Last24h Last24h `json:"last24h"`
}

type Last24h struct {
	Open          float64 `json:"open"`
	Close         float64 `json:"close"`
	Highest       float64 `json:"highest"`
	Lowest        float64 `json:"lowest"`
	QuoteVolume   float64 `json:"quote_volume"`
	BaseVolume    float64 `json:"base_volume"`
	ChangePercent float64 `json:"change_percent"`
}

type TVSymbol struct {
	Ramzinex      string   `json:"ramzinex"`
	International string   `json:"international"`
	Charts        TVCharts `json:"charts"`
}

type TVCharts struct {
	TradingView TVChartEntry `json:"tradingview"`
	Bitycle     TVChartEntry `json:"bitycle"`
}

type TVChartEntry struct {
	Source string `json:"source"`
	Symbol string `json:"symbol"`
}

type StatusObj struct {
	FaName string `json:"fa_name"`
	ID     int    `json:"id"`
}

type Order struct {
	ID                   int         `json:"id"`
	Pair                 string      `json:"pair"`
	PairObj              PairObj     `json:"pair_obj"`
	PairName             Lang        `json:"pair_name"`
	PairID               int         `json:"pair_id"`
	TypeID               int         `json:"type_id"`
	TypeIDV2             int         `json:"type_id_v2"`
	TypeV2AllLang        Lang        `json:"type_v2_all_lang"`
	Type                 string      `json:"type"`
	TypeEn               string      `json:"type_en"`
	Amount               string      `json:"amount"`
	StopPrice            interface{} `json:"stop_price"`
	LimitPrice           interface{} `json:"limit_price"`
	StopLimitPrice       interface{} `json:"stop_limit_price"`
	AmountNr             float64     `json:"amount_nr"`
	TotalQuoteAmountNr   float64     `json:"total_quote_amount_nr"`
	AmountQuoteNr        float64     `json:"amount_quote_nr"`
	AveragePrice         string      `json:"average_price"`
	AveragePriceNr       float64     `json:"average_price_nr"`
	OrderPrice           float64     `json:"order_price"`
	OrderPriceNr         float64     `json:"order_price_nr"`
	TotalPayment         string      `json:"total_payment"`
	TotalPaymentNr       float64     `json:"total_payment_nr"`
	NetReceived          string      `json:"net_received"`
	NetReceivedNr        float64     `json:"net_received_nr"`
	CommissionCurrencyID int         `json:"commission_currency_id"`
	CommissionNr         float64     `json:"commission_nr"`
	CommissionPercentNr  float64     `json:"commission_percentage_nr"`
	FilledNr             float64     `json:"filled_nr"`
	CreatedAt            string      `json:"created_at"`
	CreatedAtMs          int64       `json:"created_at_ms"`
	StatusObj            StatusObj   `json:"status"`
	StatusID             int         `json:"status_id"`
	AccountID            interface{} `json:"account_id"`
	ReferenceID          interface{} `json:"reference_id"`
	Percent              string      `json:"percent"`
	PercentNum           float64     `json:"percent_num"`
	CancelRoute          string      `json:"cancel_route"`
}

type OrderStatusResponse struct {
	Status int64 `json:"status"`
	Data   Order `json:"data"`
}

type OrderHistoryResponse struct {
	Status int64   `json:"status"`
	Count  int64   `json:"count"`
	Data   []Order `json:"data"`
}
