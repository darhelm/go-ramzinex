package ramzinex

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"time"
)

// secrets is only used through a pointer. Package fmt prints the address of a
// pointer inside a struct, so a formatted Client never shows them.
type secrets struct {
	apiKey        string
	apiSecret     string
	baseURL       string // The URLs may hold a password.
	marketDataURL string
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
// options from JSON is not affected, but [NewClient] refuses a credential that was
// written by this method.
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
	return "ramzinex.Client(" + hidePassword(c.baseURL) + ")"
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

func hidePassword(raw string) string {
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "[invalid URL]"
	}
	if u.RawQuery != "" {
		u.RawQuery = redactedText
	}
	return u.Redacted()
}
