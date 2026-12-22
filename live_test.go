//go:build live

// These tests read public data from the real exchange:
//
//	go test -tags live -run TestLive ./...
package ramzinex

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

var liveHTTPClient = &http.Client{Timeout: 30 * time.Second}

// publicPaths are the only paths these tests may request.
var publicPaths = regexp.MustCompile(`^/exchange/api/(` +
	`v2\.0/exchange/(pairs|currencies)(/\d+)?|` +
	`v1\.0/exchange/orderbooks/(\d+/)?buys_sells|` +
	`v1\.0/exchange/orderbooks/\d+/(trades|market_buy_price|market_sell_price)|` +
	`v1\.0/exchange/chart/(statistics-24|tv/history))$`)

// publicOnly rejects everything but reads of public paths, and keeps the last
// response body.
type publicOnly struct {
	next http.RoundTripper
	mu   sync.Mutex
	body []byte
}

func (p *publicOnly) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method != http.MethodGet || !publicPaths.MatchString(req.URL.Path) ||
		req.Header.Get("x-api-key") != "" || req.Header.Get("Authorization2") != "" {
		return nil, fmt.Errorf("live tests must not send %s %s", req.Method, req.URL.Path)
	}
	resp, err := p.next.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	p.body = body
	p.mu.Unlock()
	resp.Body = io.NopCloser(bytes.NewReader(body))
	return resp, nil
}

func liveClient(t *testing.T) (*Client, *publicOnly) {
	t.Helper()
	guard := &publicOnly{next: liveHTTPClient.Transport}
	if guard.next == nil {
		guard.next = http.DefaultTransport
	}
	c, err := NewClient(Options{HTTPClient: &http.Client{Transport: guard, Timeout: liveHTTPClient.Timeout}})
	if err != nil {
		t.Fatal(err)
	}
	return c, guard
}

func TestLiveGuard(t *testing.T) {
	_, guard := liveClient(t)
	for _, r := range []*http.Request{
		{Method: "POST", URL: &url.URL{Scheme: "https", Host: "publicapi.ramzinex.ir", Path: "/exchange/api/v2.0/exchange/pairs"}},
		{Method: "GET", URL: &url.URL{Scheme: "https", Host: "api.ramzinex.ir", Path: "/exchange/api/v1.0/exchange/users/me"}},
	} {
		if _, err := guard.RoundTrip(r); err == nil || !strings.Contains(err.Error(), "must not send") {
			t.Errorf("%s %s: got %v", r.Method, r.URL, err)
		}
	}
}

// ignored are keys that are left out on purpose.
var ignored = []string{
	"data.pairs.trading_chart_settings.international", // The chart of another exchange.
	"data.pairs.trading_chart_settings.charts",        // Which chart the website shows.
	"data.pair.trading_chart_settings.international",
	"data.pair.trading_chart_settings.charts",
}

// checkKeys fails for every key in body that wire has no field for, and for
// every field of wire that no object in body has.
func checkKeys(t *testing.T, body []byte, wire any, optional ...string) {
	t.Helper()
	var raw any
	if err := json.Unmarshal(body, &raw); err != nil {
		t.Fatal(err)
	}
	unknown, fields, seen := map[string]int{}, map[string]bool{}, map[string]bool{}
	walk("", raw, reflect.TypeOf(wire), unknown, fields, seen)
	for path, n := range unknown {
		if !slices.Contains(ignored, path) {
			t.Errorf("%d objects have the unmapped key %s", n, path)
		}
	}
	for path := range fields {
		if !seen[path] && !slices.Contains(optional, path) {
			t.Errorf("no object has a value for the field %s", path)
		}
	}
}

func walk(path string, raw any, t reflect.Type, unknown map[string]int, fields, seen map[string]bool) {
	if reflect.PointerTo(t).Implements(reflect.TypeFor[json.Unmarshaler]()) {
		return
	}
	switch t.Kind() {
	case reflect.Pointer:
		walk(path, raw, t.Elem(), unknown, fields, seen)
	case reflect.Slice:
		list, _ := raw.([]any)
		for _, v := range list {
			walk(path, v, t.Elem(), unknown, fields, seen)
		}
	case reflect.Map:
		object, _ := raw.(map[string]any)
		for _, v := range object {
			walk(path, v, t.Elem(), unknown, fields, seen)
		}
	case reflect.Struct:
		object, _ := raw.(map[string]any)
		known := map[string]reflect.Type{}
		for _, f := range reflect.VisibleFields(t) {
			if name, _, _ := strings.Cut(f.Tag.Get("json"), ","); name != "" {
				known[name] = f.Type
				fields[strings.TrimPrefix(path+"."+name, ".")] = true
			}
		}
		for key, v := range object {
			p := strings.TrimPrefix(path+"."+key, ".")
			field, ok := known[key]
			if !ok {
				unknown[p]++
				continue
			}
			if v != nil {
				seen[p] = true
			}
			walk(p, v, field, unknown, fields, seen)
		}
	}
}

