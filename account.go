package ramzinex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/darhelm/go-ramzinex/internal/wire"
)

// Balance is the holding of one currency.
type Balance struct {
	CurrencyID int64  // See [Client.Currencies].
	Total      string // Includes InOrders.
	InOrders   string // Locked in open orders.
}

type balanceWire struct {
	CurrencyID int64        `json:"currency_id"`
	Total      wire.Decimal `json:"total_nr"`
	InOrders   wire.Decimal `json:"in_order_nr"`
}

type balancesEnvelope struct{ envelope[[]balanceWire] }

func (e *balancesEnvelope) check() error {
	if err := e.envelope.check(); err != nil {
		return err
	}
	for i, w := range *e.Data {
		if err := wire.Present("total_nr", string(w.Total), "in_order_nr", string(w.InOrders)); err != nil {
			return fmt.Errorf("balance %d: %w", i, err)
		}
	}
	return checkList("balances", *e.Data, func(w balanceWire) int64 { return w.CurrencyID })
}

// Balances returns the holdings in all currencies.
//
// https://docs.ramzinex.ir/#operation/summaryDesktop
func (c *Client) Balances(ctx context.Context) ([]Balance, error) {
	var out balancesEnvelope
	if err := c.do(ctx, privateRead("/v1.0/exchange/users/me/funds/summaryDesktop"), &out); err != nil {
		return nil, err
	}
	balances := make([]Balance, len(*out.Data))
	for i, w := range *out.Data {
		balances[i] = Balance{CurrencyID: w.CurrencyID, Total: string(w.Total), InOrders: string(w.InOrders)}
	}
	return balances, nil
}

// AvailableBalance returns the amount of a currency that can be spent.
//
// https://docs.ramzinex.ir/#operation/availableCurrencyId
func (c *Client) AvailableBalance(ctx context.Context, currencyID int64) (string, error) {
	return c.balance(ctx, "available", currencyID)
}

// TotalBalance returns the amount of a currency that is held, including what is
// locked in open orders.
//
// https://docs.ramzinex.ir/#operation/totalCurrencyId
func (c *Client) TotalBalance(ctx context.Context, currencyID int64) (string, error) {
	return c.balance(ctx, "total", currencyID)
}

// InOrdersBalance returns the amount of a currency locked in open orders.
//
// https://docs.ramzinex.ir/#operation/inOrderCurrencyId
func (c *Client) InOrdersBalance(ctx context.Context, currencyID int64) (string, error) {
	return c.balance(ctx, "in_orders", currencyID)
}

func (c *Client) balance(ctx context.Context, kind string, currencyID int64) (string, error) {
	if err := checkID("currency", currencyID); err != nil {
		return "", err
	}
	var out envelope[wire.Decimal]
	r := privateRead(fmt.Sprintf("/v1.0/exchange/users/me/funds/%s/currency/%d", kind, currencyID))
	if err := c.do(ctx, r, &out); err != nil {
		return "", err
	}
	return string(*out.Data), nil
}

// Fees holds the account's trading fees.
type Fees struct {
	Quotes  map[string]Fee // By quote currency name: "rial" or "tether".
	Markets map[int64]Fee  // By pair ID, for markets with their own fees.
}

// Fee is a pair of fees in percent, such as "0.25".
type Fee struct {
	MakerPercent string
	TakerPercent string
}

type feeWire Fee

func (w *feeWire) UnmarshalJSON(b []byte) error {
	var object struct {
		Maker wire.Decimal `json:"makerPercent"`
		Taker wire.Decimal `json:"takerPercent"`
	}
	if err := json.Unmarshal(b, &object); err != nil {
		return err
	}
	*w = feeWire{MakerPercent: string(object.Maker), TakerPercent: string(object.Taker)}
	return wire.Present("makerPercent", w.MakerPercent, "takerPercent", w.TakerPercent)
}

type feesEnvelope struct {
	envelope[struct {
		Quotes  wire.Map[string, feeWire] `json:"quotes"`
		Markets wire.Map[int64, feeWire]  `json:"special_markets"`
	}]
}

func (e *feesEnvelope) check() error {
	if err := e.envelope.check(); err != nil {
		return err
	}
	if e.Data.Quotes == nil || e.Data.Markets == nil {
		return errors.New("response has no quotes or no special_markets")
	}
	return nil
}

// Fees returns the account's trading fees.
//
// https://docs.ramzinex.ir/#operation/feeId
func (c *Client) Fees(ctx context.Context) (*Fees, error) {
	var out feesEnvelope
	if err := c.do(ctx, privateRead("/v2.0/exchange/user/fee"), &out); err != nil {
		return nil, err
	}
	fees := &Fees{
		Quotes:  make(map[string]Fee, len(out.Data.Quotes)),
		Markets: make(map[int64]Fee, len(out.Data.Markets)),
	}
	for name, w := range out.Data.Quotes {
		fees.Quotes[name] = Fee(w)
	}
	for id, w := range out.Data.Markets {
		fees.Markets[id] = Fee(w)
	}
	return fees, nil
}

func privateRead(path string) request {
	return request{method: http.MethodGet, path: path, private: true, retry: true}
}
