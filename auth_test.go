package ramzinex

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func jwt(exp int64, id string) string {
	encode := base64.RawURLEncoding.EncodeToString
	return encode([]byte(`{"alg":"RS256"}`)) + "." + encode(fmt.Appendf(nil, `{"exp":%d,"sid":%q}`, exp, id)) + ".c2ln"
}

// tokenServer issues a new token per login and accepts only the latest one.
type tokenServer struct {
	issue  func(n int) string
	logins atomic.Int32
	reads  atomic.Int32
	valid  atomic.Value
}

func (s *tokenServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == tokenPath {
		token := s.issue(int(s.logins.Add(1)))
		s.valid.Store(token)
		_, _ = io.WriteString(w, `{"status":0,"data":{"token":"`+token+`"}}`)
		return
	}
	s.reads.Add(1)
	if valid, _ := s.valid.Load().(string); r.Header.Get("Authorization2") != "Bearer "+valid {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	_, _ = io.WriteString(w, `{"status":0,"data":1.50}`)
}

func TestTokenRequest(t *testing.T) {
	var login, read call
	c := clientFor(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got := call{r.Method, r.URL.Path, r.URL.RawQuery, string(body), r.Header.Clone()}
		if r.URL.Path == tokenPath {
			login = got
			_, _ = io.WriteString(w, `{"status":0,"data":{"token":"abc"}}`)
			return
		}
		read = got
		_, _ = io.WriteString(w, `{"status":0,"data":6.28}`)
	}))
	got, err := c.AvailableBalance(t.Context(), 9)
	if err != nil || got != "6.28" {
		t.Fatalf("got %q, %v", got, err)
	}
	if want := `{"api_key":"` + testKey + `","secret":"` + testSecret + `"}`; login.method != "POST" || login.body != want {
		t.Errorf("token request: %s %s", login.method, login.body)
	}
	if login.header.Get("Content-Type") != "application/json" || login.header.Get("x-api-key") != "" {
		t.Errorf("token request headers: %v", login.header)
	}
	if read.header.Get("x-api-key") != testKey || read.header.Get("Authorization2") != "Bearer abc" {
		t.Errorf("private headers: %v", read.header)
	}
}

func TestConcurrentFirstCallLogsInOnce(t *testing.T) {
	srv := &tokenServer{issue: func(int) string { time.Sleep(5 * time.Millisecond); return jwt(time.Now().Unix()+3600, "a") }}
	c := clientFor(t, srv)
	var wg sync.WaitGroup
	for range 50 {
		wg.Go(func() {
			if got, err := c.AvailableBalance(t.Context(), 9); err != nil || got != "1.50" {
				t.Errorf("got %q, %v", got, err)
			}
		})
	}
	wg.Wait()
	if n := srv.logins.Load(); n != 1 {
		t.Errorf("%d logins, want 1", n)
	}
}

func TestExpiringTokenRenewed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		srv := &tokenServer{issue: func(n int) string { return jwt(time.Now().Unix()+3600, fmt.Sprint(n)) }}
		c, err := NewClient(Options{BaseURL: "http://127.0.0.1", APIKey: testKey, APISecret: testSecret, HTTPClient: &http.Client{Transport: inMemory{srv}}})
		if err != nil {
			t.Fatal(err)
		}
		for _, step := range []struct {
			wait   time.Duration
			logins int32
		}{{0, 1}, {59 * time.Minute, 1}, {31 * time.Second, 2}, {time.Minute, 2}} {
			time.Sleep(step.wait)
			if _, err := c.TotalBalance(t.Context(), 9); err != nil {
				t.Fatal(err)
			}
			if n := srv.logins.Load(); n != step.logins {
				t.Errorf("after %v: %d logins, want %d", step.wait, n, step.logins)
			}
		}
		if srv.reads.Load() != 4 {
			t.Errorf("%d reads, want 4: a token was rejected", srv.reads.Load())
		}
	})
}

// A token revoked by the server is replaced once for a read, by one login even
// under concurrent use.
func TestExpiredTokenRenewed(t *testing.T) {
	srv := &tokenServer{issue: func(n int) string { return fmt.Sprintf("opaque-%d", n) }}
	c := clientFor(t, srv)
	if _, err := c.TotalBalance(t.Context(), 9); err != nil {
		t.Fatal(err)
	}
	srv.valid.Store("revoked")
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			if _, err := c.TotalBalance(t.Context(), 9); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if n := srv.logins.Load(); n != 2 {
		t.Errorf("%d logins, want 2", n)
	}
}