func TestLiveMapping(t *testing.T) {
	c, guard := liveClient(t)
	ctx := t.Context()

	markets, err := c.Markets(ctx)
	if err != nil {
		t.Fatal(err)
	}
	checkKeys(t, guard.body, marketsEnvelope{})
	noSymbol := 0
	for _, m := range markets {
		if m.Base.Symbol.En == "" || m.Quote.Symbol.En == "" || m.Name.En == "" {
			t.Errorf("incomplete market %+v", m)
		}
		if m.Symbol == "" {
			noSymbol++
		}
	}
	t.Logf("%d markets, %d without a symbol", len(markets), noSymbol)

	if m, err := c.Market(ctx, 11); err != nil || m.Symbol != "usdtirr" {
		t.Errorf("Market: got %+v, %v", m, err)
	}
	checkKeys(t, guard.body, marketEnvelope{}, "data.pair.quote_currency.standard_name") // Null for the rial.

	currencies, err := c.Currencies(ctx)
	if err != nil {
		t.Fatal(err)
	}
	checkKeys(t, guard.body, currenciesEnvelope{})
	t.Logf("%d currencies", len(currencies))
	if v, err := c.Currency(ctx, 9); err != nil || v.Symbol != "usdt" {
		t.Errorf("Currency: got %+v, %v", v, err)
	}
	checkKeys(t, guard.body, currencyEnvelope{}, "data.currency.demo_enabled") // Only in the list.

	tickers, err := c.Tickers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	checkKeys(t, guard.body, tickersEnvelope{})
	t.Logf("%d tickers", len(tickers))

	now := time.Now()
	for _, resolution := range resolutions {
		candles, err := c.Candles(ctx, CandlesRequest{Symbol: "usdtirr", Resolution: resolution, From: now.AddDate(0, 0, -10), To: now})
		if err != nil || len(candles) == 0 {
			t.Errorf("Candles, %s: got %d, %v", resolution, len(candles), err)
		}
	}
	checkKeys(t, guard.body, candlesWire{})
}

func TestLiveOrderBooks(t *testing.T) {
	c, guard := liveClient(t)
	books, err := c.OrderBooks(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var raw map[int64]struct{ Buys, Sells [][]json.RawMessage }
	if err := json.Unmarshal(guard.body, &raw); err != nil {
		t.Fatal(err)
	}
	levels := 0
	for id, book := range books {
		if len(book.Bids) != len(raw[id].Buys) || len(book.Asks) != len(raw[id].Sells) {
			t.Errorf("pair %d: lost levels", id)
		}
		levels += len(book.Bids) + len(book.Asks)
		checkSorted(t, id, book)
	}
	t.Logf("%d order books, %d levels", len(books), levels)

	book, err := c.OrderBook(t.Context(), 11)
	if err != nil {
		t.Fatal(err)
	}
	checkSorted(t, 11, *book)
	bid, err := c.BestPrice(t.Context(), 11, SideBuy)
	if err != nil {
		t.Fatal(err)
	}
	ask, err := c.BestPrice(t.Context(), 11, SideSell)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("best bid %s, best ask %s, in the order book %s and %s", bid, ask, book.Bids[0].Price, book.Asks[0].Price)
}

func checkSorted(t *testing.T, id int64, book OrderBook) {
	t.Helper()
	price := func(l Level) float64 {
		f, err := json.Number(l.Price).Float64()
		if err != nil {
			t.Errorf("pair %d: %v", id, err)
		}
		return f
	}
	if !slices.IsSortedFunc(book.Bids, func(a, b Level) int { return -cmp.Compare(price(a), price(b)) }) {
		t.Errorf("pair %d: bids do not start with the best price", id)
	}
	if !slices.IsSortedFunc(book.Asks, func(a, b Level) int { return cmp.Compare(price(a), price(b)) }) {
		t.Errorf("pair %d: asks do not start with the best price", id)
	}
}

func TestLiveTrades(t *testing.T) {
	c, guard := liveClient(t)
	for _, id := range []int64{2, 11, 12} {
		trades, err := c.Trades(t.Context(), id)
		if err != nil || len(trades) == 0 {
			t.Fatalf("pair %d: got %d trades, %v", id, len(trades), err)
		}
		var raw struct{ Data [][]any }
		if err := json.Unmarshal(guard.body, &raw); err != nil {
			t.Fatal(err)
		}
		for i, trade := range trades {
			if len(raw.Data[i]) != 6 || checkSide(trade.Side) != nil {
				t.Errorf("pair %d: got %+v from %v", id, trade, raw.Data[i])
			}
			// The third element is the same time as text, in UTC.
			if raw.Data[i][2] != trade.Time.Format(time.DateTime) {
				t.Errorf("pair %d: time is %s, want %v", id, trade.Time, raw.Data[i][2])
			}
		}
	}
}
