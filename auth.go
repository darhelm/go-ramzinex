package ramzinex

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
)

// errToken marks an error of the token request, after which the call that needed
// the token was not sent.
var errToken = errors.New("ramzinex: cannot get a private token")

// renewBefore is how long before its expiry a token is replaced.
const renewBefore = 30 * time.Second

// tokenStore holds the private token. Concurrent calls that need a new one
// share a single token request.
type tokenStore struct {
	mu      sync.Mutex
	value   string
	expires time.Time // Zero if unknown.
	pending *tokenCall
}

type tokenCall struct {
	done  chan struct{} // Closed once token and err are set.
	token string
	err   error
}

// discard forgets token unless it has already been replaced.
func (s *tokenStore) discard(token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.value == token {
		s.value, s.expires = "", time.Time{}
	}
}

// token returns the stored token, or requests a new one if there is none or it
// is about to expire.
func (c *Client) token(ctx context.Context) (string, error) {
	s := &c.tokens
	s.mu.Lock()
	if s.value != "" && (s.expires.IsZero() || time.Until(s.expires) > renewBefore) {
		defer s.mu.Unlock()
		return s.value, nil
	}
	call := s.pending
	if call == nil {
		call = &tokenCall{done: make(chan struct{})}
		s.pending = call
		// Not tied to ctx: a caller that gives up must not fail the others.
		go c.requestToken(context.WithoutCancel(ctx), call)
	}
	s.mu.Unlock()

	select {
	case <-call.done:
		return call.token, call.err
	case <-ctx.Done():
		return "", fmt.Errorf("%w: %w", errToken, ctx.Err())
	}
}

var tokenRequest = request{method: http.MethodPost, path: "/v1.0/exchange/auth/api_key/getToken"}

type tokenWire struct {
	Token string `json:"token"`
}

func (c *Client) requestToken(ctx context.Context, call *tokenCall) {
	timeout := c.http.Timeout
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	r := tokenRequest
	r.body = map[string]string{"api_key": c.apiKey, "secret": c.apiSecret}
	var out envelope[tokenWire]
	err := c.do(ctx, r, &out)

	var decodeErr *DecodeError
	if errors.As(err, &decodeErr) {
		decodeErr.Body = nil // It may hold a valid token.
	}
	if err == nil && out.Data.Token == "" {
		err = r.wrap(errors.New("response has no token"))
	}

	c.tokens.mu.Lock()
	defer c.tokens.mu.Unlock()
	if err != nil {
		call.err = fmt.Errorf("%w: %w", errToken, err)
	} else {
		call.token = out.Data.Token
		c.tokens.value = call.token
		c.tokens.expires = tokenExpiry(call.token, time.Now())
	}
	c.tokens.pending = nil
	close(call.done)
}

// tokenExpiry reads the "exp" claim of a JWT. It returns the zero time if there
// is none, or if it is not in the future, which means that the local clock is
// wrong. Such a token is used until the API rejects it.
func tokenExpiry(token string, now time.Time) time.Time {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return time.Time{}
	}
	data, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return time.Time{}
	}
	var claims struct {
		Exp int64 `json:"exp"`
	}
	if json.Unmarshal(data, &claims) != nil {
		return time.Time{}
	}
	expires := time.Unix(claims.Exp, 0)
	if expires.Sub(now) <= renewBefore {
		return time.Time{}
	}
	return expires
}
