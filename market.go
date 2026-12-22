package ramzinex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/darhelm/go-ramzinex/internal/wire"
)

// Text is a text in English and Persian.
type Text struct {
	En string `json:"en"`
	Fa string `json:"fa"`
}

// Market is a trading pair. Other methods refer to it by ID.
//
// A market without IDs, precisions or Suspended is an error. Other fields that
// the API does not send are empty or false.
type Market struct {
	ID             int64
	Name           Text   // Such as "tether/rial".
	Symbol         string // Such as "usdtirr". Used by [Client.Candles].
	SymbolIRT      string // The toman symbol, such as "usdtirt". Empty for markets not quoted in rial.
	Slug           string
	Logo           string // Image URL.
	PricePrecision int    // Decimal places of a price.
	Base           MarketCurrency
	Quote          MarketCurrency
	Suspended      bool // Temporarily suspended.
	P2PEnabled     bool
	DemoEnabled    bool
	CryptoBox      int // Not documented.
	Products       MarketProducts
}

// MarketCurrency is one side of a [Market].
type MarketCurrency struct {
	ID           int64
	Symbol       Text   // Symbol.En is a code such as "usdt".
	StandardName string // Empty if the API sends null.
	Precision    int    // Decimal places of an amount.
}

// MarketProducts tells which products a market is available in.
type MarketProducts struct {
	Convert        bool `json:"convert"`
	IsolatedMargin bool `json:"isolated_margin"`
	CrossMargin    bool `json:"cross_margin"`
	SpotGrid       bool `json:"spot_grid"`
	Martingale     bool `json:"martingale"`
	SmartRebalance bool `json:"smart_rebalance"`
}

type marketWire struct {
	ID             int64  `json:"id"`
	Name           Text   `json:"name"`
	PricePrecision *int   `json:"price_precision"`
	Logo           string `json:"logo"`
	Chart          struct {
		Ramzinex  string `json:"ramzinex"`
		SymbolIRT string `json:"symbol_irt"`
	} `json:"trading_chart_settings"`
	Quote       marketCurrencyWire `json:"quote_currency"`
	Base        marketCurrencyWire `json:"base_currency"`
	DemoEnabled bool               `json:"demo_enabled"`
	Slug        string             `json:"slug"`
	P2PEnabled  bool               `json:"is_p2p_enabled"`
	Suspended   *bool              `json:"is_temporarily_suspended"`
	CryptoBox   int                `json:"crypto_box"`
	Products    MarketProducts     `json:"trading_hub"`
}

type marketCurrencyWire struct {
	ID           int64  `json:"id"`
	Symbol       Text   `json:"symbol"`
	StandardName string `json:"standard_name"`
	Precision    *int   `json:"precision"`
}

func (w marketCurrencyWire) currency() MarketCurrency {
	return MarketCurrency{ID: w.ID, Symbol: w.Symbol, StandardName: w.StandardName, Precision: *w.Precision}
}

func (w marketWire) check() error {
	if w.ID == 0 {
		return errors.New("pair has no id")
	}
	if w.Suspended == nil { // It must not look like a market that is open.
		return fmt.Errorf("pair %d does not say whether it is suspended", w.ID)
	}
	if w.PricePrecision == nil || w.Base.Precision == nil || w.Quote.Precision == nil {
		return fmt.Errorf("pair %d has no precision", w.ID)
	}
	if w.Base.ID == 0 || w.Quote.ID == 0 {
		return fmt.Errorf("pair %d has no currency id", w.ID)
	}
	return nil
}

func (w marketWire) market() Market {
	return Market{
		ID:             w.ID,
		Name:           w.Name,
		Symbol:         w.Chart.Ramzinex,
		SymbolIRT:      w.Chart.SymbolIRT,
		Slug:           w.Slug,
		Logo:           w.Logo,
		PricePrecision: *w.PricePrecision,
		Base:           w.Base.currency(),
		Quote:          w.Quote.currency(),
		Suspended:      *w.Suspended,
		P2PEnabled:     w.P2PEnabled,
		DemoEnabled:    w.DemoEnabled,
		CryptoBox:      w.CryptoBox,
		Products:       w.Products,
	}
}

type marketsEnvelope struct {
	envelope[struct {
		Pairs []marketWire `json:"pairs"`
	}]
}

func (e *marketsEnvelope) check() error {
	if err := e.envelope.check(); err != nil {
		return err
	}
	if e.Data.Pairs == nil {
		return errors.New("response has no pairs")
	}
	for _, w := range e.Data.Pairs {
		if err := w.check(); err != nil {
			return err
		}
	}
	return nil
}

