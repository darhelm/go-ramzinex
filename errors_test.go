package ramzinex

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
)

func TestAPIErrorBodies(t *testing.T) {
	html := "<!DOCTYPE html><title>404</title>" + strings.Repeat("x", 5000)
	tests := []struct {
		name          string
		status        int
		body          string
		code, message string
		is            error
	}{
		{"description", 200, `{"description":{"en":"100000 rial is required ","fa":"خطا"},"status":-9}`, "-9", "100000 rial is required", nil},
		{"Persian only", 200, `{"description":{"en":"","fa":"خطا"},"status":-1}`, "-1", "خطا", nil},
		{"message object", 404, `{"status":404,"message":{"fa":"بازار","en":"pairs not found"}}`, "404", "pairs not found", ErrNotFound},
		{"message string", 404, `{"message":"no Route matched with those values","request_id":"1"}`, "", "no Route matched with those values", ErrNotFound},
		{"error string", 400, `{"error":"Invalid pair_id"}`, "", "Invalid pair_id", nil},
		{"two objects", 400, `{"error":"Invalid pair id"}{"error":{}}`, "", "Invalid pair id", nil},
		{"description string", 200, `{"status":"-3","description":"not open"}`, "-3", "not open", nil},
		{"no message with 200", 200, `{"status":-1}`, "-1", "request failed", nil},
		{"HTML", 404, html, "", "Not Found", ErrNotFound},
		{"HTML 403", 403, "<html>Access Denied</html>", "", "Forbidden", nil},
		{"HTML 502", 502, "<html>", "", "Bad Gateway", nil},
		{"empty", 401, "", "", "Unauthorized", ErrUnauthorized},
		{"unknown status", 599, "[]", "", "request failed", nil},
		{"429", 429, "null", "", "Too Many Requests", ErrRateLimited},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, _ := newClient(t, reply(tt.status, tt.body))
			_, err := c.Markets(t.Context())
			var e *APIError
			if !errors.As(err, &e) {
				t.Fatalf("got %T: %v", err, err)
			}
			if e.StatusCode != tt.status || e.Code != tt.code || e.Message != tt.message {
				t.Errorf("got %d, %q, %q", e.StatusCode, e.Code, e.Message)
			}
			if want := tt.body[:min(len(tt.body), 4096)]; string(e.Body) != want {
				t.Errorf("got body of %d bytes, want %d", len(e.Body), len(want))
			}
			for _, sentinel := range []error{ErrUnauthorized, ErrRateLimited, ErrNotFound, ErrNoCredentials} {
				if errors.Is(err, sentinel) != (sentinel == tt.is) {
					t.Errorf("errors.Is(err, %v) = %v", sentinel, sentinel != tt.is)
				}
			}
			if !strings.Contains(err.Error(), tt.message) {
				t.Errorf("error text %q has no message", err)
			}
		})
	}
}

// A 2xx response that is not a complete success must be an error for every
// method, never an empty result.
func TestNoEmptySuccess(t *testing.T) {
	bodies := map[string]struct {
		body   string
		apiErr bool
	}{
		"failure":             {`{"status":-9,"description":{"en":"no","fa":""}}`, true},
		"failure, empty data": {`{"status":-9,"data":[]}`, true},
		"HTML":                {`<html>maintenance</html>`, false},
		"empty":               {``, false},
		"null":                {`null`, false},
		"empty object":        {`{"message":"moved"}`, false},
		"string":              {`"ok"`, false},
	}
	for name, tt := range bodies {
		t.Run(name, func(t *testing.T) {
			c, _ := newClient(t, reply(200, tt.body))
			for _, e := range endpoints {
				err := e.call(t.Context(), c)
				var apiErr *APIError
				var decodeErr *DecodeError
				if tt.apiErr && !errors.As(err, &apiErr) || !tt.apiErr && !errors.As(err, &decodeErr) {
					t.Errorf("%s: got %T %v", e.name, err, err)
				}
				if !tt.apiErr && decodeErr != nil && string(decodeErr.Body) != tt.body {
					t.Errorf("%s: body not kept: %q", e.name, decodeErr.Body)
				}
			}
		})
	}
}

