package wire

import (
	"encoding/json"
	"errors"
	"math/big"
	"strings"
	"testing"
	"time"
)

func TestDecimalText(t *testing.T) {
	good := map[string]string{
		`44930.52`:                   "44930.52",
		`"44930.52"`:                 "44930.52",
		`13144015921`:                "13144015921",
		`0.00000001`:                 "0.00000001",
		`1e-8`:                       "0.00000001",
		`1.25E-7`:                    "0.000000125",
		`-3e-7`:                      "-0.0000003",
		`12.5e1`:                     "125",
		`1.5e+3`:                     "1500",
		`12.345e1`:                   "123.45",
		`0e0`:                        "0",
		`-1.64`:                      "-1.64",
		`1.50`:                       "1.50",
		`0`:                          "0",
		`2909177.9988228367`:         "2909177.9988228367",
		`123456789012345678.1234567`: "123456789012345678.1234567",
		`null`:                       "",
	}
	for in, want := range good {
		var d Decimal
		if err := json.Unmarshal([]byte(in), &d); err != nil || string(d) != want {
			t.Errorf("%s: got %q, %v, want %q", in, d, err, want)
		}
	}
	for _, in := range []string{`"abc"`, `{}`, `[]`, `""`, `"-"`, `true`, `"1,000"`, `" 1"`, `"NaN"`, `"Inf"`, `"0x10"`, `"01"`, `"1."`, `".5"`, `"+1"`, `1e999`, `"1e"`, `"null"`} {
		d := Decimal("old")
		if err := json.Unmarshal([]byte(in), &d); err == nil {
			t.Errorf("%s: got %q, want an error", in, d)
		}
	}
}

func FuzzDecimalText(f *testing.F) {
	for _, s := range []string{`1e-8`, `-12.50E+3`, `"0.1"`, `null`, `"abc"`, `0.0e5`, `1e100`} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		got, err := DecimalText([]byte(s))
		if err != nil || got == "" {
			return
		}
		if !IsPlainDecimal(strings.TrimPrefix(got, "-")) {
			t.Fatalf("%q became %q, not a plain decimal", s, got)
		}
		want, ok := new(big.Rat).SetString(strings.Trim(s, `"`))
		value, _ := new(big.Rat).SetString(got)
		if !ok || want.Cmp(value) != 0 {
			t.Fatalf("%q became %q, a different value", s, got)
		}
	})
}

func TestTimeFormats(t *testing.T) {
	want := time.Date(2026, 12, 21, 23, 40, 59, 0, time.UTC)
	for in, want := range map[string]time.Time{
		`1797896459`:    want,
		`1797896459000`: want,
		`1797896459123`: want.Add(123 * time.Millisecond),
		`null`:          {},
	} {
		var got UnixTime
		if err := json.Unmarshal([]byte(in), &got); err != nil || !got.Equal(want) || got.Location() != time.UTC {
			t.Errorf("%s: got %v, %v, want %v", in, got, err, want)
		}
	}
	for _, in := range []string{`0`, `-1`, `"1797896459"`, `1.5`, `"now"`, `{}`} {
		var got UnixTime
		if err := got.UnmarshalJSON([]byte(in)); err == nil {
			t.Errorf("%s: got %v, want an error", in, got)
		}
	}
}

func TestDisplayAmount(t *testing.T) {
	for in, want := range map[string]string{
		`"1,452.36 silly"`:             "1452.36",
		`"2 usdt"`:                     "2",
		`"0.00 xaut (gold mili gram)"`: "0.00",
		`"1,319,977 irr"`:              "1319977",
		`"-5 1inch"`:                   "-5",
		`"1234567.5 币安人生"`:             "1234567.5",

		// Everything else is left empty rather than misread.
		`"1.2 million rial"`: "", `"1 452.36 usdt"`: "", `"1 452,36 usdt"`: "", `"1\u00a0452.36 usdt"`: "",
		`"1.452,36 usdt"`: "", `"0,05 btc"`: "", `"1.234,5678 usdt"`: "", `"1,2,,3 x"`: "", `"1452,360 irr"`: "",
		`"۱,۴۵۲ usdt"`: "", `"usdt 5"`: "", `"5"`: "", `"5usdt"`: "", `"5  usdt"`: "", `"5 usdt "`: "", `"5 "`: "",
		`"01 usdt"`: "", `"1e3 usdt"`: "", `".5 usdt"`: "", `"5. usdt"`: "", `"5 6"`: "",
		`""`: "", `"usdt"`: "", `null`: "", `5`: "", `{}`: "", `["1 usdt"]`: "",
	} {
		got := DisplayAmount("old")
		if err := json.Unmarshal([]byte(in), &got); err != nil || string(got) != want {
			t.Errorf("%s: got %q, %v, want %q", in, got, err, want)
		}
	}
}

func TestInfo(t *testing.T) {
	var v struct {
		A, B Info[string]
		C    Info[UnixTime]
		D    Info[Decimal]
		E, F Info[Decimal]
		G    Info[[]int]
	}
	v.B.Value = "old"
	if err := json.Unmarshal([]byte(`{"A":"x","B":{"en":"x"},"C":"2026-12-22 00:00","D":"-","E":1e-3,"F":null,"G":[1,"x"]}`), &v); err != nil {
		t.Fatal(err)
	}
	if v.A.Value != "x" || v.B.Value != "" || !v.C.Value.IsZero() || v.D.Value != "" || v.E.Value != "0.001" || v.F.Value != "" || v.G.Value != nil {
		t.Errorf("got %+v", v)
	}
}