type marketEnvelope struct {
	envelope[struct {
		Pair marketWire `json:"pair"`
	}]
}

func (e *marketEnvelope) check() error {
	if err := e.envelope.check(); err != nil {
		return err
	}
	return e.Data.Pair.check()
}

// checkList returns an error if a list is missing or has an entry without ID.
func checkList[T any](name string, list []T, id func(T) int64) error {
	if list == nil {
		return fmt.Errorf("response has no %s", name)
	}
	for i, item := range list {
		if id(item) == 0 {
			return fmt.Errorf("%s[%d] has no id", name, i)
		}
	}
	return nil
}

// Markets returns all trading pairs.
//
// https://docs.ramzinex.ir/#operation/pairsId
func (c *Client) Markets(ctx context.Context) ([]Market, error) {
	var out marketsEnvelope
	r := request{method: http.MethodGet, path: "/v2.0/exchange/pairs", retry: true}
	if err := c.do(ctx, r, &out); err != nil {
		return nil, err
	}
	markets := make([]Market, len(out.Data.Pairs))
	for i, w := range out.Data.Pairs {
		markets[i] = w.market()
	}
	return markets, nil
}

// Market returns one trading pair.
//
// https://docs.ramzinex.ir/#operation/aPairId
func (c *Client) Market(ctx context.Context, pairID int64) (*Market, error) {
	if err := checkID("pair", pairID); err != nil {
		return nil, err
	}
	var out marketEnvelope
	r := request{method: http.MethodGet, path: fmt.Sprintf("/v2.0/exchange/pairs/%d", pairID), retry: true}
	if err := c.do(ctx, r, &out); err != nil {
		return nil, err
	}
	if id := out.Data.Pair.ID; id != pairID {
		return nil, fmt.Errorf("ramzinex: asked for pair %d, got pair %d", pairID, id)
	}
	market := out.Data.Pair.market()
	return &market, nil
}

// Currency is a currency listed on Ramzinex, which includes the rial.
//
// A currency without ID, Precision, DepositEnabled or WithdrawEnabled is an
// error. Other fields that the API does not send are empty or false.
type Currency struct {
	ID               int64
	Name             Text
	Symbol           string // Such as "usdt".
	StandardName     string // Empty if the API sends null.
	Slug             string // Empty if the API sends null.
	Logo             string // Image URL.
	Color            string // Hex RGB, without "#".
	Precision        int    // Decimal places of an amount.
	PairIDs          []int64
	RialPairID       int64 // 0 if there is no rial market.
	DefaultNetworkID int64 // 0 if there is none.
	DepositEnabled   bool
	WithdrawEnabled  bool
	DemoEnabled      bool // Always false from [Client.Currency], which does not report it.
	CurrencyBox      int  // Not documented.
	Products         CurrencyProducts
}

// CurrencyProducts tells which products a currency is available in.
type CurrencyProducts struct {
	Convert        bool `json:"convert"`
	IsolatedMargin bool `json:"isolated_margin"`
	CrossMargin    bool `json:"cross_margin"`
	SpotGrid       bool `json:"spot_grid"`
	Martingale     bool `json:"martingale"`
	SmartRebalance bool `json:"smart_rebalance"`
	Deposit        bool `json:"deposit"`
	Withdraw       bool `json:"withdraw"`
	Staking        bool `json:"staking"`
	InstantBuy     bool `json:"instant_buy"`
	LimitOrder     bool `json:"limit_order"`
	Loan           bool `json:"loan"`
	PriceAlert     bool `json:"price_alert"`
}

type currencyWire struct {
	ID               int64            `json:"id"`
	Name             Text             `json:"name"`
	Symbol           string           `json:"symbol"`
	StandardName     string           `json:"standard_name"`
	Slug             string           `json:"slug"`
	Logo             string           `json:"logo"`
	Color            string           `json:"color"`
	Precision        *int             `json:"precision"`
	PairIDs          []int64          `json:"related_pairs"`
	RialPairID       int64            `json:"rial_related_pair"`
	DefaultNetworkID int64            `json:"default_network_id"`
	DepositEnabled   *wire.Flag       `json:"deposit"`
	WithdrawEnabled  *wire.Flag       `json:"withdraw"`
	DemoEnabled      bool             `json:"demo_enabled"`
	CurrencyBox      int              `json:"currency_box"`
	Products         CurrencyProducts `json:"currency_hub"`
}

