package ramzinex

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
)

const (
	testKey    = "ApiKeyTest:0123456789abcdef"
	testSecret = "s3cr3t-0123456789"
	testToken  = "private-token-1"
	tokenPath  = "/v1.0/exchange/auth/api_key/getToken"
)

var errNotLoopback = errors.New("test guard: refusing a non-loopback address")

// loopbackOnly keeps default tests away from the real exchange.
type loopbackOnly struct{ next http.RoundTripper }

func (g loopbackOnly) RoundTrip(req *http.Request) (*http.Response, error) {
	if ip := net.ParseIP(req.URL.Hostname()); ip == nil || !ip.IsLoopback() {
		return nil, errNotLoopback
	}
	return g.next.RoundTrip(req)
}

// call is a request received by a test server.
type call struct {
	method, path, query, body string
	header                    http.Header
}

// server is a local exchange. It answers token requests itself and passes other
// requests to respond.
type server struct {
	mu      sync.Mutex
	calls   []call
	logins  int
	respond http.HandlerFunc
}

func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	r.Body = io.NopCloser(strings.NewReader(string(body)))
	c := call{r.Method, r.URL.EscapedPath(), r.URL.RawQuery, string(body), r.Header.Clone()}

	s.mu.Lock()
	login := r.URL.Path == tokenPath
	if login {
		s.logins++
	} else {
		s.calls = append(s.calls, c)
	}
	s.mu.Unlock()

	if login {
		_, _ = io.WriteString(w, `{"status":0,"data":{"token":"`+testToken+`"}}`)
		return
	}
	s.respond(w, r)
}

// only returns the single request that was received, without token requests.
func (s *server) only(t *testing.T) call {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.calls) != 1 {
		t.Fatalf("got %d requests, want 1", len(s.calls))
	}
	return s.calls[0]
}

func (s *server) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.calls)
}

// newClient returns a client for a new local server. All default tests build
// their clients here.
func newClient(t testing.TB, respond http.HandlerFunc, change ...func(*Options)) (*Client, *server) {
	t.Helper()
	srv := &server{respond: respond}
	return clientFor(t, srv, change...), srv
}

func clientFor(t testing.TB, handler http.Handler, change ...func(*Options)) *Client {
	t.Helper()
	ts := httptest.NewServer(handler)
	t.Cleanup(ts.Close)
	opts := Options{
		BaseURL:    ts.URL,
		APIKey:     testKey,
		APISecret:  testSecret,
		MaxRetries: -1,
		HTTPClient: &http.Client{Transport: loopbackOnly{ts.Client().Transport}},
	}
	for _, f := range change {
		f(&opts)
	}
	c, err := NewClient(opts)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// inMemory serves requests without a network, for tests that run in a synctest
// bubble, where time is virtual.
type inMemory struct{ handler http.Handler }

func (m inMemory) RoundTrip(req *http.Request) (*http.Response, error) {
	if err := req.Context().Err(); err != nil {
		return nil, err
	}
	rec := httptest.NewRecorder()
	m.handler.ServeHTTP(rec, req)
	return rec.Result(), nil
}

// inBubble runs f with virtual time and a client that uses no network.
func inBubble(t *testing.T, retries int, respond http.HandlerFunc, f func(t *testing.T, c *Client, s *server)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		srv := &server{respond: respond}
		c, err := NewClient(Options{
			BaseURL: "http://127.0.0.1", APIKey: testKey, APISecret: testSecret,
			MaxRetries: retries, HTTPClient: &http.Client{Transport: inMemory{srv}},
		})
		if err != nil {
			t.Fatal(err)
		}
		f(t, c, srv)
	})
}

func fixture(t testing.TB, name string) string {
	t.Helper()
	data, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func reply(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
}

// sequence answers each request with the next handler, repeating the last one.
func sequence(handlers ...http.HandlerFunc) http.HandlerFunc {
	var mu sync.Mutex
	next := 0
	return func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		h := handlers[min(next, len(handlers)-1)]
		next++
		mu.Unlock()
		h(w, r)
	}
}

// endpoints calls every method that sends a request, with valid arguments.
var endpoints = []struct {
	name    string
	private bool
	read    bool
	call    func(context.Context, *Client) error
}{
	{"Markets", false, true, func(ctx context.Context, c *Client) error { _, err := c.Markets(ctx); return err }},
	{"Market", false, true, func(ctx context.Context, c *Client) error { _, err := c.Market(ctx, 11); return err }},
	{"Currencies", false, true, func(ctx context.Context, c *Client) error { _, err := c.Currencies(ctx); return err }},
	{"Currency", false, true, func(ctx context.Context, c *Client) error { _, err := c.Currency(ctx, 9); return err }},
	{"OrderBook", false, true, func(ctx context.Context, c *Client) error { _, err := c.OrderBook(ctx, 11); return err }},
	{"OrderBooks", false, true, func(ctx context.Context, c *Client) error { _, err := c.OrderBooks(ctx); return err }},
	{"Trades", false, true, func(ctx context.Context, c *Client) error { _, err := c.Trades(ctx, 11); return err }},
	{"Tickers", false, true, func(ctx context.Context, c *Client) error { _, err := c.Tickers(ctx); return err }},
	{"BestPrice", false, true, func(ctx context.Context, c *Client) error { _, err := c.BestPrice(ctx, 11, SideBuy); return err }},
	{"Candles", false, true, func(ctx context.Context, c *Client) error { _, err := c.Candles(ctx, validCandles); return err }},
	{"Balances", true, true, func(ctx context.Context, c *Client) error { _, err := c.Balances(ctx); return err }},
	{"AvailableBalance", true, true, func(ctx context.Context, c *Client) error { _, err := c.AvailableBalance(ctx, 9); return err }},
	{"TotalBalance", true, true, func(ctx context.Context, c *Client) error { _, err := c.TotalBalance(ctx, 9); return err }},
	{"InOrdersBalance", true, true, func(ctx context.Context, c *Client) error { _, err := c.InOrdersBalance(ctx, 9); return err }},
	{"Fees", true, true, func(ctx context.Context, c *Client) error { _, err := c.Fees(ctx); return err }},
	{"Order", true, true, func(ctx context.Context, c *Client) error { _, err := c.Order(ctx, 1); return err }},
	{"Orders", true, true, func(ctx context.Context, c *Client) error { _, err := c.Orders(ctx, OrdersQuery{}); return err }},
	{"OpenOrders", true, true, func(ctx context.Context, c *Client) error { _, err := c.OpenOrders(ctx); return err }},
	{"PlaceOrder", true, false, func(ctx context.Context, c *Client) error { _, err := c.PlaceOrder(ctx, validOrder); return err }},
	{"CancelOrder", true, false, func(ctx context.Context, c *Client) error { return c.CancelOrder(ctx, 1) }},
	{"CancelAllOrders", true, false, func(ctx context.Context, c *Client) error { return c.CancelAllOrders(ctx) }},
}

var (
	validOrder = OrderRequest{PairID: 11, Side: SideBuy, Type: OrderTypeLimit, Price: "2900000", Amount: "1.5"}

	validCandles = CandlesRequest{
		Symbol: "usdtirr", Resolution: Resolution1h,
		From: unix(1797870000), To: unix(1797880000),
	}
)
