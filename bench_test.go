package ramzinex

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// bookBody is a response with n levels per side, in the format of the exchange.
func bookBody(n int) []byte {
	side := func(price, step int) string {
		rows := make([]string, n)
		for i := range rows {
			rows[i] = fmt.Sprintf("[%d,%d.83,%d.8300004,false,null,66,1797896504821]", price+step*i, 205+i, 599994655+i)
		}
		return "[" + strings.Join(rows, ",") + "]"
	}
	return []byte(`{"status":0,"data":{"buys":` + side(2915001, -625) + `,"sells":` + side(2953750, -625) + `}}`)
}

func BenchmarkDecodeOrderBook(b *testing.B) {
	body := bookBody(50)
	b.SetBytes(int64(len(body)))
	b.ReportAllocs()
	for b.Loop() {
		var out bookEnvelope
		if err := json.Unmarshal(body, &out); err != nil {
			b.Fatal(err)
		}
		if book := newOrderBook(*out.Data); len(book.Asks) != 50 {
			b.Fatal("lost levels")
		}
	}
}

func BenchmarkOrderBook(b *testing.B) {
	c, err := NewClient(Options{
		BaseURL:    "http://127.0.0.1",
		HTTPClient: &http.Client{Transport: inMemory{reply(200, string(bookBody(50)))}},
	})
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := c.OrderBook(b.Context(), 11); err != nil {
			b.Fatal(err)
		}
	}
}
