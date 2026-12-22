package ramzinex

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// Errors to test for with [errors.Is].
var (
	// ErrNoCredentials is returned by private calls when Options has no
	// APIKey and APISecret.
	ErrNoCredentials = errors.New("ramzinex: APIKey and APISecret are required")

	// ErrOutcomeUnknown matches an [OutcomeError]: an order or a cancellation
	// was sent, but it is not known whether it took effect.
	ErrOutcomeUnknown = errors.New("ramzinex: the outcome is unknown")

	// ErrUnauthorized matches an [APIError] with HTTP status 401.
	ErrUnauthorized = errors.New("ramzinex: unauthorized")

	// ErrRateLimited matches an [APIError] with HTTP status 429.
	ErrRateLimited = errors.New("ramzinex: rate limited")

	// ErrNotFound matches an [APIError] with HTTP status 404. The market data
	// host answers 400 instead for an unknown pair ID.
	ErrNotFound = errors.New("ramzinex: not found")
)

// maxErrorBody is how much of a response body an error keeps.
const maxErrorBody = 4 << 10

// APIError is a failure reported by Ramzinex: an HTTP status outside 2xx, or a
// non-zero status in the body of an HTTP 200 response.
type APIError struct {
	StatusCode int    // HTTP status.
	Code       string // The "status" field of the body, such as "-9". Empty if absent.
	Message    string // English if available, else Persian, else the HTTP status text.
	Body       []byte // Response body, cut to 4 KiB. Nil if the request was for a token.
}

func (e *APIError) Error() string {
	if e.Code == "" {
		return fmt.Sprintf("%s (HTTP %d)", e.Message, e.StatusCode)
	}
	return fmt.Sprintf("%s (HTTP %d, code %s)", e.Message, e.StatusCode, e.Code)
}

// Is reports whether the error matches one of the package's sentinel errors.
func (e *APIError) Is(target error) bool {
	switch target {
	case ErrUnauthorized:
		return e.StatusCode == http.StatusUnauthorized
	case ErrRateLimited:
		return e.StatusCode == http.StatusTooManyRequests
	case ErrNotFound:
		return e.StatusCode == http.StatusNotFound
	}
	return false
}

// DecodeError is a response with a 2xx status that reports no failure but
// cannot be read, or that broke off.
type DecodeError struct {
	StatusCode int    // HTTP status.
	Code       string // The "status" field of the body, "0" for success. Empty if unreadable.
	Body       []byte // Response body, cut to 4 KiB. Nil if the request was for a token.
	Err        error
}

func (e *DecodeError) Error() string {
	return fmt.Sprintf("cannot read the response (HTTP %d): %v", e.StatusCode, e.Err)
}

// Unwrap returns the cause.
func (e *DecodeError) Unwrap() error { return e.Err }

// OutcomeError is returned by [Client.PlaceOrder], [Client.CancelOrder] and
// [Client.CancelAllOrders] if the request may have taken effect: after a network
// error or timeout, HTTP 408, 5xx or 3xx, and a reply that cannot be read or
// contradicts itself. It matches [ErrOutcomeUnknown]. [Client.PlaceOrder] tells
// how to find out. For [Client.CancelAllOrders] it also covers most refusals,
// because some orders may have been canceled before: check [Client.OpenOrders].
//
// Any other error means that nothing was changed.
type OutcomeError struct {
	OrderID int64 // The order named in the reply, or 0. If set, look it up with [Client.Order].
	Err     error
}

func (e *OutcomeError) Error() string {
	if e.OrderID > 0 {
		return fmt.Sprintf("the outcome is unknown, but the reply names order %d: %v", e.OrderID, e.Err)
	}
	return fmt.Sprintf("the outcome is unknown: %v", e.Err)
}

// Is reports whether target is [ErrOutcomeUnknown].
func (e *OutcomeError) Is(target error) bool { return target == ErrOutcomeUnknown }

// Unwrap returns the cause.
func (e *OutcomeError) Unwrap() error { return e.Err }

// refused reports whether err shows clearly that a write was not carried out.
func refused(err error) bool {
	var e *APIError
	if !errors.As(err, &e) {
		return false
	}
	code, _ := strconv.Atoi(e.Code)
	if e.Code != "" && (code == 0 || code >= 200 && code <= 299) {
		return false // The body reports a success.
	}
	switch strings.ToLower(messageText(objectFields(e.Body)["status"])) {
	case "ok", "success":
		return false
	}
	if e.StatusCode == http.StatusUnauthorized {
		return true
	}
	var netErr networkError
	if errors.As(err, &netErr) { // The reply broke off.
		return false
	}
	switch {
	case e.StatusCode == http.StatusRequestTimeout || code == http.StatusRequestTimeout:
		return false
	case e.StatusCode >= 200 && e.StatusCode <= 299:
		return code < 0 // The documented failures.
	case e.StatusCode >= 400 && e.StatusCode <= 499:
		return code < 500
	}
	return false
}