func (w currencyWire) check() error {
	if w.ID == 0 {
		return errors.New("currency has no id")
	}
	if w.Precision == nil {
		return fmt.Errorf("currency %d has no precision", w.ID)
	}
	if w.DepositEnabled == nil || w.WithdrawEnabled == nil {
		return fmt.Errorf("currency %d does not say whether it can be deposited and withdrawn", w.ID)
	}
	return nil
}

func (w currencyWire) currency() Currency {
	return Currency{
		ID:               w.ID,
		Name:             w.Name,
		Symbol:           w.Symbol,
		StandardName:     w.StandardName,
		Slug:             w.Slug,
		Logo:             w.Logo,
		Color:            w.Color,
		Precision:        *w.Precision,
		PairIDs:          w.PairIDs,
		RialPairID:       w.RialPairID,
		DefaultNetworkID: w.DefaultNetworkID,
		DepositEnabled:   bool(*w.DepositEnabled),
		WithdrawEnabled:  bool(*w.WithdrawEnabled),
		DemoEnabled:      w.DemoEnabled,
		CurrencyBox:      w.CurrencyBox,
		Products:         w.Products,
	}
}

type currenciesEnvelope struct {
	envelope[struct {
		Currencies []currencyWire `json:"currencies"`
	}]
}

func (e *currenciesEnvelope) check() error {
	if err := e.envelope.check(); err != nil {
		return err
	}
	if e.Data.Currencies == nil {
		return errors.New("response has no currencies")
	}
	for _, w := range e.Data.Currencies {
		if err := w.check(); err != nil {
			return err
		}
	}
	return nil
}

type currencyEnvelope struct {
	envelope[struct {
		Currency currencyWire `json:"currency"`
	}]
}

func (e *currencyEnvelope) check() error {
	if err := e.envelope.check(); err != nil {
		return err
	}
	return e.Data.Currency.check()
}

// Currencies returns all currencies.
//
// https://docs.ramzinex.ir/#operation/currenciesId
func (c *Client) Currencies(ctx context.Context) ([]Currency, error) {
	var out currenciesEnvelope
	r := request{method: http.MethodGet, path: "/v2.0/exchange/currencies", retry: true}
	if err := c.do(ctx, r, &out); err != nil {
		return nil, err
	}
	currencies := make([]Currency, len(out.Data.Currencies))
	for i, w := range out.Data.Currencies {
		currencies[i] = w.currency()
	}
	return currencies, nil
}

// Currency returns one currency.
//
// https://docs.ramzinex.ir/#operation/aCurrencyId
func (c *Client) Currency(ctx context.Context, currencyID int64) (*Currency, error) {
	if err := checkID("currency", currencyID); err != nil {
		return nil, err
	}
	var out currencyEnvelope
	r := request{method: http.MethodGet, path: fmt.Sprintf("/v2.0/exchange/currencies/%d", currencyID), retry: true}
	if err := c.do(ctx, r, &out); err != nil {
		return nil, err
	}
	if id := out.Data.Currency.ID; id != currencyID {
		return nil, fmt.Errorf("ramzinex: asked for currency %d, got currency %d", currencyID, id)
	}
	currency := out.Data.Currency.currency()
	return &currency, nil
}

// OrderBook holds the open orders of a market, at most 50 levels per side. Both
// sides start with the best price. The API itself sends the asks in the
// opposite order.
type OrderBook struct {
	Bids []Level // Buy orders, highest price first.
	Asks []Level // Sell orders, lowest price first.
}

// Level is the total amount on offer at one price.
type Level struct {
	Price  string
	Amount string // In the base currency.
}

func newOrderBook(w wire.Book) OrderBook {
	bids, asks := wire.Sides[Level](w)
	return OrderBook{Bids: bids, Asks: asks}
}

type bookEnvelope struct{ envelope[wire.Book] }

func (e *bookEnvelope) check() error {
	if err := e.envelope.check(); err != nil {
		return err
	}
	return e.Data.Check()
}

// booksWire is sent without a status and data envelope.
type booksWire map[int64]wire.Book

func (w *booksWire) failed() bool { return false }

func (w *booksWire) check() error {
	if len(*w) == 0 {
		return errors.New("response has no order books")
	}
	for id, book := range *w {
		if err := book.Check(); err != nil {
			return fmt.Errorf("pair %d: %w", id, err)
		}
	}
	return nil
}

// OrderBook returns the open orders of one market.
//
// https://docs.ramzinex.ir/#operation/buySellId
func (c *Client) OrderBook(ctx context.Context, pairID int64) (*OrderBook, error) {
	if err := checkID("pair", pairID); err != nil {
		return nil, err
	}
	var out bookEnvelope
	r := marketDataRequest(fmt.Sprintf("orderbooks/%d/buys_sells", pairID))
	if err := c.do(ctx, r, &out); err != nil {
		return nil, err
	}
	book := newOrderBook(*out.Data)
	return &book, nil
}

