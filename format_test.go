package ramzinex

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

func TestFormattingHidesSecrets(t *testing.T) {
	opts := Options{
		BaseURL: "https://user:hunter2@127.0.0.1", MarketDataURL: "https://user:hunter2@127.0.0.2",
		APIKey: testKey, APISecret: testSecret, UserAgent: "agent",
	}
	c, err := NewClient(opts)
	if err != nil {
		t.Fatal(err)
	}
	c.hidden().tokens.value = testToken
	invalid := Options{BaseURL: "https://user:hunter2@127.0.0.1:x", MarketDataURL: "https://127.0.0.1?key=hunter2"}
	noScheme := Options{BaseURL: "user:hunter2@127.0.0.1", MarketDataURL: "//user:hunter2@127.0.0.1"}
	tokens := Options{BaseURL: "https://hunter2@127.0.0.1", MarketDataURL: "https://127.0.0.1#hunter2"}
	path := Options{BaseURL: "https://127.0.0.1/hunter2", MarketDataURL: "127.0.0.1/user:hunter2@x"}

	type holder struct {
		c *Client
		C *Client
		O Options
	}
	values := map[string]any{
		"options": opts, "options pointer": &opts, "invalid options": invalid, "no scheme": noScheme, "tokens": tokens, "path": path, "client": c,
		"in a struct": holder{c, c, opts}, "in a list": []any{c, opts, &opts},
	}
	for name, value := range values {
		var texts []string
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%d"} {
			texts = append(texts, fmt.Sprintf(verb, value))
		}
		var log bytes.Buffer
		slog.New(slog.NewTextHandler(&log, nil)).Info("x", "value", value)
		slog.New(slog.NewJSONHandler(&log, nil)).Info("x", "value", value)
		data, err := json.Marshal(value)
		if err != nil || strings.Contains(log.String(), "ERROR") {
			t.Errorf("%s: %v, %s", name, err, log.String())
		}
		texts = append(texts, log.String(), string(data))
		for _, text := range texts {
			for _, secret := range []string{testKey, testSecret, testToken, "hunter2"} {
				if strings.Contains(text, secret) || strings.Contains(text, fmt.Sprintf("%x", secret)) {
					t.Errorf("%s shows %q: %s", name, secret, text)
				}
			}
		}
	}

	if got := opts.String(); !strings.Contains(got, "APIKey:[redacted]") || !strings.Contains(got, "127.0.0.1") || !strings.Contains(got, "UserAgent:agent") {
		t.Errorf("got %s", got)
	}
	if got := (Options{}).String(); strings.Contains(got, "redacted") {
		t.Errorf("empty options: %s", got)
	}
	if got := fmt.Sprint(c); got != "ramzinex.Client(https://127.0.0.1/[redacted])" {
		t.Errorf("got %s", got)
	}
	if got := fmt.Sprint((*Client)(nil)); got != "ramzinex.Client(nil)" {
		t.Errorf("got %s", got)
	}
}

type secretTransport struct{ password string }

func (*secretTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, http.ErrNotSupported
}

// The methods of Client do not work for a copy, nor in a private field.
func TestFormattingCopyHidesSecrets(t *testing.T) {
	c, err := NewClient(Options{
		BaseURL: "https://user:hunter2@127.0.0.1", MarketDataURL: "https://user:hunter2@127.0.0.2",
		APIKey: testKey, APISecret: testSecret, HTTPClient: &http.Client{Transport: &secretTransport{"hunter2"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	c.hidden().tokens.value = testToken
	type bare Client
	type holder struct {
		copied  Client
		pointer *Client
	}
	for name, value := range map[string]any{
		"copy": *c, "fields": (*bare)(c), "private field": holder{*c, c}, "pointer to it": &holder{*c, c}, "list": []holder{{*c, c}},
	} {
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%d", "%t"} {
			text := fmt.Sprintf(verb, value)
			for _, secret := range []string{testKey, testSecret, testToken, "hunter2"} {
				if strings.Contains(text, secret) || strings.Contains(text, fmt.Sprintf("%x", secret)) {
					t.Errorf("%s, %s shows %q: %s", name, verb, secret, text)
				}
			}
		}
	}
}

func TestHidePassword(t *testing.T) {
	for raw, want := range map[string]string{
		"": "", "https://a.test:8443": "https://a.test:8443", "https://a.test/": "https://a.test/",
		"https://a.test/api": "https://a.test/[redacted]", "https://u:p@a.test": "https://a.test/[redacted]",
		"https://a.test?x": "https://a.test/[redacted]", "https://a.test#x": "https://a.test/[redacted]",
		"u:p@a.test": "[invalid URL]", "//u:p@a.test": "[invalid URL]", "https://a:x": "[invalid URL]",
	} {
		if got := hidePassword(raw); got != want {
			t.Errorf("%q: got %q, want %q", raw, got, want)
		}
	}
}

func TestOptionsJSON(t *testing.T) {
	// Options can be read from a file, with the credentials.
	want := Options{APIKey: testKey, APISecret: testSecret, BaseURL: "https://a.test", MarketDataURL: "https://b.test", Timeout: 5, UserAgent: "agent", MaxRetries: 3}
	type plain Options // Without MarshalJSON.
	data, err := json.Marshal(plain(want))
	if err != nil {
		t.Fatal(err)
	}
	var got Options
	if err := json.Unmarshal(data, &got); err != nil || got != want {
		t.Errorf("read %+v, %v", plain(got), err)
	}

	// Everything else is written, so a new field must be added to MarshalJSON.
	want.HTTPClient = http.DefaultClient
	if data, err = json.Marshal(want); err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	for _, f := range reflect.VisibleFields(reflect.TypeFor[Options]()) {
		if _, ok := fields[f.Name]; ok == (f.Name == "HTTPClient") {
			t.Errorf("%s: written = %v", f.Name, ok)
		}
	}
	got = Options{}
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	want.APIKey, want.APISecret, want.HTTPClient = "[redacted]", "[redacted]", nil
	if got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}
