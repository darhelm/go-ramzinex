package ramzinex

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

func unix(s int64) time.Time { return time.Unix(s, 0).UTC() }

func TestGuardBlocksRealExchange(t *testing.T) {
	c, err := NewClient(Options{HTTPClient: &http.Client{Transport: loopbackOnly{http.DefaultTransport}}, MaxRetries: -1})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range endpoints {
		if e.private {
			continue
		}
		if err := e.call(t.Context(), c); !errors.Is(err, errNotLoopback) {
			t.Errorf("%s: got %v, want the guard's error", e.name, err)
		}
	}
}

// The table must list every exported method that sends requests.
func TestEndpointTableIsComplete(t *testing.T) {
	listed := map[string]bool{}
	for _, e := range endpoints {
		listed[e.name] = true
	}
	typ := reflect.TypeFor[*Client]()
	other := map[string]bool{"Format": true, "LogValue": true, "String": true}
	for i := range typ.NumMethod() {
		if name := typ.Method(i).Name; !listed[name] && !other[name] {
			t.Errorf("method %s is not in the endpoints table", name)
		}
	}
}

func TestNewClientZeroOptions(t *testing.T) {
	c, err := NewClient(Options{})
	if err != nil {
		t.Fatal(err)
	}
	if c.hidden().baseURL != DefaultBaseURL || c.hidden().marketDataURL != DefaultMarketDataURL {
		t.Errorf("got URLs %q and %q", c.hidden().baseURL, c.hidden().marketDataURL)
	}
	if c.hidden().http.Timeout != 10*time.Second || c.maxRetries != 2 || c.userAgent != "go-ramzinex/"+Version {
		t.Errorf("got timeout %v, retries %d, user agent %q", c.hidden().http.Timeout, c.maxRetries, c.userAgent)
	}
	if tr := c.hidden().http.Transport.(*http.Transport); tr.MaxIdleConnsPerHost != 32 || tr == http.DefaultTransport {
		t.Error("the default transport is not a tuned copy")
	}
}

func TestNewClientBadOptions(t *testing.T) {
	for name, opts := range map[string]Options{
		"relative BaseURL":      {BaseURL: "api.ramzinex.ir"},
		"BaseURL scheme":        {BaseURL: "ftp://127.0.0.1"},
		"BaseURL with query":    {BaseURL: "https://127.0.0.1/?a=1"},
		"BaseURL with ?":        {BaseURL: "https://127.0.0.1?"},
		"BaseURL with #":        {BaseURL: "https://127.0.0.1#"},
		"BaseURL with fragment": {BaseURL: "https://127.0.0.1/#a"},
		"MarketDataURL with ?":  {MarketDataURL: "https://127.0.0.1/?"},
		"MarketDataURL with #":  {MarketDataURL: "https://127.0.0.1/#"},
		"unparsable BaseURL":    {BaseURL: "https://127.0.0.1:x"},
		"MarketDataURL":         {MarketDataURL: "nope"},
		"key without secret":    {APIKey: testKey},
		"secret without key":    {APISecret: testSecret},
		"key with a line break": {APIKey: testKey + "\n", APISecret: testSecret},
		"key with \\r":          {APIKey: testKey + "\r", APISecret: testSecret},
		"secret with \\n":       {APIKey: testKey, APISecret: testSecret + "\n"},
		"secret with \\r":       {APIKey: testKey, APISecret: testSecret + "\r"},
		"key with a space":      {APIKey: " " + testKey, APISecret: testSecret},
		"key with a zero byte":  {APIKey: testKey + "\x00", APISecret: testSecret},
		"key with DEL":          {APIKey: testKey + "\x7f", APISecret: testSecret},
		"key is not ASCII":      {APIKey: testKey + "é", APISecret: testSecret},
		"redacted key":          {APIKey: "[redacted]", APISecret: testSecret},
		"redacted URL":          {BaseURL: "https://a.test/[redacted]"},
		"redacted secret":       {APIKey: testKey, APISecret: "[redacted]"},
		"user agent":            {UserAgent: "a\nb"},
		"negative timeout":      {Timeout: -1},
	} {
		c, err := NewClient(opts)
		if err == nil || c != nil {
			t.Errorf("%s: got no error", name)
			continue
		}
		if strings.Contains(err.Error(), testKey) || strings.Contains(err.Error(), testSecret) {
			t.Errorf("%s: error contains a credential: %v", name, err)
		}
	}
}

