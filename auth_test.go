package ramzinex

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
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

func TestUnauthorizedReadGivesUp(t *testing.T) {
	c, srv := newClient(t, reply(401, ``))
	if _, err := c.Balances(t.Context()); !errors.Is(err, ErrUnauthorized) {
		t.Errorf("got %v", err)
	}
	if srv.count() != 2 || srv.logins != 2 {
		t.Errorf("%d reads and %d logins, want 2 and 2", srv.count(), srv.logins)
	}
}

func TestLoginNeverRetried(t *testing.T) {
	for name, h := range map[string]http.HandlerFunc{
		"503": reply(503, ""), "401": reply(401, ""), "rejected": reply(200, `{"status":-1}`), "empty token": reply(200, `{"status":0,"data":{"token":""}}`),
	} {
		var n atomic.Int32
		c := clientFor(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != tokenPath {
				t.Errorf("%s: %s was called without a token", name, r.URL.Path)
			}
			n.Add(1)
			h(w, r)
		}), func(o *Options) { o.MaxRetries = 5 })
		if _, err := c.PlaceOrder(t.Context(), validOrder); !errors.Is(err, errToken) {
			t.Errorf("%s: got %v", name, err)
		}
		if n.Load() != 1 {
			t.Errorf("%s: %d token requests, want 1", name, n.Load())
		}
		if _, err := c.Balances(t.Context()); err == nil || n.Load() != 2 {
			t.Errorf("%s: a failed login was remembered", name)
		}
	}
}

// One caller giving up must not fail the others that share its token request.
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
