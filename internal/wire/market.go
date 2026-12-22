package wire

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"
)

// Level is one price of an order book.
type Level struct{ Price, Amount string }

// Book is an order book as sent.
type Book struct {
	Buys  Levels `json:"buys"`
	Sells Levels `json:"sells"`
}

// Levels decodes rows of [price, amount, total, ...]. The remaining elements are
// not documented.
type Levels []Level

func (l *Levels) UnmarshalJSON(b []byte) error {
	list := make(Levels, 0, min(len(b)/48, 64)) // Most rows take 48 bytes or more.
	err := ArrayElements(b, func(i int, row []byte) error {
		var level Level
		err := ArrayElements(row, func(j int, value []byte) (err error) {
			switch j {
			case 0:
				level.Price, err = DecimalText(value)
			case 1:
				level.Amount, err = DecimalText(value)
			}
			return err
		})
		if err == nil {
			err = Present("price", level.Price, "amount", level.Amount)
		}
		if err != nil {
			return fmt.Errorf("order book level %d: %w", i, err)
		}
		list = append(list, level)
		return nil
	})
	if err != nil {
		return err
	}
	*l = list
	return nil
}

// Check returns an error if a side is missing.
func (w Book) Check() error {
	if w.Buys == nil || w.Sells == nil {
		return errors.New("order book has no buys or no sells")
	}
	return nil
}

// Sides converts both sides, each with the best price first. The exchange sends
// the asks in the opposite order.
func Sides[L ~struct{ Price, Amount string }](w Book) (bids, asks []L) {
	bids, asks = convert[L](w.Buys), convert[L](w.Sells)
	if len(bids) > 1 && lessDecimal(w.Buys[0].Price, w.Buys[len(bids)-1].Price) {
		slices.Reverse(bids)
	}
	if len(asks) > 1 && lessDecimal(w.Sells[len(asks)-1].Price, w.Sells[0].Price) {
		slices.Reverse(asks)
	}
	return bids, asks
}

func convert[L ~struct{ Price, Amount string }](levels Levels) []L {
	out := make([]L, len(levels))
	for i, level := range levels {
		out[i] = L(level)
	}
	return out
}

// Trade is an executed trade.
type Trade struct {
	ID     string
	Price  string
	Amount string
	Side   string
	Time   time.Time
}

// UnmarshalJSON reads [price, amount, "date time", side, Unix time, hash].
func (w *Trade) UnmarshalJSON(b []byte) error {
	err := ArrayElements(b, func(i int, value []byte) (err error) {
		switch i {
		case 0:
			w.Price, err = DecimalText(value)
		case 1:
			w.Amount, err = DecimalText(value)
		case 3:
			err = json.Unmarshal(value, &w.Side)
		case 4:
			var t UnixTime
			err = t.UnmarshalJSON(value)
			w.Time = t.Time
		case 5:
			err = json.Unmarshal(value, &w.ID)
		}
		return err
	})
	if err == nil {
		err = Present("price", w.Price, "amount", w.Amount, "side", w.Side, "id", w.ID)
	}
	if err == nil && w.Side != "buy" && w.Side != "sell" {
		err = fmt.Errorf("unknown side %.40q", w.Side)
	}
	if err == nil && w.Time.IsZero() {
		err = errors.New("missing time")
	}
	if err != nil {
		return fmt.Errorf("trade: %w", err)
	}
	return nil
}