func TestHosts(t *testing.T) {
	var api, market []string
	record := func(list *[]string) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			*list = append(*list, r.URL.Path)
			w.WriteHeader(http.StatusTeapot)
		})
	}
	apiServer, marketServer := httptest.NewServer(record(&api)), httptest.NewServer(record(&market))
	defer apiServer.Close()
	defer marketServer.Close()

	c, err := NewClient(Options{BaseURL: apiServer.URL + "/root/", MarketDataURL: marketServer.URL, MaxRetries: -1})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = c.Markets(t.Context())
	_, _ = c.OrderBook(t.Context(), 11)
	if want := []string{"/root/v2.0/exchange/pairs"}; !reflect.DeepEqual(api, want) {
		t.Errorf("API host got %v, want %v", api, want)
	}
	if want := []string{"/v1.0/exchange/orderbooks/11/buys_sells"}; !reflect.DeepEqual(market, want) {
		t.Errorf("market data host got %v, want %v", market, want)
	}
}

func TestCallerHTTPClientUnchanged(t *testing.T) {
	own := &http.Client{Timeout: 3 * time.Second}
	c, err := NewClient(Options{HTTPClient: own, Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if own.CheckRedirect != nil || own.Transport != nil || own.Timeout != 3*time.Second {
		t.Error("the caller's http.Client was changed")
	}
	if c.hidden().http.Timeout != 3*time.Second {
		t.Errorf("Timeout replaced the caller's: %v", c.hidden().http.Timeout)
	}
}

func TestPrivateWithoutCredentials(t *testing.T) {
	c, srv := newClient(t, reply(200, `{}`), func(o *Options) { o.APIKey, o.APISecret = "", "" })
	for _, e := range endpoints {
		if e.private {
			if err := e.call(t.Context(), c); !errors.Is(err, ErrNoCredentials) {
				t.Errorf("%s: got %v", e.name, err)
			}
		}
	}
	if srv.count() != 0 || srv.logins != 0 {
		t.Error("a request was sent")
	}
}

func TestPublicCallsSendNoCredentials(t *testing.T) {
	c, srv := newClient(t, reply(500, ``), func(o *Options) { o.UserAgent = "bot/1" })
	for _, e := range endpoints {
		if !e.private {
			_ = e.call(t.Context(), c)
		}
	}
	for _, r := range srv.calls {
		if r.header.Get("x-api-key") != "" || r.header.Get("Authorization2") != "" || r.header.Get("Content-Type") != "" {
			t.Errorf("%s: unexpected headers %v", r.path, r.header)
		}
		if r.header.Get("User-Agent") != "bot/1" || r.header.Get("Accept") != "application/json" {
			t.Errorf("%s: missing headers in %v", r.path, r.header)
		}
	}
	if srv.logins != 0 {
		t.Error("a public call requested a token")
	}
}

func TestRetryReads(t *testing.T) {
	ok := reply(200, `{"status":0,"data":2915001}`)
	for name, first := range map[string]http.HandlerFunc{
		"503": reply(503, "busy"), "500": reply(500, ""), "429": reply(429, ""),
		"connection lost": func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) },
	} {
		t.Run(name, func(t *testing.T) {
			c, srv := newClient(t, sequence(first, ok), func(o *Options) { o.MaxRetries = 1 })
			got, err := c.BestPrice(t.Context(), 11, SideBuy)
			if err != nil || got != "2915001" || srv.count() != 2 {
				t.Errorf("got %q, %v after %d requests", got, err, srv.count())
			}
		})
	}
}

func TestRetryLimit(t *testing.T) {
	inBubble(t, 0, reply(503, ``), func(t *testing.T, c *Client, s *server) {
		_, err := c.Markets(t.Context())
		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.StatusCode != 503 || s.count() != 3 {
			t.Errorf("got %v after %d requests, want HTTP 503 after 3", err, s.count())
		}
	})
}

func TestNoRetryOnOtherStatus(t *testing.T) {
	inBubble(t, 0, reply(400, `{"error":"Invalid pair_id"}`), func(t *testing.T, c *Client, s *server) {
		if _, err := c.Trades(t.Context(), 1); err == nil || s.count() != 1 {
			t.Errorf("got %v after %d requests", err, s.count())
		}
	})
}

