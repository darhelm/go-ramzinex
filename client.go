package ramzinex

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const (
	defaultTimeout    = 10 * time.Second
	defaultMaxRetries = 2

	// maxResponseBytes bounds the memory used for one response. The largest
	// live response, all order books, is about 2 MB.
	maxResponseBytes = 32 << 20

	maxRedirects = 5

	minBackoff = 200 * time.Millisecond
	maxBackoff = 5 * time.Second

	// maxRetryAfter is the longest Retry-After that is waited for. Beyond it,
	// the error is returned at once.
	maxRetryAfter = time.Minute
)

// Options configures a [Client]. The zero value works for public market data.
//
// Options do not show the credentials when they are formatted, logged or written
// as JSON. The exception is an unexported field of another struct: package fmt
// cannot call methods there, and %+v of that struct prints everything.
type Options struct {
	// APIKey and APISecret are the key and the secret key shown when an API key
	// is created on ramzinex.ir. Private calls need both.
	APIKey    string
	APISecret string

	// BaseURL is the API root. Default: [DefaultBaseURL].
	BaseURL string

	// MarketDataURL is the root for order books, trades, tickers, best prices
	// and candles. Default: BaseURL if that is set, else [DefaultMarketDataURL].
	MarketDataURL string

	// HTTPClient sends the requests. It is copied, never modified. Default: a
	// client with its own connection pool.
	HTTPClient *http.Client

	// Timeout limits each attempt. Default: 10 seconds. It is ignored when
	// HTTPClient is set.
	Timeout time.Duration

	// UserAgent is the User-Agent header. Default: "go-ramzinex/" + [Version].
	UserAgent string

	// MaxRetries is how often a failed read is repeated after a network error,
	// HTTP 429 or HTTP 5xx. 0 means 2; a negative value turns retries off.
	// Orders, cancellations and token requests are never repeated.
	MaxRetries int
}

// Client calls the Ramzinex API. Create it with [NewClient] and share it: it is
// safe for concurrent use.
type Client struct {
	hidden     func() *secrets
	userAgent  string
	maxRetries int
}

// NewClient returns a client for opts. It sends no requests.
func NewClient(opts Options) (*Client, error) {
	if (opts.APIKey == "") != (opts.APISecret == "") {
		return nil, errors.New("ramzinex: APIKey and APISecret must be set together")
	}
	if !isHeaderSafe(opts.APIKey) || !isHeaderSafe(opts.APISecret) {
		return nil, errors.New("ramzinex: APIKey or APISecret contains a space, a line break or another invalid character")
	}
	if opts.APIKey == redactedText || opts.APISecret == redactedText {
		return nil, errors.New("ramzinex: APIKey or APISecret is the placeholder of options that were written as JSON")
	}
	if strings.ContainsFunc(opts.UserAgent, unicode.IsControl) {
		return nil, errors.New("ramzinex: UserAgent contains a control character")
	}
	if opts.Timeout < 0 {
		return nil, errors.New("ramzinex: Timeout is negative")
	}

	marketDataURL := opts.MarketDataURL
	if marketDataURL == "" {
		marketDataURL = opts.BaseURL
	}
	baseURL, err := checkURL("BaseURL", opts.BaseURL, DefaultBaseURL)
	if err != nil {
		return nil, err
	}
	marketDataURL, err = checkURL("MarketDataURL", marketDataURL, DefaultMarketDataURL)
	if err != nil {
		return nil, err
	}

	s := &secrets{apiKey: opts.APIKey, apiSecret: opts.APISecret, baseURL: baseURL, marketDataURL: marketDataURL}
	c := &Client{
		hidden:     func() *secrets { return s },
		userAgent:  opts.UserAgent,
		maxRetries: max(opts.MaxRetries, 0),
	}
	if opts.MaxRetries == 0 {
		c.maxRetries = defaultMaxRetries
	}
	if c.userAgent == "" {
		c.userAgent = "go-ramzinex/" + Version
	}
	if opts.HTTPClient != nil {
		s.http = *opts.HTTPClient
	} else {
		s.http = http.Client{Transport: newTransport(), Timeout: opts.Timeout}
		if opts.Timeout == 0 {
			s.http.Timeout = defaultTimeout
		}
	}
	s.http.CheckRedirect = sameHostRedirects(s.http.CheckRedirect)
	return c, nil
}

