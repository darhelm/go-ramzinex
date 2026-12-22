package ramzinex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestPlaceOrder(t *testing.T) {
	const limit, market = "/v1.0/exchange/users/me/orders/limit", "/v2.0/exchange/users/me/orders/market"
	for _, tt := range []struct {
		name  string
		order OrderRequest
		path  string
		body  string
	}{
		{"limit buy", OrderRequest{11, SideBuy, OrderTypeLimit, "12000", "70.460"}, limit,
			`{"pair_id":11,"amount":70.460,"price":12000,"type":"buy"}`},
		{"tiny price and huge amount", OrderRequest{36, SideSell, OrderTypeLimit, "0.00000001", "13144015921"}, limit,
			`{"pair_id":36,"amount":13144015921,"price":0.00000001,"type":"sell"}`},
		{"more digits than a float64", OrderRequest{11, SideSell, OrderTypeLimit, "2909177.99882283671", "123456789012345678.9"}, limit,
			`{"pair_id":11,"amount":123456789012345678.9,"price":2909177.99882283671,"type":"sell"}`},
		{"market sell", OrderRequest{12, SideSell, OrderTypeMarket, "", "0.00000001"}, market,
			`{"pair_id":12,"amount":0.00000001,"type":"sell"}`},
		{"market buy", OrderRequest{11, SideBuy, OrderTypeMarket, "", "500000"}, market,
			`{"pair_id":11,"amount":500000,"type":"buy"}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c, srv := newClient(t, reply(200, `{"data":{"order_id":12492304507},"status":0}`))
			got, err := c.PlaceOrder(t.Context(), tt.order)
			if err != nil || got != 12492304507 {
				t.Errorf("got %d, %v", got, err)
			}
			checkPrivate(t, srv, "POST", tt.path, tt.body)
		})
	}
}

func TestPlaceOrderInvalid(t *testing.T) {
	c, srv := newClient(t, reply(200, `{}`))
	change := func(f func(*OrderRequest)) OrderRequest { o := validOrder; f(&o); return o }
	orders := map[string]OrderRequest{
		"zero value":       {},
		"no pair":          change(func(o *OrderRequest) { o.PairID = 0 }),
		"no side":          change(func(o *OrderRequest) { o.Side = "" }),
		"unknown side":     change(func(o *OrderRequest) { o.Side = "Buy" }),
		"no type":          change(func(o *OrderRequest) { o.Type = "" }),
		"unknown type":     change(func(o *OrderRequest) { o.Type = "stop" }),
		"no price":         change(func(o *OrderRequest) { o.Price = "" }),
		"market and price": change(func(o *OrderRequest) { o.Type = OrderTypeMarket }),
	}
	for _, bad := range []string{"", "0", "0.00", "-1", "1e-8", "1,000", "abc", " 1", "1.", ".5", "+1", "NaN", "Infinity", "01", "1\n", "۱۲", `1,"type":"sell"`} {
		orders["amount "+bad] = change(func(o *OrderRequest) { o.Amount = bad })
		orders["price "+bad] = change(func(o *OrderRequest) { o.Price = bad })
	}
	for name, order := range orders {
		if id, err := c.PlaceOrder(t.Context(), order); err == nil || id != 0 {
			t.Errorf("%s: got %d and no error", name, id)
		}
	}
	if srv.count() != 0 || srv.logins != 0 {
		t.Error("a request was sent")
	}
}

func TestOrderErrors(t *testing.T) {
	for _, tt := range []struct {
		body, code, message string
		call                func(context.Context, *Client) error
	}{
		{`{"description":{"en":"100000 rial is required ","fa":"خطا"},"status":-9}`, "-9", "100000 rial is required",
			func(ctx context.Context, c *Client) error { _, err := c.PlaceOrder(ctx, validOrder); return err }},
		{`{"description":{"fa":"خطا در ثبت سفارش","en":"general error in submit"},"status":-11}`, "-11", "general error in submit",
			func(ctx context.Context, c *Client) error {
				_, err := c.PlaceOrder(ctx, OrderRequest{11, SideSell, OrderTypeMarket, "", "1"})
				return err
			}},
		{`{"description":{"en":"the order is not open","fa":"باز نیست"},"status":-3,"data":[]}`, "-3", "the order is not open",
			func(ctx context.Context, c *Client) error { return c.CancelOrder(ctx, 1) }},
	} {
		c, _ := newClient(t, reply(200, tt.body))
		err := tt.call(t.Context(), c)
		var e *APIError
		if !errors.As(err, &e) || e.StatusCode != 200 || e.Code != tt.code || e.Message != tt.message || string(e.Body) != tt.body {
			t.Errorf("got %#v", err)
		}
	}
}

// An accepted order whose response cannot be read must not look rejected.
func TestPlaceOrderUnreadableResponse(t *testing.T) {
	for body, want := range map[string]string{
		`{"status":0,"data":{}}`:                "the order was accepted, but its ID could not be read",
		`{"status":0,"data":[]}`:                "the order was accepted, but its ID could not be read",
		`{"status":0,"data":{"order_id":"x"}}`:  "the order was accepted, but its ID could not be read",
		`{"status":0,"data":{"order_id":null}}`: "the order was accepted, but its ID could not be read",
		`{"status":0,"data":{"order_id":811`:    "the order may have been accepted",
		`<html></html>`:                         "the order may have been accepted",
		``:                                      "the order may have been accepted",
	} {
		c, srv := newClient(t, reply(200, body), func(o *Options) { o.MaxRetries = 3 })
		id, err := c.PlaceOrder(t.Context(), validOrder)
		var apiErr *APIError
		var decodeErr *DecodeError
		if id != 0 || errors.As(err, &apiErr) || !errors.As(err, &decodeErr) {
			t.Errorf("%s: got %d, %T", body, id, err)
			continue
		}
		if !strings.HasPrefix(err.Error(), want) || string(decodeErr.Body) != body || decodeErr.StatusCode != 200 {
			t.Errorf("%s: got %q, body %q", body, err, decodeErr.Body)
		}
		if srv.count() != 1 {
			t.Errorf("%s: %d requests", body, srv.count())
		}
	}
}

// Calls that change something are sent exactly once, whatever happens.
func TestWritesNeverRetried(t *testing.T) {
	failures := map[string]http.HandlerFunc{
		"503": reply(503, ""), "429": reply(429, ""), "500": reply(500, ""), "401": reply(401, ""), "302": reply(302, ""),
		"connection lost": func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) },
		"truncated": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", "50")
			_, _ = io.WriteString(w, `{"sta`)
		},
	}
	for name, fail := range failures {
		c, srv := newClient(t, fail, func(o *Options) { o.MaxRetries = 3 })
		for _, e := range endpoints {
			if e.read {
				continue
			}
			before := srv.count()
			if err := e.call(t.Context(), c); err == nil {
				t.Errorf("%s, %s: no error", e.name, name)
			}
			if n := srv.count() - before; n != 1 {
				t.Errorf("%s, %s: sent %d times", e.name, name, n)
			}
		}
	}
}

func TestWriteTimeout(t *testing.T) {
	for _, e := range endpoints {
		if e.read {
			continue
		}
		c, srv := newClient(t, func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() },
			func(o *Options) { o.MaxRetries = 3 })
		if _, err := c.token(t.Context()); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
		err := e.call(ctx, c)
		cancel()
		if !errors.Is(err, context.DeadlineExceeded) || srv.count() != 1 {
			t.Errorf("%s: got %v after %d requests", e.name, err, srv.count())
		}
	}
}

func TestCancelOrder(t *testing.T) {
	c, srv := newClient(t, reply(200, `{"description":"ok","status":0,"data":[]}`))
	if err := c.CancelOrder(t.Context(), 12492304507); err != nil {
		t.Fatal(err)
	}
	checkPrivate(t, srv, "POST", "/v1.0/exchange/users/me/orders/12492304507/cancel", "")
}

func TestCancelAllOrders(t *testing.T) {
	c, srv := newClient(t, reply(200, `{"status":0,"data":[],"count":0}`))
	if err := c.CancelAllOrders(t.Context()); err != nil {
		t.Fatal(err)
	}
	checkPrivate(t, srv, "POST", "/v1.0/exchange/users/me/cancelAllOpenOrders", "")
}

func TestOrder(t *testing.T) {
	c, srv := newClient(t, reply(200, fixture(t, "order.json")))
	got, err := c.Order(t.Context(), 593992781)
	if err != nil {
		t.Fatal(err)
	}
	checkPrivate(t, srv, "GET", "/v1.0/exchange/users/me/orders2/593992781", "")
	check(t, *got, Order{
		ID: 593992781, PairID: 411, Pair: "silly dragon/rial", Side: SideSell, Type: OrderTypeLimit, State: OrderStateOpen,
		Price: "28999", Amount: "1452.36", QuoteAmount: "42116987", AveragePrice: "28999.001996681403",
		Filled: "0", FilledPercent: "0", TotalPayment: "0.00", NetReceived: "0", Fee: "0", FeeCurrencyID: 2,
		CreatedAt: time.Date(2024, 3, 25, 10, 39, 49, 0, time.UTC),
	})
}

func TestOrders(t *testing.T) {
	c, srv := newClient(t, reply(200, fixture(t, "orders.json")))
	got, err := c.Orders(t.Context(), OrdersQuery{
		PairIDs: []int64{11, 46}, Side: SideSell, State: OrderStateFilled, Offset: 20, Limit: 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	checkPrivate(t, srv, "POST", "/v1.0/exchange/users/me/orders3",
		`{"pairs":[11,46],"isBuy":false,"states":3,"offset":20,"limit":10}`)
	if got.Total != 729 || len(got.Orders) != 2 {
		t.Fatalf("got %d of %d orders", len(got.Orders), got.Total)
	}
	check(t, got.Orders[0], Order{
		ID: 811289310, PairID: 11, Pair: "tether/rial", Side: SideSell, Type: OrderTypeMarket, State: OrderStateFilled,
		Price: "661643", Amount: "2", QuoteAmount: "0", AveragePrice: "661643", Filled: "2", FilledPercent: "100",
		TotalPayment: "2.00", NetReceived: "1319977", Fee: "3308.21", FeeCurrencyID: 2,
		ReferenceID: "bd802366-1af0-4c0c-a862-6a2675cb5091", CreatedAt: time.Date(2024, 10, 22, 14, 41, 15, 0, time.UTC),
	})
	if o := got.Orders[1]; o.Amount != "70.46" || o.Side != SideBuy || o.TotalPayment != "0" || o.NetReceived != "0.00" {
		t.Errorf("got %+v", o)
	}
}

func TestOrdersQueryBody(t *testing.T) {
	for want, q := range map[string]OrdersQuery{
		`{}`:             {},
		`{"isBuy":true}`: {Side: SideBuy},
		`{"states":1}`:   {State: OrderStateOpen},
	} {
		c, srv := newClient(t, reply(200, `{"status":0,"count":0,"data":[]}`))
		page, err := c.Orders(t.Context(), q)
		if err != nil || page.Total != 0 || page.Orders == nil || len(page.Orders) != 0 {
			t.Errorf("%s: got %+v, %v", want, page, err)
		}
		if got := srv.only(t).body; got != want {
			t.Errorf("sent %s, want %s", got, want)
		}
	}
}

// A listing is a read, so it is repeated although it is a POST.
func TestOrdersRetried(t *testing.T) {
	inBubble(t, 0, sequence(reply(503, ""), reply(200, `{"status":0,"count":0,"data":[]}`)), func(t *testing.T, c *Client, s *server) {
		if _, err := c.Orders(t.Context(), OrdersQuery{State: 1}); err != nil {
			t.Error(err)
		}
		if s.count() != 2 || s.calls[0].body != s.calls[1].body {
			t.Errorf("got %+v", s.calls)
		}
	})
}

func TestOrdersBadRows(t *testing.T) {
	good := `{"id":1,"pair_id":11,"type_en":"buy","status_id":1,"amount":"1 usdt","filled_nr":0,"created_at_ms":1729608075}`
	c, _ := newClient(t, reply(200, `{"status":0,"count":1,"data":[`+good+`]}`))
	if _, err := c.Orders(t.Context(), OrdersQuery{}); err != nil {
		t.Fatal(err)
	}
	for old, bad := range map[string]string{
		`"id":1,`: ``, `"pair_id":11`: `"pair_id":0`, `"buy"`: `"خرید"`, `"status_id":1`: `"status_id":null`,
		`"1 usdt"`: `"usdt"`, `"amount":"1 usdt"`: `"amount":null`, `"filled_nr":0`: `"filled_nr":null`, `1729608075`: `"x"`,
	} {
		row := strings.Replace(good, old, bad, 1)
		c, _ := newClient(t, reply(200, `{"status":0,"count":1,"data":[`+row+`]}`))
		if got, err := c.Orders(t.Context(), OrdersQuery{}); err == nil {
			t.Errorf("%s: got %+v, want an error", row, got)
		}
		c, _ = newClient(t, reply(200, `{"status":0,"data":`+row+`}`))
		if got, err := c.Order(t.Context(), 1); err == nil {
			t.Errorf("%s: got %+v, want an error", row, got)
		}
	}
}

// orderPages serves orders 1..total in pages of at most size.
func orderPages(t *testing.T, total, size int) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var q struct{ Offset, Limit, States int }
		if err := json.NewDecoder(r.Body).Decode(&q); err != nil || q.States != OrderStateOpen {
			t.Errorf("got query %+v, %v", q, err)
		}
		var rows []string
		for id := q.Offset + 1; id <= min(q.Offset+min(q.Limit, size), total); id++ {
			rows = append(rows, fmt.Sprintf(`{"id":%d,"pair_id":11,"type_en":"buy","status_id":1,"amount":"1 usdt","filled_nr":0}`, id))
		}
		_, _ = fmt.Fprintf(w, `{"status":0,"count":%d,"data":[%s]}`, total, strings.Join(rows, ","))
	}
}

func TestOpenOrders(t *testing.T) {
	// The server may allow fewer orders per page than requested.
	c, srv := newClient(t, orderPages(t, 25, 10))
	got, err := c.OpenOrders(t.Context(), 11)
	if err != nil || len(got) != 25 || got[0].ID != 1 || got[24].ID != 25 {
		t.Errorf("got %d orders, %v", len(got), err)
	}
	if srv.count() != 3 || srv.calls[1].body != `{"pairs":[11],"states":1,"offset":10,"limit":100}` {
		t.Errorf("got %+v", srv.calls)
	}

	c, _ = newClient(t, orderPages(t, 0, 10))
	if got, err := c.OpenOrders(t.Context()); err != nil || got == nil || len(got) != 0 {
		t.Errorf("no orders: got %v, %v", got, err)
	}

	// A list that never ends is an error, not a partial result.
	c, _ = newClient(t, orderPages(t, 1000, 1))
	if got, err := c.OpenOrders(t.Context()); err == nil {
		t.Errorf("got %d orders, want an error", len(got))
	}
}