// If even new tokens are rejected, calls must not log in again and again.
func TestRejectedTokensCooldown(t *testing.T) {
	inBubble(t, 0, reply(401, ``), func(t *testing.T, c *Client, s *server) {
		calls := func(want int) {
			t.Helper()
			for range 10 {
				if _, err := c.Balances(t.Context()); !errors.Is(err, ErrUnauthorized) {
					t.Errorf("got %v", err)
				}
				_, err := c.PlaceOrder(t.Context(), validOrder)
				if !errors.Is(err, ErrUnauthorized) || errors.Is(err, ErrOutcomeUnknown) {
					t.Errorf("got %v", err)
				}
			}
			if s.logins != want || s.count() != want {
				t.Errorf("%d logins and %d calls, want %d of each", s.logins, s.count(), want)
			}
		}
		calls(1)
		time.Sleep(loginCooldown)
		calls(1)
		time.Sleep(time.Millisecond)
		calls(2)
	})
}

// A write whose 401 names an order is not certain. The calls refused after it
// were never sent, so they are.
func TestCooldownIsNotUnknown(t *testing.T) {
	inBubble(t, 0, reply(401, `{"data":{"order_id":5}}`), func(t *testing.T, c *Client, s *server) {
		_, first := c.PlaceOrder(t.Context(), validOrder)
		_, second := c.PlaceOrder(t.Context(), validOrder)
		if !errors.Is(first, ErrOutcomeUnknown) || errors.Is(second, ErrOutcomeUnknown) || !errors.Is(second, ErrUnauthorized) || s.count() != 1 {
			t.Errorf("got %v, then %v, after %d calls", first, second, s.count())
		}
	})
}

// A token that has worked is replaced at once.
func TestProvenTokenRenewedAtOnce(t *testing.T) {
	ok, refused := reply(200, `{"status":0,"data":1}`), reply(200, `{"status":-1}`)
	revoked, down := reply(401, ``), reply(503, ``)
	for name, tt := range map[string]struct {
		replies []http.HandlerFunc
		logins  int
	}{
		"after a success":         {[]http.HandlerFunc{ok, revoked, ok}, 2},
		"after a refusal":         {[]http.HandlerFunc{refused, revoked, ok}, 2},
		"revoked again and again": {[]http.HandlerFunc{ok, revoked, ok, revoked, ok}, 3},
		"not after a 503":         {[]http.HandlerFunc{down, revoked}, 1},
		"new one rejected":        {[]http.HandlerFunc{ok, revoked, revoked}, 2},
	} {
		inBubble(t, -1, sequence(tt.replies...), func(t *testing.T, c *Client, s *server) {
			for range len(tt.replies) + 2 {
				_, _ = c.TotalBalance(t.Context(), 9)
			}
			if s.logins != tt.logins {
				t.Errorf("%s: %d logins, want %d", name, s.logins, tt.logins)
			}
		})
	}
}

// That an earlier token worked says nothing about the one that replaces it.
func TestNewTokenIsNotProven(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		srv := &tokenServer{issue: func(n int) string { return jwt(time.Now().Unix()+3600, fmt.Sprint(n)) }}
		c, err := NewClient(Options{BaseURL: "http://127.0.0.1", APIKey: testKey, APISecret: testSecret, HTTPClient: &http.Client{Transport: inMemory{srv}}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.TotalBalance(t.Context(), 9); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Hour)
		if _, err := c.token(t.Context()); err != nil {
			t.Fatal(err)
		}
		srv.valid.Store("revoked")
		if _, err := c.TotalBalance(t.Context(), 9); !errors.Is(err, ErrUnauthorized) || srv.logins.Load() != 2 {
			t.Errorf("got %v after %d logins, want 2", err, srv.logins.Load())
		}
	})
	s := &tokenStore{value: "new"}
	s.accepted("old", nil)
	if s.proven {
		t.Error("a late answer to the old token vouched for the new one")
	}
}

// One endpoint may reject every token while others accept them. A read of it is
// repeated once, not for ever.
func TestAlwaysUnauthorizedEndpoint(t *testing.T) {
	var c *Client
	c, srv := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		c.hidden().tokens.accepted(strings.TrimPrefix(r.Header.Get("Authorization2"), "Bearer "), nil) // By another call.
		w.WriteHeader(http.StatusUnauthorized)
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, err := c.Balances(ctx); !errors.Is(err, ErrUnauthorized) || srv.count() != 2 || srv.logins != 2 {
		t.Errorf("got %v after %d calls and %d logins", err, srv.count(), srv.logins)
	}
}