// OrderBooks returns the open orders of all markets by pair ID. The response is
// about 2 MB. Some IDs may not appear in [Client.Markets].
//
// https://docs.ramzinex.ir/#operation/buySellsId
func (c *Client) OrderBooks(ctx context.Context) (map[int64]OrderBook, error) {
	var out booksWire
	if err := c.do(ctx, marketDataRequest("orderbooks/buys_sells"), &out); err != nil {
		return nil, err
	}
	books := make(map[int64]OrderBook, len(out))
	for id, w := range out {
		books[id] = newOrderBook(w)
	}
	return books, nil
}

// Trade is an executed trade.
type Trade struct {
	ID     string // A hash.
	Price  string
	Amount string // In the base currency.
	Side   string // [SideBuy] or [SideSell].
	Time   time.Time
}

// Trades returns the latest trades of a market, at most 50, newest first.
//
// https://docs.ramzinex.ir/#operation/tradeId
func (c *Client) Trades(ctx context.Context, pairID int64) ([]Trade, error) {
	if err := checkID("pair", pairID); err != nil {
		return nil, err
	}
	var out envelope[[]wire.Trade]
	r := marketDataRequest(fmt.Sprintf("orderbooks/%d/trades", pairID))
	if err := c.do(ctx, r, &out); err != nil {
		return nil, err
	}
	trades := make([]Trade, len(*out.Data))
	for i, w := range *out.Data {
		trades[i] = Trade(w)
	}
	return trades, nil
}

// Ticker holds the statistics of a market for the last 24 hours. A value that the
// API does not send is empty.
type Ticker struct {
	Open          string
	Close         string // The latest price.
	High          string
	Low           string
	BaseVolume    string
	QuoteVolume   string
	ChangePercent string // Such as "-1.64".
}

type tickerWire struct {
	Open          wire.Info[wire.Decimal] `json:"open"`
	Close         wire.Info[wire.Decimal] `json:"close"`
	High          wire.Info[wire.Decimal] `json:"highest"`
	Low           wire.Info[wire.Decimal] `json:"lowest"`
	BaseVolume    wire.Info[wire.Decimal] `json:"baseVolume"`
	QuoteVolume   wire.Info[wire.Decimal] `json:"quoteVolume"`
	ChangePercent wire.Info[wire.Decimal] `json:"changePercent"`
}

func (w tickerWire) ticker() Ticker {
	return Ticker{
		Open:          string(w.Open.Value),
		Close:         string(w.Close.Value),
		High:          string(w.High.Value),
		Low:           string(w.Low.Value),
		BaseVolume:    string(w.BaseVolume.Value),
		QuoteVolume:   string(w.QuoteVolume.Value),
		ChangePercent: string(w.ChangePercent.Value),
	}
}

type tickersEnvelope struct {
	envelope[map[int64]tickerWire]
}

func (e *tickersEnvelope) check() error {
	if err := e.envelope.check(); err != nil {
		return err
	}
	if len(*e.Data) == 0 {
		return nil
	}
	for _, w := range *e.Data {
		if w.Close.Value != "" {
			return nil
		}
	}
	return errors.New("no ticker has a close price")
}

// Tickers returns the 24-hour statistics of all markets by pair ID. Some IDs may
// not appear in [Client.Markets].
//
// https://docs.ramzinex.ir/#operation/statistics24Id
func (c *Client) Tickers(ctx context.Context) (map[int64]Ticker, error) {
	var out tickersEnvelope
	if err := c.do(ctx, marketDataRequest("chart/statistics-24"), &out); err != nil {
		return nil, err
	}
	tickers := make(map[int64]Ticker, len(*out.Data))
	for id, w := range *out.Data {
		tickers[id] = w.ticker()
	}
	return tickers, nil
}

// priceWire is a number from market_buy_price and an object with a price from
// market_sell_price.
type priceWire struct{ Price wire.Decimal }

func (w *priceWire) UnmarshalJSON(b []byte) error {
	if len(b) > 0 && b[0] != '{' {
		return w.Price.UnmarshalJSON(b)
	}
	var object struct {
		Price wire.Decimal `json:"price"`
	}
	err := json.Unmarshal(b, &object)
	w.Price = object.Price
	return err
}

type priceEnvelope struct{ envelope[priceWire] }

func (e *priceEnvelope) check() error {
	if err := e.envelope.check(); err != nil {
		return err
	}
	return wire.Present("price", string(e.Data.Price))
}

