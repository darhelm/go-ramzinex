package ramzinex

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// Errors to test for with [errors.Is].
var (
	// ErrNoCredentials is returned by private calls when Options has no
	// APIKey and APISecret.
	ErrNoCredentials = errors.New("ramzinex: APIKey and APISecret are required")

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
	Body       []byte // Response body, cut to 4 KiB.
}

func (e *APIError) Error() string {
	if e.Code == "" {
		return fmt.Sprintf("ramzinex: %s (HTTP %d)", e.Message, e.StatusCode)
	}
	return fmt.Sprintf("ramzinex: %s (HTTP %d, code %s)", e.Message, e.StatusCode, e.Code)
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
// cannot be read. The request was received, so an order may have been placed.
type DecodeError struct {
	StatusCode int    // HTTP status.
	Code       string // The "status" field of the body, "0" for success. Empty if unreadable.
	Body       []byte // Response body, cut to 4 KiB.
	Err        error
}

func (e *DecodeError) Error() string {
	return fmt.Sprintf("cannot read the response (HTTP %d): %v", e.StatusCode, e.Err)
}

// Unwrap returns the cause.
func (e *DecodeError) Unwrap() error { return e.Err }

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
