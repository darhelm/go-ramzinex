// Package wire decodes the parts of the exchange's JSON that the REST API and
// the WebSocket stream have in common.
package wire

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/big"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Decimal is a number kept as the digits the API sent, as a JSON number or
// string. Exponents are written out, and null becomes "".
type Decimal string

func (d *Decimal) UnmarshalJSON(b []byte) error {
	s, err := DecimalText(b)
	*d = Decimal(s)
	return err
}

// DecimalText returns the JSON number or string b as a plain decimal, and "" for
// null.
func DecimalText(b []byte) (string, error) {
	if string(b) == "null" {
		return "", nil
	}
	s := string(b)
	if len(s) > 2 && s[0] == '"' && s[len(s)-1] == '"' {
		s = s[1 : len(s)-1]
	}
	if IsPlainDecimal(strings.TrimPrefix(s, "-")) {
		return s, nil
	}
	mantissa, exponent, found := strings.Cut(strings.ToLower(s), "e")
	exp, err := strconv.Atoi(exponent)
	if !found || err != nil || exp < -100 || exp > 100 || !IsPlainDecimal(strings.TrimPrefix(mantissa, "-")) {
		return "", fmt.Errorf("cannot read %.40q as a number", b)
	}
	return expand(mantissa, exp), nil
}

// IsPlainDecimal reports whether s is a JSON number without sign and exponent.
func IsPlainDecimal(s string) bool {
	whole, fraction, dot := strings.Cut(s, ".")
	if !isDigits(whole) || len(whole) > 1 && whole[0] == '0' {
		return false
	}
	return !dot || isDigits(fraction)
}

func isDigits(s string) bool {
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return s != ""
}

// expand writes mantissa × 10^exp without an exponent.
func expand(mantissa string, exp int) string {
	number, negative := strings.CutPrefix(mantissa, "-")
	whole, fraction, _ := strings.Cut(number, ".")
	digits, point := whole+fraction, len(whole)+exp
	if point <= 0 {
		digits, point = strings.Repeat("0", 1-point)+digits, 1
	}
	if missing := point - len(digits); missing > 0 {
		digits += strings.Repeat("0", missing)
	}
	whole, fraction = strings.TrimLeft(digits[:point], "0"), digits[point:]
	if whole == "" {
		whole = "0"
	}
	if fraction != "" {
		whole += "." + fraction
	}
	if negative {
		whole = "-" + whole
	}
	return whole
}

// lessDecimal compares two decimals exactly.
func lessDecimal(a, b string) bool {
	x, okX := new(big.Rat).SetString(a)
	y, okY := new(big.Rat).SetString(b)
	return okX && okY && x.Cmp(y) < 0
}

// Present returns an error naming the first empty value of name, value pairs.
func Present(pairs ...string) error {
	for i := 0; i < len(pairs); i += 2 {
		if pairs[i+1] == "" {
			return fmt.Errorf("missing %s", pairs[i])
		}
	}
	return nil
}

// LooseText is a string or number kept as text. null becomes "".
type LooseText string

func (t *LooseText) UnmarshalJSON(b []byte) error {
	if len(b) > 0 && b[0] == '"' {
		return json.Unmarshal(b, (*string)(t))
	}
	s, err := DecimalText(b)
	*t = LooseText(s)
	return err
}

// DisplayAmount is a number formatted for display, such as "1,452.36 usdt". It is
// rounded. Anything but a number and a unit becomes "": guessing at another
// format could change the value.
type DisplayAmount string

var displayAmount = regexp.MustCompile(`^(-?(?:\d{1,3}(?:,\d{3})+|\d+)(?:\.\d+)?) [^\s.,]*\pL[^\s.,]*(?: \([^()]*\))?$`)

func (a *DisplayAmount) UnmarshalJSON(b []byte) error {
	*a = ""
	var s string
	if json.Unmarshal(b, &s) != nil {
		return nil
	}
	if m := displayAmount.FindStringSubmatch(s); m != nil {
		number := strings.ReplaceAll(m[1], ",", "")
		if IsPlainDecimal(strings.TrimPrefix(number, "-")) {
			*a = DisplayAmount(number)
		}
	}
	return nil
}

// Info is a value that is only informative. It stays zero if it cannot be read,
// so that it does not make a whole response unreadable.
type Info[T any] struct{ Value T }

func (v *Info[T]) UnmarshalJSON(b []byte) error {
	var value T
	if json.Unmarshal(b, &value) != nil {
		value = *new(T)
	}
	v.Value = value
	return nil
}

// Map is a JSON object. An empty one may also be sent as [].
type Map[K comparable, V any] map[K]V

func (m *Map[K, V]) UnmarshalJSON(b []byte) error {
	*m = nil
	if string(b) == "[]" {
		*m = Map[K, V]{}
		return nil
	}
	return json.Unmarshal(b, (*map[K]V)(m))
}

// Flag is a boolean sent as 0 or 1.
type Flag bool

func (f *Flag) UnmarshalJSON(b []byte) error {
	switch string(b) {
	case "0", "false":
		*f = false
	case "1", "true":
		*f = true
	default:
		return fmt.Errorf("cannot read %.40q as a flag", b)
	}
	return nil
}

// UnixTime reads a Unix time. The API sends seconds in some places and
// milliseconds in others, and documents seconds in a field named
// "created_at_ms". The unit is therefore taken from the size: 1e11 is the year
// 5138 in seconds and 1973 in milliseconds.
type UnixTime struct{ time.Time }

func (t *UnixTime) UnmarshalJSON(b []byte) error {
	if string(b) == "null" {
		return nil
	}
	n, err := strconv.ParseInt(string(b), 10, 64)
	if err != nil || n <= 0 {
		return fmt.Errorf("cannot read %.40q as a Unix time", b)
	}
	if n < 1e11 {
		t.Time = time.Unix(n, 0).UTC()
	} else {
		t.Time = time.UnixMilli(n).UTC()
	}
	return nil
}

// ArrayElements calls yield with each element of the JSON array b, which must be
// valid JSON, as it is inside UnmarshalJSON. Order books are long arrays of
// short mixed arrays, which are slow to decode through interface values.
func ArrayElements(b []byte, yield func(i int, element []byte) error) error {
	b = bytes.TrimSpace(b)
	if len(b) < 2 || b[0] != '[' || b[len(b)-1] != ']' {
		return fmt.Errorf("expected an array, got %.40q", b)
	}
	depth, start, index := 0, 1, 0
	emit := func(end int) error {
		element := bytes.TrimSpace(b[start:end])
		if len(element) == 0 {
			return nil // Only in an empty array.
		}
		start = end + 1
		index++
		return yield(index-1, element)
	}
	for i := 1; i < len(b)-1; i++ {
		switch b[i] {
		case '"':
			for i++; i < len(b)-1 && b[i] != '"'; i++ {
				if b[i] == '\\' {
					i++
				}
			}
		case '[', '{':
			depth++
		case ']', '}':
			depth--
		case ',':
			if depth == 0 {
				if err := emit(i); err != nil {
					return err
				}
			}
		}
	}
	return emit(len(b) - 1)
}