func TestMap(t *testing.T) {
	for in, want := range map[string]int{`[]`: 0, `{}`: 0, `{"1":2}`: 1} {
		var m Map[int64, int]
		if err := json.Unmarshal([]byte(in), &m); err != nil || m == nil || len(m) != want {
			t.Errorf("%s: got %v, %v", in, m, err)
		}
	}
	for _, in := range []string{`[1]`, `[{}]`, `"x"`, `{"a":1}`} {
		m := Map[int64, int]{1: 1}
		if err := json.Unmarshal([]byte(in), &m); err == nil {
			t.Errorf("%s: got %v, want an error", in, m)
		}
	}
	m := Map[int64, int]{1: 1}
	if err := json.Unmarshal([]byte(`null`), &m); err != nil || m != nil {
		t.Errorf("null: got %v, %v", m, err)
	}
}

func TestLooseTextAndFlag(t *testing.T) {
	var v struct {
		A, B, C LooseText
		D, E    Flag
	}
	if err := json.Unmarshal([]byte(`{"A":"603,794 irr","B":1e-3,"C":null,"D":1,"E":0}`), &v); err != nil {
		t.Fatal(err)
	}
	if v.A != "603,794 irr" || v.B != "0.001" || v.C != "" || !v.D || v.E {
		t.Errorf("got %+v", v)
	}
	for _, in := range []string{`{"A":{}}`, `{"D":2}`, `{"D":null}`} {
		if err := json.Unmarshal([]byte(in), &v); err == nil {
			t.Errorf("%s: want an error", in)
		}
	}
}

func TestLevels(t *testing.T) {
	var got Levels
	in := ` [ [2915001, 205.83,599994655.83,false,null,66,1797896504821] ,["0.00001",1e-8,"a,]\"[",{"x":[1,2]}],[1,2] ] `
	if err := json.Unmarshal([]byte(in), &got); err != nil {
		t.Fatal(err)
	}
	want := Levels{{"2915001", "205.83"}, {"0.00001", "0.00000001"}, {"1", "2"}}
	if len(got) != 3 || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
		t.Errorf("got %q", got)
	}
	if err := json.Unmarshal([]byte(`[]`), &got); err != nil || got == nil || len(got) != 0 {
		t.Errorf("empty list: got %v, %v", got, err)
	}
}

func TestBadPriceIsError(t *testing.T) {
	for _, in := range []string{
		`[["abc",1]]`, `[[1,"abc"]]`, `[[null,1]]`, `[[1,null]]`, `[[1]]`, `[[]]`, `[1]`, `[null]`, `{}`, `"x"`, `[{"price":1}]`, `[["",1]]`,
	} {
		var got Levels
		if err := json.Unmarshal([]byte(in), &got); err == nil || got != nil {
			t.Errorf("%s: got %v, %v, want an error and nothing decoded", in, got, err)
		}
	}
}

// ArrayElements must split exactly as encoding/json does.
func FuzzArrayElements(f *testing.F) {
	for _, s := range []string{`[]`, `[1,"a,]\"",[2,{"b":[3]}],null]`, ` [ [1] , 2 ] `, `[""]`, `[[[]],{}]`, `{"a":1}`, `["\\",1]`} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if !json.Valid([]byte(s)) {
			return
		}
		var want []json.RawMessage
		wantErr := json.Unmarshal([]byte(s), &want) != nil || strings.TrimSpace(s) == "null"
		var got []string
		err := ArrayElements([]byte(s), func(i int, e []byte) error {
			if i != len(got) {
				t.Fatalf("index %d, want %d", i, len(got))
			}
			got = append(got, string(e))
			return nil
		})
		if (err != nil) != wantErr {
			t.Fatalf("%q: error %v, want error %v", s, err, wantErr)
		}
		if err != nil {
			return
		}
		if len(got) != len(want) {
			t.Fatalf("%q: got %d elements, want %d", s, len(got), len(want))
		}
		for i := range got {
			if got[i] != string(want[i]) {
				t.Fatalf("%q: element %d is %q, want %q", s, i, got[i], want[i])
			}
		}
	})
}

func FuzzBook(f *testing.F) {
	f.Add(`{"buys":[[2915001,205.83]],"sells":[]}`)
	f.Add(`{"buys":[["x",1]],"sells":null}`)
	f.Fuzz(func(t *testing.T, s string) {
		var w Book
		if json.Unmarshal([]byte(s), &w) != nil || w.Check() != nil {
			return
		}
		bids, asks := Sides[Level](w)
		if len(bids) != len(w.Buys) || len(asks) != len(w.Sells) {
			t.Fatalf("%q lost levels", s)
		}
		for _, level := range append(bids, asks...) {
			for _, v := range []string{level.Price, level.Amount} {
				if !IsPlainDecimal(strings.TrimPrefix(v, "-")) {
					t.Fatalf("%q gave the value %q", s, v)
				}
			}
		}
	})
}

func FuzzTrade(f *testing.F) {
	f.Add(`[2922500,2.838,"2026-12-21 23:40:59","buy",1797896459,"0920abd5"]`)
	f.Add(`[null,1]`)
	f.Fuzz(func(t *testing.T, s string) {
		var w Trade
		if json.Unmarshal([]byte(s), &w) != nil || s == "null" {
			return
		}
		if w.ID == "" || w.Side == "" || w.Time.IsZero() || w.Price == "" || w.Amount == "" {
			t.Fatalf("%q gave the incomplete trade %+v", s, w)
		}
	})
}

func TestArrayElementsStopsOnError(t *testing.T) {
	stop := errors.New("stop")
	n := 0
	if err := ArrayElements([]byte(`[1,2,3]`), func(int, []byte) error { n++; return stop }); err != stop || n != 1 {
		t.Errorf("got %v after %d elements", err, n)
	}
}
