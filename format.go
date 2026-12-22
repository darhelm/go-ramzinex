package ramzinex

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"time"
)

// secrets is only reached through a function. Package fmt prints the address of a
// function, but follows a pointer if the verb does not fit, such as %s, and it
// cannot call the methods of a Client that is copied or in a private field.
type secrets struct {
	apiKey        string
	apiSecret     string
	baseURL       string // The URLs may hold a password.
	marketDataURL string
	http          http.Client // It may know the password of a proxy.
	tokens        tokenStore
}

// redacted returns the options without the credentials.
func (o Options) redacted() Options {
	o.APIKey, o.APISecret = hide(o.APIKey), hide(o.APISecret)
	o.BaseURL, o.MarketDataURL = hidePassword(o.BaseURL), hidePassword(o.MarketDataURL)
	return o
}

// String describes the options without the credentials.
func (o Options) String() string {
	type plain Options // Without this method.
	return fmt.Sprintf("%+v", plain(o.redacted()))
}

// MarshalJSON writes the options without the credentials and HTTPClient. Reading
// options from JSON is not affected, but [NewClient] refuses credentials and URLs in
// which this method has hidden something.
//
// A struct that embeds Options inherits this method, so its own fields are not
// written. Use a named field instead.
func (o Options) MarshalJSON() ([]byte, error) {
	o = o.redacted()
	return json.Marshal(struct {
		APIKey, APISecret, BaseURL, MarketDataURL string
		Timeout                                   time.Duration
		UserAgent                                 string
		MaxRetries                                int
	}{o.APIKey, o.APISecret, o.BaseURL, o.MarketDataURL, o.Timeout, o.UserAgent, o.MaxRetries})
}

// Format writes [Options.String] for every verb.
func (o Options) Format(s fmt.State, _ rune) { _, _ = io.WriteString(s, o.String()) }

// LogValue returns [Options.String] for package log/slog.
func (o Options) LogValue() slog.Value { return slog.StringValue(o.String()) }

// String describes the client without its credentials.
func (c *Client) String() string {
	if c == nil {
		return "ramzinex.Client(nil)"
	}
	return "ramzinex.Client(" + hidePassword(c.hidden().baseURL) + ")"
}

// Format writes [Client.String] for every verb.
func (c *Client) Format(s fmt.State, _ rune) { _, _ = io.WriteString(s, c.String()) }

// LogValue returns [Client.String] for package log/slog.
func (c *Client) LogValue() slog.Value { return slog.StringValue(c.String()) }

const redactedText = "[redacted]"

func hide(secret string) string {
	if secret == "" {
		return ""
	}
	return redactedText
}

// hidePassword returns the scheme and host of a URL, with a placeholder for the
// rest, any part of which can hold a password.
func hidePassword(raw string) string {
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "[invalid URL]"
	}
	short := u.Scheme + "://" + u.Host
	if raw == short || raw == short+"/" {
		return raw
	}
	return short + "/" + redactedText
}
