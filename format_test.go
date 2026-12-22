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
	c.tokens.value = testToken
	invalid := Options{BaseURL: "https://user:hunter2@127.0.0.1:x", MarketDataURL: "https://127.0.0.1?key=hunter2"}

	type holder struct {
		c *Client
		C *Client
		O Options
	}
	values := map[string]any{
		"options": opts, "options pointer": &opts, "invalid options": invalid, "client": c,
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
	// Without the methods, as for a client that is copied into a private field.
	type bare Client
	if text := fmt.Sprintf("%+v %#v", (*bare)(c), (*bare)(c)); strings.Contains(text, testKey) || strings.Contains(text, testSecret) || strings.Contains(text, testToken) || strings.Contains(text, "hunter2") {
		t.Errorf("the fields show a secret: %s", text)
	}

	if got := opts.String(); !strings.Contains(got, "APIKey:[redacted]") || !strings.Contains(got, "127.0.0.1") || !strings.Contains(got, "UserAgent:agent") {
		t.Errorf("got %s", got)
	}
	if got := (Options{}).String(); strings.Contains(got, "redacted") {
		t.Errorf("empty options: %s", got)
	}
	if got := fmt.Sprint(c); got != "ramzinex.Client(https://user:xxxxx@127.0.0.1)" {
		t.Errorf("got %s", got)
	}
	if got := fmt.Sprint((*Client)(nil)); got != "ramzinex.Client(nil)" {
		t.Errorf("got %s", got)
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