// List responses in another shape are errors.
func TestUnexpectedListShape(t *testing.T) {
	for _, body := range []string{
		`{"status":0}`, `{"status":0,"data":null}`, `{"status":0,"data":{}}`, `{"status":0,"data":""}`,
		`{"status":0,"data":{"pairs":null}}`, `{"status":0,"data":{"pairs":{}}}`, `{"status":0,"data":{"currencies":{}}}`,
		`{"status":0,"data":{"items":[]},"count":0}`, `{"status":0,"data":[{}],"count":1}`, `{"status":0,"data":[[]],"count":1}`,
	} {
		c, _ := newClient(t, reply(200, body))
		for _, e := range endpoints {
			switch e.name {
			case "CancelOrder", "CancelAllOrders": // Only the status matters.
				continue
			case "Tickers":
				if strings.Contains(body, `"data":{}`) { // An empty map is a valid shape.
					continue
				}
			}
			var decodeErr *DecodeError
			if err := e.call(t.Context(), c); !errors.As(err, &decodeErr) {
				t.Errorf("%s with %s: got %v", e.name, body, err)
			}
		}
	}
}

func TestRedactSecret(t *testing.T) {
	const secret = `a:b/"c\d`
	for body, want := range map[string]string{
		`x a:b/"c\d y a:b/"c\d`: `x [redacted] y [redacted]`,
		`a:b\/\"c\\d`:           `[redacted]`,
		`\u0061\u003A\u0062\u002f\u0022\u0063\u005c\u0064`: `[redacted]`,
		`%61%3a%62%2F%22%63%5C%64`:                         `[redacted]`,
		`a%3Ab\u002F\"c\\d.`:                               `[redacted].`,
		`a:b/"c`:                                           `a:b/"c`,
		`a:b\`:                                             `a:b\`,
		``:                                                 ``,
	} {
		if got := string(redactSecret([]byte(body), secret)); got != want {
			t.Errorf("%s: got %s, want %s", body, got, want)
		}
	}
}

// A secret at the place where the body is cut must not leave its first half.
func TestSecretAtCut(t *testing.T) {
	for i := range len(testKey) + 1 {
		body := strings.Repeat("x", maxErrorBody-i) + testKey
		c, _ := newClient(t, reply(400, body))
		_, err := c.Balances(t.Context())
		var e *APIError
		if !errors.As(err, &e) {
			t.Fatal(err)
		}
		if rest := strings.TrimLeft(string(e.Body), "x"); !strings.HasPrefix("[redacted]", rest) {
			t.Errorf("%d bytes before the cut: %q", i, rest)
		}
	}
}

func TestErrorHidesSecrets(t *testing.T) {
	check := func(name string, err error) {
		t.Helper()
		if err == nil {
			t.Errorf("%s: no error", name)
			return
		}
		text := err.Error()
		var apiErr *APIError
		var decodeErr *DecodeError
		if errors.As(err, &apiErr) {
			text += string(apiErr.Body)
		}
		if errors.As(err, &decodeErr) {
			text += string(decodeErr.Body)
		}
		for _, secret := range []string{testKey, testSecret, testToken} {
			if strings.Contains(text, secret) {
				t.Errorf("%s: error contains %q: %s", name, secret, text)
			}
		}
	}

	echo := func(status int, body string) http.Handler { return reply(status, body) }
	all := testKey + " " + testSecret + " " + testToken
	login := testKey + " " + testSecret // There is no token to echo yet.
	for name, h := range map[string]http.Handler{
		"token refused":     echo(401, `{"error":"bad `+login+`"}`),
		"token failure":     echo(200, `{"status":-1,"description":"bad `+login+`"}`),
		"token unreadable":  echo(200, `{"status":0,"data":["`+all+`"]}`),
		"token has no data": echo(200, `{"token":"`+testToken+`"}`),
	} {
		_, err := clientFor(t, h).Balances(t.Context())
		check(name, err)
	}

	for name, h := range map[string]http.HandlerFunc{
		"API error":  reply(500, `{"error":"bad `+all+`"}`),
		"unreadable": reply(200, `{"status":0,"debug":"`+all+`"}`),
		"broken off": broken(200, `{"status":0,"debug":"`+all+`"`),
		"escaped":    reply(400, `{"error":"`+strings.ReplaceAll(all, ":", `\u003a`)+`"}`),
	} {
		c, _ := newClient(t, h)
		_, err := c.Balances(t.Context())
		check(name, err)
	}

	c, err := NewClient(Options{
		BaseURL: "http://user:" + testSecret + "@127.0.0.1:1", APIKey: testKey, APISecret: testSecret, MaxRetries: -1,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.Balances(t.Context())
	check("dial failure", err)
	_, err = c.Markets(context.Background())
	check("public dial failure", err)
}
