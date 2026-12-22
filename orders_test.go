package ramzinex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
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
	market := OrderRequest{11, SideSell, OrderTypeMarket, "", "1"}
	for _, tt := range []struct {
		body, code, message string
		call                func(context.Context, *Client) error
	}{
		{`{"description":{"en":"100000 rial is required ","fa":"خطا"},"status":-9}`, "-9", "100000 rial is required",
			func(ctx context.Context, c *Client) error { _, err := c.PlaceOrder(ctx, validOrder); return err }},
		{`{"description":{"fa":"خطا در ثبت سفارش","en":"general error in submit"},"status":-11}`, "-11", "general error in submit",
			func(ctx context.Context, c *Client) error { _, err := c.PlaceOrder(ctx, market); return err }},
		{`{"description":{"en":"the order is not open","fa":"باز نیست"},"status":-3,"data":[]}`, "-3", "the order is not open",
			func(ctx context.Context, c *Client) error { return c.CancelOrder(ctx, 1) }},
	} {
		c, _ := newClient(t, reply(200, tt.body))
		err := tt.call(t.Context(), c)
		var e *APIError
		if !errors.As(err, &e) || e.StatusCode != 200 || e.Code != tt.code || e.Message != tt.message || string(e.Body) != tt.body {
			t.Errorf("got %#v", err)
		}
		if errors.Is(err, ErrOutcomeUnknown) {
			t.Errorf("a clear refusal is reported as unknown: %v", err)
		}
	}
}

// broken sends a response that ends too early.
func broken(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(len(body)+50))
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
}

// Every write must tell apart what was refused and what may have happened, and
// is sent exactly once in any case.
func TestWriteOutcome(t *testing.T) {
	lost := func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }
	for _, tt := range []struct {
		name    string
		respond http.HandlerFunc
		unknown bool
		status  int // Of the APIError or DecodeError. 0: there is neither.
		id      int64
	}{
		{"documented refusal", reply(200, `{"status":-9,"description":"no"}`), false, 200, 0},
		{"refusal without a list", reply(200, `{"status":-1,"data":[]}`), false, 200, 0},
		{"400", reply(400, `{"error":"bad"}`), false, 400, 0},
		{"400 with a code", reply(400, `{"status":-9}`), false, 400, 0},
		{"401", reply(401, ``), false, 401, 0},
		{"401 broken off", broken(401, ``), false, 401, 0},
		{"403 HTML", reply(403, `<html>`), false, 403, 0},
		{"404", reply(404, `{"status":404,"message":"no"}`), false, 404, 0},
		{"429", reply(429, ``), false, 429, 0},

		{"302", reply(302, ``), true, 302, 0},
		{"408", reply(408, ``), true, 408, 0},
		{"500", reply(500, `{"status":500,"message":{"en":"server error","fa":""}}`), true, 500, 0},
		{"500 with a code", reply(500, `{"status":-9}`), true, 500, 0},
		{"502", reply(502, `<html>`), true, 502, 0},
		{"503", reply(503, ``), true, 503, 0},
		{"504", reply(504, `{"status":504,"message":"Gateway Timeout"}`), true, 504, 0},
		{"504 inside 200", reply(200, `{"status":504,"message":"Gateway Timeout"}`), true, 200, 0},
		{"504 inside 400", reply(400, `{"status":504}`), true, 400, 0},
		{"408 inside 400", reply(400, `{"status":408}`), true, 400, 0},
		{"400 with a success", reply(400, `{"status":0}`), true, 400, 0},
		{"connection lost", lost, true, 0, 0},
		{"broken off", broken(200, `{"sta`), true, 200, 0},
		{"refusal broken off", broken(400, `{"status":-9,`), true, 400, 0},
		{"empty", reply(200, ``), true, 200, 0},
		{"no content", reply(204, ``), true, 204, 0},
		{"null", reply(200, `null`), true, 200, 0},
		{"list", reply(200, `[]`), true, 200, 0},
		{"HTML", reply(200, `<html>`), true, 200, 0},
		{"status is not a number", reply(200, `{"status":true}`), true, 200, 0},
		{"too large", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(make([]byte, maxResponseBytes+1)) }, true, 200, 0},

		{"refusal with an ID", reply(200, `{"status":-9,"data":{"order_id":5}}`), true, 200, 5},
		{"other status with an ID", reply(200, `{"status":200,"data":{"order_id":5}}`), true, 200, 5},
		{"quoted ID", reply(500, `{"status":0,"data":{"order_id":"5"}}`), true, 500, 5},
		{"trailing data", reply(200, `{"status":0,"data":{"order_id":5}} x`), true, 200, 5},
		{"broken off after the ID", broken(200, `{"status":0,"data":{"order_id":5}}`), true, 200, 5},
		{"cut ID", reply(200, `{"status":0,"data":{"order_id":5`), true, 200, 0},
		{"negative ID", reply(500, `{"data":{"order_id":-5}}`), true, 500, 0},
		{"huge ID", reply(500, `{"data":{"order_id":99999999999999999999}}`), true, 500, 0},
	} {
		c, srv := newClient(t, tt.respond, func(o *Options) { o.MaxRetries = 3 })
		if tt.name == "too large" {
			tt.status = 200
		}
		for _, e := range endpoints {
			if e.read {
				continue
			}
			before := srv.count()
			err := e.call(t.Context(), c)
			if err == nil {
				t.Errorf("%s, %s: no error", e.name, tt.name)
				continue
			}
			if n := srv.count() - before; n != 1 {
				t.Errorf("%s, %s: sent %d times", e.name, tt.name, n)
			}
			var outcome *OutcomeError
			if errors.Is(err, ErrOutcomeUnknown) != tt.unknown || errors.As(err, &outcome) != tt.unknown {
				t.Errorf("%s, %s: unknown = %v: %v", e.name, tt.name, !tt.unknown, err)
			}
			if outcome != nil && outcome.OrderID != tt.id {
				t.Errorf("%s, %s: order ID %d, want %d", e.name, tt.name, outcome.OrderID, tt.id)
			}
			status := 0
			var apiErr *APIError
			var decodeErr *DecodeError
			if errors.As(err, &apiErr) {
				status = apiErr.StatusCode
			} else if errors.As(err, &decodeErr) {
				status = decodeErr.StatusCode
			}
			if status != tt.status {
				t.Errorf("%s, %s: HTTP status %d, want %d", e.name, tt.name, status, tt.status)
			}
		}
	}
}

