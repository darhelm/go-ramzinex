package ramzinex

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strconv"
	"strings"
	"time"
)

// payload is a response body that can tell whether it is a complete success.
type payload interface {
	// failed reports a non-zero status.
	failed() bool
	// check returns an error if a required part is missing.
	check() error
}

// ack is a response of which only the status matters.
type ack struct {
	Status *int64 `json:"status"`
}

func (a *ack) failed() bool { return a.Status != nil && *a.Status != 0 }

func (a *ack) check() error {
	if a.Status == nil {
		return errors.New("response has no status")
	}
	return nil
}

// envelope is the usual response: a status, 0 on success, and the data.
type envelope[T any] struct {
	ack
	Data *T `json:"data"`
}

func (e *envelope[T]) check() error {
	if err := e.ack.check(); err != nil {
		return err
	}
	if e.Data == nil {
		return errors.New("response has no data")
	}
	return nil
}

// decimal is a number kept as the digits the API sent, as a JSON number or
// string. Exponents are written out, and null becomes "".
type decimal string

func (d *decimal) UnmarshalJSON(b []byte) error {
	s, err := decimalText(b)
	*d = decimal(s)
	return err
}

func decimalText(b []byte) (string, error) {
	if string(b) == "null" {
		return "", nil
	}
	s := string(b)
	if len(s) > 2 && s[0] == '"' && s[len(s)-1] == '"' {
		s = s[1 : len(s)-1]
	}
	if isPlainDecimal(strings.TrimPrefix(s, "-")) {
		return s, nil
	}
	mantissa, exponent, found := strings.Cut(strings.ToLower(s), "e")
	exp, err := strconv.Atoi(exponent)
	if !found || err != nil || exp < -100 || exp > 100 || !isPlainDecimal(strings.TrimPrefix(mantissa, "-")) {
		return "", fmt.Errorf("cannot read %.40q as a number", b)
	}
	return expand(mantissa, exp), nil
}

// isPlainDecimal reports whether s is a JSON number without sign and exponent.
func isPlainDecimal(s string) bool {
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

// present returns an error naming the first empty value of name, value pairs.
func present(pairs ...string) error {
	for i := 0; i < len(pairs); i += 2 {
		if pairs[i+1] == "" {
			return fmt.Errorf("missing %s", pairs[i])
		}
	}
	return nil
}

// looseText is a string or number kept as text. null becomes "".
type looseText string

func (t *looseText) UnmarshalJSON(b []byte) error {
	if len(b) > 0 && b[0] == '"' {
		return json.Unmarshal(b, (*string)(t))
	}
	s, err := decimalText(b)
	*t = looseText(s)
	return err
}

// displayAmount is a number formatted for display, such as "1,452.36 usdt". null
// becomes "".
type displayAmount string

func (a *displayAmount) UnmarshalJSON(b []byte) error {
	if string(b) == "null" {
		*a = ""
		return nil
	}
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	number, _, _ := strings.Cut(s, " ")
	number, err := decimalText([]byte(strings.ReplaceAll(number, ",", "")))
	if err == nil && number == "" {
		err = fmt.Errorf("cannot read %.40q as an amount", s)
	}
	*a = displayAmount(number)
	return err
}

// flag is a boolean sent as 0 or 1.
type flag bool

func (f *flag) UnmarshalJSON(b []byte) error {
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

// unixTime reads a Unix time. The API sends seconds in some places and
// milliseconds in others, and documents seconds in a field named
// "created_at_ms". The unit is therefore taken from the size: 1e11 is the year
// 5138 in seconds and 1973 in milliseconds.
type unixTime struct{ time.Time }

func (t *unixTime) UnmarshalJSON(b []byte) error {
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

// arrayElements calls yield with each element of the JSON array b, which must be
// valid JSON, as it is inside UnmarshalJSON. Order books are long arrays of
// short mixed arrays, which are slow to decode through interface values.
func arrayElements(b []byte, yield func(i int, element []byte) error) error {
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