func TestRetryAfterHonoured(t *testing.T) {
	limited := func(after string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Retry-After", after)
			w.WriteHeader(429)
		}
	}
	ok := reply(200, `{"status":0,"data":1}`)

	inBubble(t, 0, sequence(limited("7"), ok), func(t *testing.T, c *Client, s *server) {
		start := time.Now()
		_, err := c.BestPrice(t.Context(), 11, SideBuy)
		if waited := time.Since(start); err != nil || waited != 7*time.Second {
			t.Errorf("waited %v, error %v", waited, err)
		}
	})
	for _, tooLong := range []string{"61", "3600", "99999999999", "99999999999999999999", "Fri, 31 Dec 9999 23:59:59 GMT"} {
		inBubble(t, 0, limited(tooLong), func(t *testing.T, c *Client, s *server) {
			start := time.Now()
			_, err := c.BestPrice(t.Context(), 11, SideBuy)
			if !errors.Is(err, ErrRateLimited) || time.Since(start) != 0 || s.count() != 1 {
				t.Errorf("%s: got %v after %v and %d requests", tooLong, err, time.Since(start), s.count())
			}
		})
	}
}

func TestRetryDelay(t *testing.T) {
	for attempt, limit := range []time.Duration{200, 400, 800, 1600, 3200, 5000, 5000} {
		limit *= time.Millisecond
		for range 50 {
			if d, ok := retryDelay(attempt, nil); !ok || d <= 0 || d > limit {
				t.Fatalf("attempt %d: got %v, want at most %v", attempt, d, limit)
			}
		}
	}
	if d, ok := retryDelay(1000, nil); !ok || d <= 0 || d > maxBackoff {
		t.Errorf("attempt 1000: got %v", d)
	}
	now := unix(1797870000)
	for value, want := range map[string]time.Duration{
		"":  0,
		"5": 5 * time.Second,
		now.Add(9 * time.Second).Format(http.TimeFormat): 9 * time.Second,
		"soon": 0, "-5": 0, "-99999999999999999999": 0,
		"60": time.Minute, "61": maxRetryAfter + time.Second,
		"99999999999": maxRetryAfter + time.Second, "99999999999999999999": maxRetryAfter + time.Second,
	} {
		if got := retryAfter(value, now); got != want {
			t.Errorf("Retry-After %q: got %v, want %v", value, got, want)
		}
	}
}

func TestContextCancelStopsRetry(t *testing.T) {
	limited := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "30")
		w.WriteHeader(429)
	}
	inBubble(t, 0, limited, func(t *testing.T, c *Client, s *server) {
		ctx, cancel := context.WithCancel(t.Context())
		time.AfterFunc(time.Second, cancel)
		start := time.Now()
		_, err := c.Markets(ctx)
		if !errors.Is(err, context.Canceled) || !errors.Is(err, ErrRateLimited) {
			t.Errorf("got %v, want the cancellation and the last failure", err)
		}
		if s.count() != 1 || time.Since(start) != time.Second {
			t.Errorf("%d requests in %v", s.count(), time.Since(start))
		}
	})
	// A wait that would pass the deadline is not started.
	inBubble(t, 0, limited, func(t *testing.T, c *Client, s *server) {
		for timeout, want := range map[time.Duration]time.Duration{29 * time.Second: 0, 30 * time.Second: 0, 31 * time.Second: 30 * time.Second} {
			ctx, cancel := context.WithTimeout(t.Context(), timeout)
			start := time.Now()
			if _, err := c.Markets(ctx); !errors.Is(err, ErrRateLimited) || time.Since(start) != want {
				t.Errorf("%v: got %v after %v, want %v", timeout, err, time.Since(start), want)
			}
			cancel()
		}
	})
}

func TestCanceledContext(t *testing.T) {
	c, srv := newClient(t, reply(200, `{}`))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, e := range endpoints {
		if err := e.call(ctx, c); !errors.Is(err, context.Canceled) {
			t.Errorf("%s: got %v", e.name, err)
		}
	}
	if srv.count() != 0 {
		t.Errorf("%d requests were sent", srv.count())
	}
}

func TestTimeout(t *testing.T) {
	block := func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }
	ts := httptest.NewServer(http.HandlerFunc(block))
	defer ts.Close()
	c, err := NewClient(Options{BaseURL: ts.URL, Timeout: 20 * time.Millisecond, MaxRetries: -1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Markets(t.Context()); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("got %v", err)
	}
}

func TestCanceledDuringRequest(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	c, srv := newClient(t, func(http.ResponseWriter, *http.Request) {
		cancel()
		panic(http.ErrAbortHandler)
	}, func(o *Options) { o.MaxRetries = 5 })
	_, err := c.Markets(ctx)
	if !errors.Is(err, context.Canceled) && !errors.Is(err, io.EOF) || strings.Contains(err.Error(), "waiting to retry") || srv.count() != 1 {
		t.Errorf("got %v after %d requests", err, srv.count())
	}
}

