package ramzinex

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

// checkGet verifies the one request of a public read.
func checkGet(t *testing.T, srv *server, path, query string) {
	t.Helper()
	got := srv.only(t)
	if got.method != "GET" || got.path != path || got.query != query || got.body != "" {
		t.Errorf("got %s %s?%s %q, want GET %s?%s", got.method, got.path, got.query, got.body, path, query)
	}
	if srv.logins != 0 || got.header.Get("x-api-key") != "" || got.header.Get("Authorization2") != "" {
		t.Error("a public call used credentials")
	}
}

func check(t *testing.T, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}

var (
	tetherRial = Market{
		ID: 11, Name: Text{"tether/rial", "تتر"}, Symbol: "usdtirr", SymbolIRT: "usdtirt", Slug: "tether-usdt",
		Logo:       "https://public-assets.ramzinex.ir/public/currencies/logo/usdt.png",
		Base:       MarketCurrency{9, Text{"usdt", "تتر"}, "tether", 2},
		Quote:      MarketCurrency{2, Text{"irr", "ریال"}, "", 0},
		P2PEnabled: true, DemoEnabled: true,
		Products: MarketProducts{true, true, true, true, true, true},
	}
	tether = Currency{
		ID: 9, Name: Text{"tether", "تتر"}, Symbol: "usdt", StandardName: "tether", Slug: "tether-usdt",
		Logo: "https://public-assets.ramzinex.ir/public/currencies/logo/usdt.png", Color: "b2ebf2", Precision: 2,
		PairIDs: []int64{11}, RialPairID: 11, DefaultNetworkID: 755, DepositEnabled: true, WithdrawEnabled: true,
		Products: CurrencyProducts{true, true, true, true, true, true, true, true, true, true, true, true, true},
	}
)

