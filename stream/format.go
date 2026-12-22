package stream

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/url"
)

// String describes the options without a password in the URL.
func (o Options) String() string {
	type plain Options // Without this method.
	o.URL = hidePassword(o.URL)
	return fmt.Sprintf("%+v", plain(o))
}

// MarshalJSON writes the URL without a password. Functions cannot be written.
func (o Options) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct{ URL string }{hidePassword(o.URL)})
}

// Format writes [Options.String] for every verb.
func (o Options) Format(s fmt.State, _ rune) { _, _ = io.WriteString(s, o.String()) }

// LogValue returns [Options.String] for package log/slog.
func (o Options) LogValue() slog.Value { return slog.StringValue(o.String()) }

// String describes the client without a password in the URL.
func (c *Client) String() string {
	if c == nil {
		return "stream.Client(nil)"
	}
	return "stream.Client(" + hidePassword(c.opts.URL) + ")"
}

// Format writes [Client.String] for every verb.
func (c *Client) Format(s fmt.State, _ rune) { _, _ = io.WriteString(s, c.String()) }

// LogValue returns [Client.String] for package log/slog.
func (c *Client) LogValue() slog.Value { return slog.StringValue(c.String()) }

func hidePassword(raw string) string {
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "[invalid URL]"
	}
	if u.RawQuery != "" {
		u.RawQuery = "[redacted]"
	}
	return u.Redacted()
}