func TestTruncatedResponse(t *testing.T) {
	c, srv := newClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "100")
		_, _ = io.WriteString(w, `{"status":0,`)
	}, func(o *Options) { o.MaxRetries = 1 })
	if _, err := c.Markets(t.Context()); !errors.Is(err, io.ErrUnexpectedEOF) || srv.count() != 2 {
		t.Errorf("got %v after %d requests", err, srv.count())
	}
}

// A response that broke off keeps its status, and a 4xx is not repeated.
func TestTruncatedStatus(t *testing.T) {
	for status, requests := range map[int]int{200: 2, 400: 1, 404: 1, 503: 2} {
		c, srv := newClient(t, broken(status, `{"status":-1,`), func(o *Options) { o.MaxRetries = 1 })
		_, err := c.OrderBook(t.Context(), 11)
		if !errors.Is(err, io.ErrUnexpectedEOF) || !strings.Contains(err.Error(), fmt.Sprintf("HTTP %d", status)) || srv.count() != requests {
			t.Errorf("%d: got %v after %d requests, want %d", status, err, srv.count(), requests)
		}
	}
}

func TestResponseTooLarge(t *testing.T) {
	c, srv := newClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(make([]byte, maxResponseBytes+1))
	}, func(o *Options) { o.MaxRetries = 1 })
	if _, err := c.Markets(t.Context()); err == nil || !strings.Contains(err.Error(), "larger than") || srv.count() != 1 {
		t.Errorf("got %v after %d requests", err, srv.count())
	}
}

// Credentials must not follow a redirect to another host, nor to plain http.
func TestRedirects(t *testing.T) {
	leaked := 0
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { leaked++ }))
	defer other.Close()

	for _, status := range []int{301, 302, 303, 307, 308} {
		c, _ := newClient(t, func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, other.URL, status)
		})
		for _, e := range endpoints {
			var apiErr *APIError
			if err := e.call(t.Context(), c); !errors.As(err, &apiErr) || apiErr.StatusCode != status {
				t.Errorf("%d %s: got %v", status, e.name, err)
			}
		}
	}

	// The token request itself carries the secret.
	c := clientFor(t, http.RedirectHandler(other.URL, 307))
	if _, err := c.Balances(t.Context()); err == nil {
		t.Error("a redirected token request succeeded")
	}
	if leaked != 0 {
		t.Errorf("%d requests reached the other host", leaked)
	}
}

func TestRedirectPolicy(t *testing.T) {
	policy := sameHostRedirects(nil)
	get := func(method, url string) *http.Request { return httptest.NewRequest(method, url, nil) }
	first := get("GET", "https://a.test/x")
	for _, tt := range []struct {
		name    string
		req     *http.Request
		via     []*http.Request
		allowed bool
	}{
		{"same host", get("GET", "https://a.test/y"), []*http.Request{first}, true},
		{"other host", get("GET", "https://b.test/x"), []*http.Request{first}, false},
		{"other port", get("GET", "https://a.test:8443/x"), []*http.Request{first}, false},
		{"plain http", get("GET", "http://a.test/x"), []*http.Request{first}, false},
		{"after a POST", get("GET", "https://a.test/x"), []*http.Request{get("POST", "https://a.test/x")}, false},
		{"loop", get("GET", "https://a.test/x"), []*http.Request{first, first, first, first, first, first}, false},
	} {
		if got := policy(tt.req, tt.via) == nil; got != tt.allowed {
			t.Errorf("%s: allowed = %v", tt.name, got)
		}
	}

	own := errors.New("own policy")
	if err := sameHostRedirects(func(*http.Request, []*http.Request) error { return own })(first, []*http.Request{first}); err != own {
		t.Errorf("the caller's policy was not used: %v", err)
	}
}

func TestSameHostRedirectIsFollowed(t *testing.T) {
	c, srv := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/moved") {
			http.Redirect(w, r, r.URL.Path+"/moved", http.StatusFound)
			return
		}
		_, _ = io.WriteString(w, `{"status":0,"data":5}`)
	})
	if got, err := c.AvailableBalance(t.Context(), 9); err != nil || got != "5" || srv.count() != 2 {
		t.Errorf("got %q, %v", got, err)
	}
}

func TestVersionFile(t *testing.T) {
	data, err := os.ReadFile("version")
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(data)); got != Version {
		t.Errorf("version file says %q, Version is %q", got, Version)
	}
}
