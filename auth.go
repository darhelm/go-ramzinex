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

// loginCooldown is how long no new token is requested after a failed request, or
// after a new token was rejected. Private calls fail with the same error
// meanwhile, instead of each sending the credentials again.
const loginCooldown = 5 * time.Second

// tokenStore holds the private token. Concurrent calls that need a new one
// share a single token request.
type tokenStore struct {
	mu      sync.Mutex
	value   string
	expires time.Time // Zero if unknown.
	proven  bool      // The API has accepted value.
	pending *tokenCall

	retryAt time.Time // No token request before.
	lastErr error
}

type tokenCall struct {
	done  chan struct{} // Closed once token and err are set.
	token string
	err   error
}

// accepted records that a call with token was answered with err or a success.
func (s *tokenStore) accepted(token string, err error) {
	var apiErr *APIError
	if err != nil && !errors.As(err, &apiErr) {
		return // Perhaps no answer from the API at all.
	}
	if token == "" || err != nil && apiErr.StatusCode != http.StatusOK {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.value == token {
		s.proven = true
	}
}

// rejected forgets token unless it has already been replaced, and reports
// whether another one may be requested now. If the API never accepted the token,
// a new one is hardly better.
func (s *tokenStore) rejected(token string, err error) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.value == token {
		if !s.proven {
			var apiErr *APIError
			errors.As(err, &apiErr) // Only the cause: err may be an OutcomeError.
			s.fail(fmt.Errorf("a new token was rejected: %w", apiErr))
		}
		s.value, s.expires, s.proven = "", time.Time{}, false
	}
	return time.Now().After(s.retryAt)
}

func (s *tokenStore) fail(err error) {
	s.retryAt, s.lastErr = time.Now().Add(loginCooldown), err
}

// token returns the stored token, or requests a new one if there is none or it
// is about to expire.
func (c *Client) token(ctx context.Context) (string, error) {
	s := &c.hidden().tokens
	s.mu.Lock()
	if s.value != "" && (s.expires.IsZero() || time.Until(s.expires) > renewBefore) {
		defer s.mu.Unlock()
		return s.value, nil
	}
	call := s.pending
	if call == nil && !time.Now().After(s.retryAt) {
		defer s.mu.Unlock()
		return "", fmt.Errorf("%w, next attempt in %v: %w", errToken, time.Until(s.retryAt).Round(time.Millisecond), s.lastErr)
	}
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
	s := c.hidden()
	timeout := s.http.Timeout
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	r := tokenRequest
	r.body = map[string]string{"api_key": s.apiKey, "secret": s.apiSecret}
	var out envelope[tokenWire]
	err := c.do(ctx, r, &out)

	// The body of a failure may hold a valid token.
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		apiErr.Body = nil
	}
	var decodeErr *DecodeError
	if errors.As(err, &decodeErr) {
		decodeErr.Body = nil
	}
	if err == nil && (out.Data.Token == "" || !isHeaderSafe(out.Data.Token)) {
		err = r.wrap(errors.New("response has no valid token"))
	}

	s.tokens.mu.Lock()
	defer s.tokens.mu.Unlock()
	if err != nil {
		call.err = fmt.Errorf("%w: %w", errToken, err)
		s.tokens.fail(err)
	} else {
		call.token = out.Data.Token
		s.tokens.value = call.token
		s.tokens.expires = tokenExpiry(call.token, time.Now())
		s.tokens.proven = false
	}
	s.tokens.pending = nil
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