func TestLoginNeverRepeatedAtOnce(t *testing.T) {
	for name, h := range map[string]http.HandlerFunc{
		"503": reply(503, ""), "401": reply(401, ""), "rejected": reply(200, `{"status":-1}`), "empty token": reply(200, `{"status":0,"data":{"token":""}}`),
	} {
		synctest.Test(t, func(t *testing.T) {
			logins := 0
			c, err := NewClient(Options{
				BaseURL: "http://127.0.0.1", APIKey: testKey, APISecret: testSecret, MaxRetries: 5,
				HTTPClient: &http.Client{Transport: inMemory{http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path != tokenPath {
						t.Errorf("%s: %s was called without a token", name, r.URL.Path)
					}
					logins++
					h(w, r)
				})}},
			})
			if err != nil {
				t.Fatal(err)
			}
			for want := 1; want <= 2; want++ {
				for range 5 {
					if _, err := c.PlaceOrder(t.Context(), validOrder); !errors.Is(err, errToken) || errors.Is(err, ErrOutcomeUnknown) {
						t.Errorf("%s: got %v", name, err)
					}
					if _, err := c.Balances(t.Context()); !errors.Is(err, errToken) {
						t.Errorf("%s: got %v", name, err)
					}
				}
				if logins != want {
					t.Errorf("%s: %d token requests, want %d", name, logins, want)
				}
				time.Sleep(loginCooldown + time.Millisecond)
			}
		})
	}
}

// One caller giving up must not fail the others that share its token request.
// The body of a failed login may hold a token.
func TestFailedLoginHidesBody(t *testing.T) {
	for _, r := range []http.HandlerFunc{
		reply(200, `{"status":2,"description":"no","data":{"token":"fresh-token"}}`),
		reply(400, `{"status":2,"description":"no","data":{"token":"fresh-token"}}`),
		reply(200, `{"status":0,"data":{"token":"fresh-token"}`),
	} {
		c := clientFor(t, r)
		_, err := c.Balances(t.Context())
		var apiErr *APIError
		var decodeErr *DecodeError
		switch {
		case errors.As(err, &apiErr):
			if apiErr.Body != nil || apiErr.Code != "2" || apiErr.Message != "no" {
				t.Errorf("got %+v", apiErr)
			}
		case errors.As(err, &decodeErr):
			if decodeErr.Body != nil {
				t.Errorf("got %+v", decodeErr)
			}
		default:
			t.Errorf("got %v", err)
		}
	}
}

func TestCanceledCallerDoesNotFailLogin(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	c := clientFor(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == tokenPath {
			close(started)
			<-release
			_, _ = io.WriteString(w, `{"status":0,"data":{"token":"t"}}`)
			return
		}
		_, _ = io.WriteString(w, `{"status":0,"data":1}`)
	}))
	ctx, cancel := context.WithCancel(t.Context())
	first, second := make(chan error, 1), make(chan error, 1)
	go func() { _, err := c.TotalBalance(ctx, 9); first <- err }()
	<-started
	go func() { _, err := c.TotalBalance(t.Context(), 9); second <- err }()
	cancel()
	if err := <-first; !errors.Is(err, context.Canceled) {
		t.Errorf("canceled caller: got %v", err)
	}
	close(release)
	if err := <-second; err != nil {
		t.Errorf("other caller: got %v", err)
	}
	if _, err := c.TotalBalance(t.Context(), 9); err != nil { // No cooldown.
		t.Errorf("next call: got %v", err)
	}
}

func TestTokenExpiry(t *testing.T) {
	now := unix(1_800_000_000)
	for name, tt := range map[string]struct {
		token string
		want  time.Time
	}{
		"valid":               {jwt(now.Unix()+600, "a"), now.Add(10 * time.Minute)},
		"clock is ahead":      {jwt(now.Unix()-600, "a"), time.Time{}},
		"opaque":              {"abc", time.Time{}},
		"bad base64":          {"a.!!.c", time.Time{}},
		"not JSON":            {"a.YWJj.c", time.Time{}},
		"no exp":              {"a.e30.c", time.Time{}},
		"exp is not a number": {"a." + base64.RawURLEncoding.EncodeToString([]byte(`{"exp":"x"}`)) + ".c", time.Time{}},
	} {
		if got := tokenExpiry(tt.token, now); !got.Equal(tt.want) {
			t.Errorf("%s: got %v, want %v", name, got, tt.want)
		}
	}
}
