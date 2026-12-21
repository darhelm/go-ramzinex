package utils

import (
	"encoding/json"
	"sync"
	"testing"
	"time"
)

type page struct {
	Offset int64 `json:"offset,omitempty"`
	Limit  int64 `json:"limit,omitempty"`
}

type Extra struct {
	Symbol string `json:"symbol"`
	Note   string `json:"note"`
}

type query struct {
	page
	*Extra
	Symbol  string      `json:"symbol,omitempty"`
	Price   json.Number `json:"price"`
	Rate    float64     `json:"rate"`
	Small   float32     `json:"small"`
	Count   uint32      `json:"count"`
	Pairs   []int64     `json:"pairs,omitempty"`
	IsBuy   *bool       `json:"isBuy,omitempty"`
	At      time.Time   `json:"at"`
	NoName  string      `json:",omitempty"`
	Ignored string      `json:"-"`
	NoTag   string
	private string
}

type loop struct {
	*loop
	A int `json:"a"`
}

func TestStructToURLParams(t *testing.T) {
	f := false
	var nilQuery *query
	tests := []struct {
		name string
		in   any
		want string
	}{
		{"nil", nil, ""},
		{"nil pointer", nilQuery, ""},
		{"zero struct", query{}, ""},
		{"tag options are not part of the key", query{Symbol: "usdtirr"}, "symbol=usdtirr"},
		{"embedded struct", query{page: page{Offset: 5, Limit: 10}}, "limit=10&offset=5"},
		{"embedded pointer, outer field wins", query{Extra: &Extra{Symbol: "x", Note: "n"}, Symbol: "y"}, "note=n&symbol=y"},
		{"pointer to struct", &query{Count: 3}, "count=3"},
		{"slice repeats the key", query{Pairs: []int64{2, 11}}, "pairs=2&pairs=11"},
		{"pointer to false is sent", query{IsBuy: &f}, "isBuy=false"},
		{"exact numbers", query{Price: "0.00000001", Rate: 1e-8, Small: 0.1}, "price=0.00000001&rate=0.00000001&small=0.1"},
		{"text marshaler", query{At: time.Unix(0, 0).UTC()}, "at=1970-01-01T00%3A00%3A00Z"},
		{"escaping", query{Symbol: "a b&c=ت"}, "symbol=a+b%26c%3D%D8%AA"},
		{"empty tag name uses the field name", query{NoName: "v"}, "NoName=v"},
		{"skipped fields", query{Ignored: "a", NoTag: "b", private: "c"}, ""},
		{"map", map[string]any{"b": 0, "a": "x", "n": nil}, "a=x&b=0"},
		{"recursive type", loop{A: 1}, "a=1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := StructToURLParams(tt.in)
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestStructToURLParamsErrors(t *testing.T) {
	for _, in := range []any{
		42,
		map[int]string{1: "a"},
		struct {
			C chan int `json:"c"`
		}{make(chan int)},
	} {
		if got, err := StructToURLParams(in); err == nil {
			t.Errorf("%T: got %q, want an error", in, got)
		}
	}
}

func TestStructToURLParamsConcurrent(t *testing.T) {
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			if got, _ := StructToURLParams(query{Symbol: "s"}); got != "symbol=s" {
				t.Errorf("got %q", got)
			}
		})
	}
	wg.Wait()
}

func BenchmarkStructToURLParams(b *testing.B) {
	in := query{Symbol: "usdtirr", Pairs: []int64{2, 11}, page: page{Limit: 10}}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := StructToURLParams(in); err != nil {
			b.Fatal(err)
		}
	}
}
