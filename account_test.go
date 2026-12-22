package ramzinex

import (
	"strings"
	"testing"
)

// checkPrivate verifies the one request of a private call, apart from the token
// request.
func checkPrivate(t *testing.T, srv *server, method, path, body string) {
	t.Helper()
	got := srv.only(t)
	if got.method != method || got.path != path || got.query != "" || got.body != body {
		t.Errorf("got %s %s?%s %s, want %s %s %s", got.method, got.path, got.query, got.body, method, path, body)
	}
	if got.header.Get("x-api-key") != testKey || got.header.Get("Authorization2") != "Bearer "+testToken {
		t.Errorf("wrong credentials in %v", got.header)
	}
	if wantType := map[bool]string{true: "application/json"}[body != ""]; got.header.Get("Content-Type") != wantType {
		t.Errorf("got Content-Type %q, want %q", got.header.Get("Content-Type"), wantType)
	}
}

func TestBalances(t *testing.T) {
	c, srv := newClient(t, reply(200, fixture(t, "balances.json")))
	got, err := c.Balances(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	checkPrivate(t, srv, "GET", "/v1.0/exchange/users/me/funds/summaryDesktop", "")
	check(t, got, []Balance{{1, "0.0001", "0"}, {2, "11190038", "7664794"}, {3, "0", "0"}, {4, "0.0001", "0"}, {5, "0", "0"}})
}

func TestBalancesEmpty(t *testing.T) {
	c, _ := newClient(t, reply(200, `{"status":0,"data":[]}`))
	if got, err := c.Balances(t.Context()); err != nil || got == nil || len(got) != 0 {
		t.Errorf("got %v, %v", got, err)
	}
	for _, row := range []string{`{"currency_id":1,"total_nr":null,"in_order_nr":0}`, `{"currency_id":1,"total_nr":1}`, `{"total_nr":1,"in_order_nr":0}`} {
		c, _ := newClient(t, reply(200, `{"status":0,"data":[`+row+`]}`))
		if got, err := c.Balances(t.Context()); err == nil {
			t.Errorf("%s: got %v, want an error", row, got)
		}
	}
}

func TestCurrencyBalances(t *testing.T) {
	c, srv := newClient(t, reply(200, `{"status":0,"data":6.280}`))
	ctx := t.Context()
	for _, tt := range []struct {
		path string
		call func() (string, error)
	}{
		{"available", func() (string, error) { return c.AvailableBalance(ctx, 9) }},
		{"total", func() (string, error) { return c.TotalBalance(ctx, 9) }},
		{"in_orders", func() (string, error) { return c.InOrdersBalance(ctx, 9) }},
	} {
		srv.calls = nil
		got, err := tt.call()
		if err != nil || got != "6.280" {
			t.Errorf("%s: got %q, %v", tt.path, got, err)
		}
		checkPrivate(t, srv, "GET", "/v1.0/exchange/users/me/funds/"+tt.path+"/currency/9", "")
	}
}

func TestFees(t *testing.T) {
	body := fixture(t, "fees.json")
	c, srv := newClient(t, reply(200, body))
	got, err := c.Fees(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	checkPrivate(t, srv, "GET", "/v2.0/exchange/user/fee", "")
	check(t, *got, Fees{
		Quotes:  map[string]Fee{"rial": {"0.2", "0.25"}, "tether": {"0.1", "0.1"}},
		Markets: map[int64]Fee{339: {"1", "1"}, 262: {"1", "1"}, 91: {"1", "1"}, 614: {"0", "0"}, 309: {"0.25", "0.25"}},
	})

	c, _ = newClient(t, reply(200, `{"status":0,"data":{"quotes":{"rial":{"makerPercent":1,"takerPercent":2}},"special_markets":[]}}`))
	if got, err = c.Fees(t.Context()); err != nil {
		t.Fatal(err)
	}
	check(t, *got, Fees{Quotes: map[string]Fee{"rial": {"1", "2"}}, Markets: map[int64]Fee{}})

	c, _ = newClient(t, reply(200, strings.Replace(body, `"makerPercent":0.2,`, "", 1)))
	if got, err := c.Fees(t.Context()); err == nil {
		t.Errorf("got %+v, want an error", got)
	}
}