// BestPrice returns the best open order on one side of a market: the highest bid
// for [SideBuy] and the lowest ask for [SideSell].
//
// https://docs.ramzinex.ir/#operation/marketBuyPriceId
func (c *Client) BestPrice(ctx context.Context, pairID int64, side string) (string, error) {
	if err := checkID("pair", pairID); err != nil {
		return "", err
	}
	if err := checkSide(side); err != nil {
		return "", err
	}
	var out priceEnvelope
	r := marketDataRequest(fmt.Sprintf("orderbooks/%d/market_%s_price", pairID, side))
	if err := c.do(ctx, r, &out); err != nil {
		return "", err
	}
	return string(out.Data.Price), nil
}

// CandlesRequest selects candles. All fields are required.
type CandlesRequest struct {
	Symbol     string // [Market].Symbol, such as "usdtirr".
	Resolution string // One of the Resolution constants.
	From       time.Time
	To         time.Time
}

// Candle holds the prices and volume of a market for one interval.
type Candle struct {
	Time   time.Time // Start of the interval.
	Open   string
	High   string
	Low    string
	Close  string
	Volume string // In the base currency.
}

type candlesWire struct {
	State  string          `json:"s"`
	Time   []wire.UnixTime `json:"t"`
	Open   []wire.Decimal  `json:"o"`
	High   []wire.Decimal  `json:"h"`
	Low    []wire.Decimal  `json:"l"`
	Close  []wire.Decimal  `json:"c"`
	Volume []wire.Decimal  `json:"v"`
}

func (w *candlesWire) failed() bool { return false }

func (w *candlesWire) check() error {
	switch w.State {
	case "no_data":
		w.Time = nil
		return nil
	case "ok":
	default:
		return fmt.Errorf("unexpected candle state %q", w.State)
	}
	if w.Time == nil {
		return errors.New("response has no candles")
	}
	if slices.ContainsFunc(w.Time, func(t wire.UnixTime) bool { return t.IsZero() }) {
		return errors.New("candle has no time")
	}
	for _, column := range [][]wire.Decimal{w.Open, w.High, w.Low, w.Close, w.Volume} {
		if len(column) != len(w.Time) {
			return errors.New("candle columns differ in length")
		}
		if slices.Contains(column, "") {
			return errors.New("candle has an empty value")
		}
	}
	return nil
}

var resolutions = []string{
	Resolution1m, Resolution5m, Resolution15m, Resolution30m, Resolution1h,
	Resolution2h, Resolution4h, Resolution12h, Resolution1d, Resolution1w,
}

// Candles returns the candles of a market, oldest first. The result is empty if
// there are none in the period.
//
// https://docs.ramzinex.ir/#operation/chartHistoryId
func (c *Client) Candles(ctx context.Context, q CandlesRequest) ([]Candle, error) {
	switch {
	case q.Symbol == "":
		return nil, errors.New("ramzinex: Symbol is required")
	case !slices.Contains(resolutions, q.Resolution):
		// The API would return hourly candles without an error.
		return nil, fmt.Errorf("ramzinex: unknown Resolution %q", q.Resolution)
	case q.From.IsZero() || q.To.IsZero() || !q.From.Before(q.To):
		return nil, errors.New("ramzinex: From and To are required, and From must be before To")
	}
	r := marketDataRequest("chart/tv/history")
	r.query = url.Values{
		"symbol":     {q.Symbol},
		"resolution": {q.Resolution},
		"from":       {strconv.FormatInt(q.From.Unix(), 10)},
		"to":         {strconv.FormatInt(q.To.Unix(), 10)},
	}
	var out candlesWire
	if err := c.do(ctx, r, &out); err != nil {
		return nil, err
	}
	candles := make([]Candle, len(out.Time))
	for i := range candles {
		candles[i] = Candle{
			Time:   out.Time[i].Time,
			Open:   string(out.Open[i]),
			High:   string(out.High[i]),
			Low:    string(out.Low[i]),
			Close:  string(out.Close[i]),
			Volume: string(out.Volume[i]),
		}
	}
	return candles, nil
}

func marketDataRequest(path string) request {
	return request{method: http.MethodGet, path: "/v1.0/exchange/" + path, retry: true, marketData: true}
}

func checkID(kind string, id int64) error {
	if id <= 0 {
		return fmt.Errorf("ramzinex: %s ID must be positive, got %d", kind, id)
	}
	return nil
}

func checkSide(side string) error {
	if side != SideBuy && side != SideSell {
		return fmt.Errorf("ramzinex: side must be %q or %q, got %q", SideBuy, SideSell, side)
	}
	return nil
}