func TestMarkets(t *testing.T) {
	c, srv := newClient(t, reply(200, fixture(t, "pairs.json")))
	got, err := c.Markets(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	checkGet(t, srv, "/v2.0/exchange/pairs", "")
	if len(got) != 3 {
		t.Fatalf("got %d markets", len(got))
	}
	check(t, got[0], tetherRial)
	if m := got[1]; m.ID != 12 || m.Symbol != "btcusdt" || m.SymbolIRT != "" || m.Quote.Symbol.En != "usdt" || m.Quote.StandardName != "tether" {
		t.Errorf("got %+v", m)
	}
	if m := got[2]; m.Symbol != "rfxirr" { // Its chart settings are an empty array.
		t.Errorf("got %+v", m)
	}
}

func TestMarketSuspendedIsRequired(t *testing.T) {
	for _, value := range []string{`null`, ``} {
		field := `"is_temporarily_suspended":` + value + `,`
		if value == "" {
			field = ""
		}
		list, _ := newClient(t, reply(200, `{"status":0,"data":{"pairs":[{`+field+`"id":11}]}}`))
		if got, err := list.Markets(t.Context()); err == nil {
			t.Errorf("got %+v, want an error", got)
		}
		one, _ := newClient(t, reply(200, `{"status":0,"data":{"pair":{`+field+`"id":11}}}`))
		if got, err := one.Market(t.Context(), 11); err == nil {
			t.Errorf("got %+v, want an error", got)
		}
	}
	c, _ := newClient(t, reply(200, strings.Replace(fixture(t, "pair.json"), `"is_temporarily_suspended":false`, `"is_temporarily_suspended":true`, 1)))
	if got, err := c.Market(t.Context(), 11); err != nil || !got.Suspended {
		t.Errorf("got %+v, %v", got, err)
	}
}

// A reply for another market or currency, or one without a value that matters
// for orders and transfers, is an error.
func TestIncompleteReplies(t *testing.T) {
	market := func(c *Client) error { _, err := c.Market(t.Context(), 11); return err }
	markets := func(c *Client) error { _, err := c.Markets(t.Context()); return err }
	currency := func(c *Client) error { _, err := c.Currency(t.Context(), 9); return err }
	currencies := func(c *Client) error { _, err := c.Currencies(t.Context()); return err }

	pair := `{"id":11,"is_temporarily_suspended":false,"price_precision":0,"base_currency":{"id":9,"precision":2},"quote_currency":{"id":2,"precision":0}}`
	coin := `{"id":9,"precision":2,"deposit":1,"withdraw":0}`
	for _, tt := range []struct {
		call   func(*Client) error
		item   string
		one    string
		remove []string
	}{
		{market, pair, `{"pair":%s}`, []string{`"id":11`, `"price_precision":0`, `"id":9`, `"precision":2`, `"id":2`, `"precision":0`}},
		{markets, pair, `{"pairs":[%s]}`, []string{`"id":11`, `"price_precision":0`, `"id":9`, `"precision":2`, `"id":2`, `"precision":0`}},
		{currency, coin, `{"currency":%s}`, []string{`"id":9`, `"precision":2`, `"deposit":1`, `"withdraw":0`}},
		{currencies, coin, `{"currencies":[%s]}`, []string{`"id":9`, `"precision":2`, `"deposit":1`, `"withdraw":0`}},
	} {
		body := func(item string) string { return `{"status":0,"data":` + fmt.Sprintf(tt.one, item) + `}` }
		c, _ := newClient(t, reply(200, body(tt.item)))
		if err := tt.call(c); err != nil {
			t.Errorf("%s: %v", tt.item, err)
		}
		for _, field := range tt.remove {
			key, _, _ := strings.Cut(field, ":")
			for _, bad := range []string{`"other":1`, key + ":null"} {
				item := strings.Replace(tt.item, field, bad, 1)
				c, _ := newClient(t, reply(200, body(item)))
				if err := tt.call(c); err == nil {
					t.Errorf("%s: no error", item)
				}
			}
		}
	}

	c, _ := newClient(t, reply(200, fixture(t, "pair.json")))
	if got, err := c.Market(t.Context(), 12); err == nil || got != nil {
		t.Errorf("another market: got %+v", got)
	}
	c, _ = newClient(t, reply(200, fixture(t, "currency.json")))
	if got, err := c.Currency(t.Context(), 7); err == nil || got != nil {
		t.Errorf("another currency: got %+v", got)
	}
}

func TestMarket(t *testing.T) {
	c, srv := newClient(t, reply(200, fixture(t, "pair.json")))
	got, err := c.Market(t.Context(), 11)
	if err != nil {
		t.Fatal(err)
	}
	checkGet(t, srv, "/v2.0/exchange/pairs/11", "")
	check(t, *got, tetherRial)
}

func TestCurrencies(t *testing.T) {
	c, srv := newClient(t, reply(200, fixture(t, "currencies.json")))
	got, err := c.Currencies(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	checkGet(t, srv, "/v2.0/exchange/currencies", "")
	want := tether
	want.DemoEnabled = true
	check(t, got[0], want)
	// The rial has nulls for its standard name, slug and rial market.
	if r := got[1]; r.ID != 2 || r.StandardName != "" || r.Slug != "" || r.RialPairID != 0 || len(r.PairIDs) != 0 || r.DefaultNetworkID != 18 {
		t.Errorf("got %+v", r)
	}
}

func TestCurrency(t *testing.T) {
	c, srv := newClient(t, reply(200, fixture(t, "currency.json")))
	got, err := c.Currency(t.Context(), 9)
	if err != nil {
		t.Fatal(err)
	}
	checkGet(t, srv, "/v2.0/exchange/currencies/9", "")
	check(t, *got, tether)
}

func TestOrderBook(t *testing.T) {
	c, srv := newClient(t, reply(200, fixture(t, "orderbook.json")))
	got, err := c.OrderBook(t.Context(), 11)
	if err != nil {
		t.Fatal(err)
	}
	checkGet(t, srv, "/v1.0/exchange/orderbooks/11/buys_sells", "")
	check(t, *got, OrderBook{
		Bids: []Level{{"2915001", "205.83"}, {"2915000", "2462.73"}, {"2914375", "123.35"}},
		Asks: []Level{{"2922500", "61.163"}, {"2923125", "123.35"}, {"2923582", "0.53"}},
	})
}

func TestOrderBookOrder(t *testing.T) {
	// Best price first, whatever order the exchange uses. "9" and "10" would sort
	// wrongly as text.
	want := OrderBook{Bids: []Level{{"10", "1"}, {"9", "1"}}, Asks: []Level{{"99.5", "1"}, {"100", "1"}}}
	for _, body := range []string{
		`{"status":0,"data":{"buys":[[10,1],[9,1]],"sells":[[100,1],[99.5,1]]}}`,
		`{"status":0,"data":{"buys":[[9,1],[10,1]],"sells":[[99.5,1],[100,1]]}}`,
	} {
		c, _ := newClient(t, reply(200, body))
		got, err := c.OrderBook(t.Context(), 11)
		if err != nil {
			t.Fatal(err)
		}
		check(t, *got, want)
	}
}

func TestOrderBooks(t *testing.T) {
	c, srv := newClient(t, reply(200, fixture(t, "orderbooks.json")))
	got, err := c.OrderBooks(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	checkGet(t, srv, "/v1.0/exchange/orderbooks/buys_sells", "")
	check(t, got, map[int64]OrderBook{
		11: {
			Bids: []Level{{"2915001", "205.83"}, {"2915000", "2462.73"}},
			Asks: []Level{{"2922500", "61.163"}, {"2923125", "123.35"}},
		},
		36:  {Bids: []Level{{"267598264", "1.30091"}, {"265541526", "0.6"}}, Asks: []Level{{"281599703", "0.00000001"}}},
		607: {Bids: []Level{}, Asks: []Level{{"0.00001", "2926142.82589"}, {"0.00002", "1018513.138"}}},
	})
}

func TestOrderBooksFailure(t *testing.T) {
	for body, apiErr := range map[string]bool{
		`{"status":-1,"description":{"en":"no","fa":""}}`: true,
		`{"11":{"buys":[]}}`:                              false,
		`{"11":{"buys":[],"sells":null}}`:                 false,
		`{"btc":{"buys":[],"sells":[]}}`:                  false,
		`[]`:                                              false,
		`{}`:                                              false,
	} {
		c, _ := newClient(t, reply(200, body))
		_, err := c.OrderBooks(t.Context())
		var e *APIError
		if err == nil || errors.As(err, &e) != apiErr {
			t.Errorf("%s: got %v", body, err)
		}
	}
}

func TestTrades(t *testing.T) {
	c, srv := newClient(t, reply(200, fixture(t, "trades.json")))
	got, err := c.Trades(t.Context(), 11)
	if err != nil {
		t.Fatal(err)
	}
	checkGet(t, srv, "/v1.0/exchange/orderbooks/11/trades", "")
	check(t, got, []Trade{
		{"0920abd5b50d26bfa5196bd3c91b3fdb", "2922500", "2.838", SideBuy, time.Date(2026, 12, 21, 23, 40, 59, 0, time.UTC)},
		{"95469ffe97e900d3aca4deef88b0ee9b", "2922500", "4.691", SideBuy, time.Date(2026, 12, 21, 23, 28, 15, 0, time.UTC)},
		{"86df8170bed185803a0e8c1ea5555d12", "2915000", "13.037", SideSell, time.Date(2026, 12, 21, 23, 24, 42, 0, time.UTC)},
	})
}

func TestTradesBadRows(t *testing.T) {
	good := `[1,2,"2026-12-21 23:40:59","buy",1797896459,"a"]`
	c, _ := newClient(t, reply(200, `{"status":0,"data":[`+good+`]}`))
	if _, err := c.Trades(t.Context(), 11); err != nil {
		t.Fatal(err)
	}
	for _, row := range []string{
		strings.Replace(good, "1,2", `"x",2`, 1), strings.Replace(good, "1,2", "1,null", 1),
		strings.Replace(good, `"buy"`, "null", 1), strings.Replace(good, `"buy"`, "1", 1), strings.Replace(good, `"buy"`, `"hold"`, 1),
		strings.Replace(good, "1797896459", "null", 1), strings.Replace(good, "1797896459", `"x"`, 1),
		strings.Replace(good, `"a"`, "7", 1), `[1,2]`, `{}`, `null`,
	} {
		c, _ := newClient(t, reply(200, `{"status":0,"data":[`+row+`]}`))
		if got, err := c.Trades(t.Context(), 11); err == nil {
			t.Errorf("%s: got %+v, want an error", row, got)
		}
	}
}

func TestTickers(t *testing.T) {
	c, srv := newClient(t, reply(200, fixture(t, "tickers.json")))
	got, err := c.Tickers(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	checkGet(t, srv, "/v1.0/exchange/chart/statistics-24", "")
	check(t, got, map[int64]Ticker{
		10:   {"141573", "139250", "143581", "136800", "840895.29", "117372914417.52", "-1.64"},
		1002: {"1149", "1154.999999840649", "1188", "1140", "127635627.28172", "148369074098.32", "0.52"},
		1001: {"0", "0", "0", "0", "0", "0", "0"},
	})

	// One odd value does not hide the other markets.
	c, _ = newClient(t, reply(200, `{"status":0,"data":{"1":{"open":null,"close":"-","highest":{}},"2":{"close":5}}}`))
	got, err = c.Tickers(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	check(t, got, map[int64]Ticker{1: {}, 2: {Close: "5"}})

	for _, body := range []string{
		strings.ReplaceAll(fixture(t, "tickers.json"), `"close"`, `"last"`), // Another shape.
		`{"status":0,"data":{"1":{"close":5},"2":[]}}`,
		`{"status":0,"data":{"x":{"close":5}}}`,
		`{"status":0,"data":[]}`,
	} {
		c, _ := newClient(t, reply(200, body))
		if got, err := c.Tickers(t.Context()); err == nil {
			t.Errorf("%s: got %+v, want an error", body, got)
		}
	}
}

func TestBestPrice(t *testing.T) {
	for _, tt := range []struct{ side, body, path, want string }{
		{SideBuy, fixture(t, "price_buy.json"), "/v1.0/exchange/orderbooks/11/market_buy_price", "2915001"},
		{SideSell, fixture(t, "price_sell.json"), "/v1.0/exchange/orderbooks/11/market_sell_price", "2922500"},
		{SideBuy, `{"status":0,"data":{"price":2915001,"max_price":2915002}}`, "/v1.0/exchange/orderbooks/11/market_buy_price", "2915001"},
	} {
		c, srv := newClient(t, reply(200, tt.body))
		got, err := c.BestPrice(t.Context(), 11, tt.side)
		if err != nil || got != tt.want {
			t.Errorf("%s: got %q, %v, want %q", tt.side, got, err, tt.want)
		}
		checkGet(t, srv, tt.path, "")
	}
	for _, body := range []string{`{"status":0,"data":{}}`, `{"status":0,"data":{"price":null}}`, `{"status":0,"data":[1]}`} {
		c, _ := newClient(t, reply(200, body))
		if got, err := c.BestPrice(t.Context(), 11, SideBuy); err == nil {
			t.Errorf("%s: got %q, want an error", body, got)
		}
	}
}

func TestCandles(t *testing.T) {
	c, srv := newClient(t, reply(200, fixture(t, "candles.json")))
	q := validCandles
	q.Symbol = "xaut (gold mili gram)irr"
	got, err := c.Candles(t.Context(), q)
	if err != nil {
		t.Fatal(err)
	}
	checkGet(t, srv, "/v1.0/exchange/chart/tv/history",
		"from=1797870000&resolution=60&symbol=xaut+%28gold+mili+gram%29irr&to=1797880000")
	check(t, got, []Candle{
		{unix(1797870601), "2909946", "2912615", "2905001.9997716504", "2911998", "10400.1994"},
		{unix(1797874201), "2911998", "2914989.9989824872", "2907500", "2909177.9988228367", "13843.0382"},
		{unix(1797877801), "2909177.9988228367", "2915000", "2907503.999962929", "2911253", "9107.2027"},
	})
}

func TestCandlesStates(t *testing.T) {
	c, _ := newClient(t, reply(200, `{"s":"no_data"}`))
	if got, err := c.Candles(t.Context(), validCandles); err != nil || got == nil || len(got) != 0 {
		t.Errorf("no data: got %v, %v", got, err)
	}
	for _, body := range []string{
		`{"s":"error","errmsg":"x"}`,
		`{"s":"ok"}`,
		`{"s":"ok","t":[1797870601],"o":[1],"h":[1],"l":[1],"c":[1],"v":[]}`,
		`{"s":"ok","t":[1797870601],"o":[1],"h":[1],"l":[1],"c":[null],"v":[1]}`,
		`{"s":"ok","t":[null],"o":[1],"h":[1],"l":[1],"c":[1],"v":[1]}`,
		`{"s":"ok","t":{},"o":[],"h":[],"l":[],"c":[],"v":[]}`,
	} {
		c, _ := newClient(t, reply(200, body))
		if got, err := c.Candles(t.Context(), validCandles); err == nil {
			t.Errorf("%s: got %v, want an error", body, got)
		}
	}
}

func TestInvalidInput(t *testing.T) {
	c, srv := newClient(t, reply(200, `{}`))
	ctx := t.Context()
	candles := func(change func(*CandlesRequest)) error {
		q := validCandles
		change(&q)
		_, err := c.Candles(ctx, q)
		return err
	}
	errs := map[string]error{
		"candles without symbol":    candles(func(q *CandlesRequest) { q.Symbol = "" }),
		"candles without from":      candles(func(q *CandlesRequest) { q.From = time.Time{} }),
		"candles without to":        candles(func(q *CandlesRequest) { q.To = time.Time{} }),
		"candles in reverse":        candles(func(q *CandlesRequest) { q.From, q.To = q.To, q.From }),
		"candles, other resolution": candles(func(q *CandlesRequest) { q.Resolution = "45" }),
		"cancel without ID":         c.CancelOrder(ctx, 0),
	}
	_, errs["market"] = c.Market(ctx, 0)
	_, errs["currency"] = c.Currency(ctx, -1)
	_, errs["order book"] = c.OrderBook(ctx, 0)
	_, errs["trades"] = c.Trades(ctx, 0)
	_, errs["best price, pair"] = c.BestPrice(ctx, 0, SideBuy)
	_, errs["best price, no side"] = c.BestPrice(ctx, 11, "")
	_, errs["best price, side"] = c.BestPrice(ctx, 11, "ask")
	_, errs["available balance"] = c.AvailableBalance(ctx, 0)
	_, errs["total balance"] = c.TotalBalance(ctx, 0)
	_, errs["in orders balance"] = c.InOrdersBalance(ctx, 0)
	_, errs["order"] = c.Order(ctx, 0)
	_, errs["orders, pair"] = c.Orders(ctx, OrdersQuery{PairIDs: []int64{11, 0}})
	_, errs["orders, side"] = c.Orders(ctx, OrdersQuery{Side: "BUY"})
	_, errs["orders, state"] = c.Orders(ctx, OrdersQuery{State: 5})
	_, errs["orders, offset"] = c.Orders(ctx, OrdersQuery{Offset: -1})
	_, errs["orders, limit"] = c.Orders(ctx, OrdersQuery{Limit: -1})
	_, errs["open orders"] = c.OpenOrders(ctx, -1)
	for name, err := range errs {
		if err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	if srv.count() != 0 || srv.logins != 0 {
		t.Error("a request was sent")
	}
}