// Without an ID or a status, success is not certain. The exchange's success
// marker stays visible in DecodeError.Code.
func TestPlaceOrderWithoutID(t *testing.T) {
	for _, body := range []string{
		`{"status":0,"data":{}}`, `{"status":0,"data":[]}`, `{"status":0}`, `{"status":0,"data":{"order_id":"x"}}`,
		`{"status":0,"data":{"order_id":null}}`, `{"status":0,"data":{"order_id":0}}`,
	} {
		c, _ := newClient(t, reply(200, body))
		id, err := c.PlaceOrder(t.Context(), validOrder)
		var e *DecodeError
		if id != 0 || !errors.Is(err, ErrOutcomeUnknown) || !errors.As(err, &e) || e.Code != "0" || string(e.Body) != body {
			t.Errorf("%s: got %d, %v", body, id, err)
		}
	}
}

// Nothing was sent, so nothing is unknown.
func TestNotSentIsNotUnknown(t *testing.T) {
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	for name, tt := range map[string]struct {
		ctx     context.Context
		respond http.Handler
		login   bool
	}{
		"canceled before the login": {canceled, reply(200, `{}`), false},
		"canceled after the login":  {canceled, reply(200, `{"status":0,"data":{"token":"t"}}`), true},
		"login lost":                {t.Context(), broken(200, `{`), false},
		"login failed":              {t.Context(), reply(500, `{"data":{"order_id":5}}`), false},
	} {
		for _, e := range endpoints {
			if e.read {
				continue
			}
			c := clientFor(t, tt.respond)
			if tt.login {
				if _, err := c.token(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
			if err := e.call(tt.ctx, c); err == nil || errors.Is(err, ErrOutcomeUnknown) {
				t.Errorf("%s, %s: got %v", e.name, name, err)
			}
		}
	}
	c, _ := newClient(t, reply(200, `{}`))
	if _, err := c.PlaceOrder(t.Context(), OrderRequest{}); err == nil || errors.Is(err, ErrOutcomeUnknown) {
		t.Errorf("invalid order: got %v", err)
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
		if !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, ErrOutcomeUnknown) || srv.count() != 1 {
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