// refusedAtOnce reports whether err is a refusal of the caller, which comes
// before any work is done.
func refusedAtOnce(err error) bool {
	var e *APIError
	if !errors.As(err, &e) {
		return false
	}
	switch e.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusTooManyRequests:
		return true
	}
	return false
}

// orderID returns the order ID in the reply to an order, or 0.
func orderID(body []byte) int64 {
	id, err := strconv.ParseInt(jsonText(objectFields(objectFields(body)["data"])["order_id"]), 10, 64)
	if err != nil || id < 0 {
		return 0
	}
	return id
}

// newAPIError builds an APIError from any response body. Known bodies are
//
//	{"status":-9,"description":{"en":"...","fa":"..."}}
//	{"status":404,"message":{"en":"...","fa":"..."}}
//	{"error":"..."}, sometimes followed by a second JSON object
//	{"message":"..."}
//	an HTML page
func newAPIError(statusCode int, body []byte) *APIError {
	e := &APIError{StatusCode: statusCode, Body: errorBody(body)}
	fields := objectFields(body)
	e.Code = jsonText(fields["status"])
	for _, key := range []string{"description", "message", "error"} {
		if e.Message = messageText(fields[key]); e.Message != "" {
			return e
		}
	}
	if statusCode < 200 || statusCode > 299 {
		e.Message = http.StatusText(statusCode)
	}
	if e.Message == "" {
		e.Message = "request failed"
	}
	return e
}

func errorBody(body []byte) []byte {
	return bytes.Clone(body[:min(len(body), maxErrorBody)])
}

// redactSecret replaces secret, also with characters escaped as in JSON or URLs.
func redactSecret(body []byte, secret string) []byte {
	var out []byte
	kept := 0
	for i := 0; i < len(body); {
		n := matchSecret(body[i:], secret)
		if n == 0 {
			i++
			continue
		}
		out = append(append(out, body[kept:i]...), redactedText...)
		i += n
		kept = i
	}
	if kept == 0 {
		return body
	}
	return append(out, body[kept:]...)
}

// matchSecret returns the length of secret at the start of body, or 0.
func matchSecret(body []byte, secret string) int {
	n := 0
	for i := range len(secret) {
		rest, c := body[n:], secret[i]
		if len(rest) == 0 {
			return 0
		}
		switch first := rest[0]; {
		case first == '\\' && len(rest) >= 6 && bytes.EqualFold(rest[:6], fmt.Appendf(nil, `\u%04x`, c)):
			n += 6
		case first == '%' && len(rest) >= 3 && bytes.EqualFold(rest[:3], fmt.Appendf(nil, "%%%02x", c)):
			n += 3
		case first == '\\' && len(rest) >= 2 && rest[1] == c:
			n += 2
		case first == c:
			n++
		default:
			return 0
		}
	}
	return n
}

// objectFields returns the fields of a JSON object, or nil for any other body.
// A Decoder, unlike json.Unmarshal, ignores what follows the first object.
func objectFields(body []byte) map[string]json.RawMessage {
	var fields map[string]json.RawMessage
	if json.NewDecoder(bytes.NewReader(body)).Decode(&fields) != nil {
		return nil
	}
	return fields
}

// messageText reads a message sent as a string or as {"en":"...","fa":"..."}.
func messageText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) != nil {
		var text Text
		_ = json.Unmarshal(raw, &text)
		if s = text.En; strings.TrimSpace(s) == "" {
			s = text.Fa
		}
	}
	return strings.TrimSpace(s)
}

// jsonText returns a JSON string or number as text, and "" for anything else.
func jsonText(raw json.RawMessage) string {
	var n json.Number // Also accepts a quoted number.
	_ = json.Unmarshal(raw, &n)
	return n.String()
}

// networkError marks a failed exchange of a request and a response. Its text
// leaves out the URL that *url.Error adds.
type networkError struct{ err error }

func (e networkError) Error() string {
	var urlErr *url.Error
	if errors.As(e.err, &urlErr) {
		return urlErr.Err.Error()
	}
	return e.err.Error()
}

func (e networkError) Unwrap() error { return e.err }