// isHeaderSafe reports whether s can be sent in a header: a request that cannot be
// sent must not look like one with an unknown outcome.
func isHeaderSafe(s string) bool {
	return !strings.ContainsFunc(s, func(r rune) bool { return r <= ' ' || r > '~' })
}

func checkURL(name, raw, fallback string) (string, error) {
	if raw == "" {
		return fallback, nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Host == "" || strings.ContainsAny(raw, "?#") || strings.Contains(raw, redactedText) {
		return "", fmt.Errorf("ramzinex: %s must be an http or https URL without a query or fragment", name)
	}
	return strings.TrimRight(raw, "/"), nil
}

func newTransport() http.RoundTripper {
	base, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return http.DefaultTransport
	}
	t := base.Clone()
	t.MaxIdleConnsPerHost = 32
	return t
}

// sameHostRedirects follows only GET redirects that keep the scheme and host.
// net/http would otherwise forward the x-api-key and Authorization2 headers to
// any host, and could resend an order as a GET.
func sameHostRedirects(next func(*http.Request, []*http.Request) error) func(*http.Request, []*http.Request) error {
	return func(req *http.Request, via []*http.Request) error {
		first := via[0]
		if first.Method != http.MethodGet || len(via) > maxRedirects ||
			req.URL.Host != first.URL.Host || req.URL.Scheme != first.URL.Scheme {
			return http.ErrUseLastResponse
		}
		if next != nil {
			return next(req, via)
		}
		return nil
	}
}

// request describes one API call.
type request struct {
	method     string
	path       string // Starts with the version, such as "/v1.0/...".
	query      url.Values
	body       any
	private    bool
	retry      bool // Set only for reads.
	write      bool // Changes something: see OutcomeError.
	partial    bool // A write that may fail after a part of its work.
	marketData bool // Served by the market data host.
}

// wrap adds the operation to err.
func (r request) wrap(err error) error {
	return fmt.Errorf("ramzinex: %s %s: %w", r.method, r.path, err)
}

// do sends r, repeating it if allowed, and decodes the response into out.
func (c *Client) do(ctx context.Context, r request, out payload) error {
	if r.private && c.hidden().apiKey == "" {
		return ErrNoCredentials
	}
	var body []byte
	if r.body != nil {
		var err error
		if body, err = json.Marshal(r.body); err != nil {
			return r.wrap(err)
		}
	}

	renewed := false
	for attempt := 0; ; {
		token := ""
		if r.private {
			var err error
			if token, err = c.token(ctx); err != nil {
				return err
			}
		}

		if err := ctx.Err(); err != nil {
			return r.wrap(err) // Nothing was sent.
		}
		header, err := c.send(ctx, r, body, token, out)
		if err == nil {
			c.hidden().tokens.accepted(token, nil)
			return nil
		}
		if r.private && errors.Is(err, ErrUnauthorized) {
			// The next call gets a new token. A read is repeated once with it.
			if c.hidden().tokens.rejected(token, err) && r.retry && !renewed {
				renewed = true
				continue
			}
		} else if r.private {
			c.hidden().tokens.accepted(token, err)
		}
		if !r.retry || attempt >= c.maxRetries || ctx.Err() != nil || !temporary(err) {
			return err
		}
		wait, ok := retryDelay(attempt, header)
		if !ok {
			return err
		}
		if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) <= wait {
			return err // There is no time for another attempt.
		}
		attempt++

		timer := time.NewTimer(wait)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return r.wrap(fmt.Errorf("%w while waiting to retry after: %w", ctx.Err(), err))
		}
	}
}

// send makes one HTTP request. The header is nil if there was no response.
func (c *Client) send(ctx context.Context, r request, body []byte, token string, out payload) (http.Header, error) {
	target := c.hidden().baseURL + r.path
	if r.marketData {
		target = c.hidden().marketDataURL + r.path
	}
	if len(r.query) > 0 {
		target += "?" + r.query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, r.method, target, bytes.NewReader(body))
	if err != nil {
		return nil, r.wrap(networkError{err})
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", c.userAgent)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("x-api-key", c.hidden().apiKey)
		req.Header.Set("Authorization2", "Bearer "+token)
	}

	resp, err := c.hidden().http.Do(req)
	if err != nil {
		return nil, r.outcome(networkError{err}, nil)
	}
	defer func() { _ = resp.Body.Close() }()

	data, err := readBody(resp)
	return resp.Header, r.outcome(c.decode(resp.StatusCode, data, err, token, out), data)
}

// outcome adds the operation to err, and for a write whether it is known to have
// failed.
func (r request) outcome(err error, body []byte) error {
	if err == nil {
		return nil
	}
	if r.write {
		if id := orderID(body); id > 0 || !refused(err) || r.partial && !refusedAtOnce(err) {
			err = &OutcomeError{OrderID: id, Err: err}
		}
	}
	return r.wrap(err)
}

// readBody returns what could be read, also with an error.
func readBody(resp *http.Response) ([]byte, error) {
	var buf bytes.Buffer
	if n := resp.ContentLength; n > 0 && n <= maxResponseBytes {
		buf.Grow(int(n) + bytes.MinRead) // Room for the final read at EOF.
	}
	n, err := buf.ReadFrom(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return buf.Bytes(), networkError{fmt.Errorf("the response broke off: %w", err)}
	}
	if n > maxResponseBytes {
		return nil, fmt.Errorf("response is larger than %d bytes", maxResponseBytes)
	}
	return buf.Bytes(), nil
}

// decode reads a response into out. An HTTP 200 may still report a failure, in
// a shape that does not fit out. readErr tells why data is incomplete.
func (c *Client) decode(statusCode int, data []byte, readErr error, token string, out payload) error {
	apiErr := func() *APIError { return newAPIError(statusCode, c.redact(data, token)) }
	if statusCode < 200 || statusCode > 299 {
		if readErr != nil {
			return fmt.Errorf("%w, and %w", apiErr(), readErr)
		}
		return apiErr()
	}
	err := readErr
	if err == nil {
		err = json.Unmarshal(data, out)
	}
	if err == nil && !out.failed() {
		if err = out.check(); err == nil {
			return nil
		}
	}
	e := apiErr()
	if readErr == nil && e.Code != "" && e.Code != "0" {
		return e
	}
	return &DecodeError{StatusCode: statusCode, Code: e.Code, Body: e.Body, Err: err}
}

// redact removes credentials that the server echoes back.
func (c *Client) redact(body []byte, token string) []byte {
	for _, secret := range []string{c.hidden().apiKey, c.hidden().apiSecret, token} {
		if secret != "" {
			body = redactSecret(body, secret)
		}
	}
	return body
}

// temporary reports whether a repeated read may succeed.
func temporary(err error) bool {
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return apiErr.StatusCode == http.StatusTooManyRequests || apiErr.StatusCode >= 500
	}
	var netErr networkError
	return errors.As(err, &netErr)
}

// retryDelay returns the wait before the next attempt: exponential backoff with
// full jitter, or Retry-After if that is longer. It returns false if the server
// asks for more than maxRetryAfter.
func retryDelay(attempt int, header http.Header) (time.Duration, bool) {
	wait := rand.N(min(minBackoff<<min(attempt, 10), maxBackoff)) + 1
	after := retryAfter(header.Get("Retry-After"), time.Now())
	return max(wait, after), after <= maxRetryAfter
}

func retryAfter(value string, now time.Time) time.Duration {
	seconds, err := strconv.ParseInt(value, 10, 64)
	if err == nil || errors.Is(err, strconv.ErrRange) { // Then seconds is the limit of int64.
		seconds = min(max(seconds, 0), int64(maxRetryAfter/time.Second)+1)
		return time.Duration(seconds) * time.Second
	}
	if at, err := http.ParseTime(value); err == nil {
		return at.Sub(now)
	}
	return 0
}
