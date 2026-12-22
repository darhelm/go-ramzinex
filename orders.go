package ramzinex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/darhelm/go-ramzinex/internal/wire"
)

// OrderRequest describes a new order.
type OrderRequest struct {
	PairID int64
	Side   string // [SideBuy] or [SideSell].
	Type   string // [OrderTypeLimit] or [OrderTypeMarket].

	// Price is per unit of the base currency, in the quote currency (rial or
	// tether). Required for a limit order; must be empty for a market order.
	Price string

	// Amount is in the base currency, except for a market buy: there it is what
	// to spend, in the quote currency. The documentation says so for markets
	// quoted in rial only, so try a market quoted in tether with little first.
	Amount string
}

func (r OrderRequest) check() error {
	if err := checkID("pair", r.PairID); err != nil {
		return err
	}
	if err := checkSide(r.Side); err != nil {
		return err
	}
	if err := checkAmount("Amount", r.Amount); err != nil {
		return err
	}
	switch r.Type {
	case OrderTypeLimit:
		return checkAmount("Price", r.Price)
	case OrderTypeMarket:
		if r.Price != "" {
			return errors.New("ramzinex: a market order has no Price")
		}
		return nil
	}
	return fmt.Errorf("ramzinex: Type must be %q or %q, got %q", OrderTypeLimit, OrderTypeMarket, r.Type)
}

// checkAmount reports whether s can be sent as a price or an amount.
func checkAmount(name, s string) error {
	if !wire.IsPlainDecimal(s) || strings.Trim(s, "0.") == "" {
		return fmt.Errorf("ramzinex: %s must be a positive decimal number such as \"0.05\", got %.40q", name, s)
	}
	return nil
}

type orderBody struct {
	PairID int64       `json:"pair_id"`
	Amount json.Number `json:"amount"`
	Price  json.Number `json:"price,omitempty"`
	Side   string      `json:"type"`
}

type placedEnvelope struct {
	envelope[struct {
		OrderID int64 `json:"order_id"`
	}]
}

func (e *placedEnvelope) check() error {
	if err := e.envelope.check(); err != nil {
		return err
	}
	if e.Data.OrderID <= 0 {
		return errors.New("response has no order_id")
	}
	return nil
}

// PlaceOrder places an order and returns its ID. The request is sent once and
// never repeated.
//
// If the error matches [ErrOutcomeUnknown], the order may exist, and may even be
// filled already. The API has no client order ID, so placing it again can
// duplicate it. Instead, with a new context:
//
//   - If [OutcomeError] has an OrderID, call [Client.Order].
//   - Otherwise call [Client.Orders] for the market, without a state, and look
//     for the side, time and amount, on all pages back to the time before the
//     order. [Client.OpenOrders] is not enough: it leaves out an order that was
//     filled at once.
//   - Compare the balances with those from before.
//
// Finding nothing right after a timeout proves nothing: the order may still be on
// its way. After any other error, no order was placed.
//
// https://docs.ramzinex.ir/#operation/limitOrdersId and
// https://docs.ramzinex.ir/#operation/marketOrdersId
func (c *Client) PlaceOrder(ctx context.Context, order OrderRequest) (int64, error) {
	if err := order.check(); err != nil {
		return 0, err
	}
	r := request{
		method: http.MethodPost,
		path:   "/v1.0/exchange/users/me/orders/limit",
		body: orderBody{
			PairID: order.PairID,
			Amount: json.Number(order.Amount),
			Price:  json.Number(order.Price),
			Side:   order.Side,
		},
		private: true,
		write:   true,
	}
	if order.Type == OrderTypeMarket {
		r.path = "/v2.0/exchange/users/me/orders/market"
	}

	var out placedEnvelope
	if err := c.do(ctx, r, &out); err != nil {
		return 0, err
	}
	return out.Data.OrderID, nil
}

// CancelOrder cancels one open order. The request is sent once and never
// repeated. Canceling an order that is not open fails with Code "-3". If the error
// matches [ErrOutcomeUnknown], look at the state of the order with
// [Client.Order]; canceling it again is safe.
//
// https://docs.ramzinex.ir/#operation/cancelOrderId
func (c *Client) CancelOrder(ctx context.Context, orderID int64) error {
	if err := checkID("order", orderID); err != nil {
		return err
	}
	r := request{
		method:  http.MethodPost,
		path:    fmt.Sprintf("/v1.0/exchange/users/me/orders/%d/cancel", orderID),
		private: true,
		write:   true,
	}
	return c.do(ctx, r, new(ack))
}

// CancelAllOrders cancels every open order of the account in all markets,
// including those of margin trading and of trading bots. The request is sent
// once and never repeated.
//
// If the error matches [ErrOutcomeUnknown], some orders may have been canceled:
// check [Client.OpenOrders]. That includes a failure reported by the exchange, as
// the documentation does not say whether it can come halfway. Of the replies of
// the exchange, only HTTP 401, 403 and 429 mean that nothing was canceled.
//
// https://docs.ramzinex.ir/#operation/cancelAllOrdersId
func (c *Client) CancelAllOrders(ctx context.Context) error {
	r := request{method: http.MethodPost, path: "/v1.0/exchange/users/me/cancelAllOpenOrders", private: true, write: true, partial: true}
	return c.do(ctx, r, new(ack))
}

// Order is an order of the account. ID, PairID, Side, State, Amount and Filled are
// always set. Any other field is empty if the API sends null or something
// unexpected.
type Order struct {
	ID          int64
	PairID      int64
	Pair        string // Such as "tether/rial".
	Side        string // [SideBuy] or [SideSell].
	Type        string // [OrderTypeLimit], [OrderTypeMarket] or another name used by the exchange.
	State       int    // One of the OrderState constants.
	Price       string // Price of the order.
	Amount      string // In the base currency. The exchange may cut it to the currency's precision.
	QuoteAmount string // In the quote currency. "0" for some market orders.

	AveragePrice  string // About Price while nothing is filled.
	Filled        string // In the base currency.
	FilledPercent string
	TotalPayment  string // Paid so far, rounded: quote currency for a buy, base currency for a sell.
	NetReceived   string // Received so far, rounded, the other way round.
	Fee           string
	FeeCurrencyID int64

	// The stop fields are text as sent. The documentation shows only null.
	StopPrice      string
	LimitPrice     string
	StopLimitPrice string

	ReferenceID string
	CreatedAt   time.Time
}

type orderWire struct {
	ID     int64             `json:"id"`
	PairID int64             `json:"pair_id"`
	Pair   wire.Info[string] `json:"pair"`
	Side   string            `json:"type_en"`
	Type   wire.Info[Text]   `json:"type_v2_all_lang"`
	State  int               `json:"status_id"`

	// Amount also exists as text, but rounded: an order for 70.459818 has the
	// amount_nr 70.45 and the amount "70.46 usdt".
	Amount wire.Decimal `json:"amount_nr"`
	Filled wire.Decimal `json:"filled_nr"`

	// These exist as numbers too, but the documentation shows a total_payment_nr
	// of 200 for "2.00 usdt".
	TotalPayment wire.DisplayAmount `json:"total_payment"`
	NetReceived  wire.DisplayAmount `json:"net_received"`

	Price         wire.Info[wire.Decimal] `json:"order_price_nr"`
	QuoteAmount   wire.Info[wire.Decimal] `json:"amount_quote_nr"`
	AveragePrice  wire.Info[wire.Decimal] `json:"average_price_nr"`
	FilledPercent wire.Info[wire.Decimal] `json:"percent_num"`
	Fee           wire.Info[wire.Decimal] `json:"commission_nr"`
	FeeCurrencyID wire.Info[int64]        `json:"commission_currency_id"`

	StopPrice      wire.Info[wire.LooseText] `json:"stop_price"`
	LimitPrice     wire.Info[wire.LooseText] `json:"limit_price"`
	StopLimitPrice wire.Info[wire.LooseText] `json:"stop_limit_price"`
	ReferenceID    wire.Info[wire.LooseText] `json:"reference_id"`
	CreatedAt      wire.Info[wire.UnixTime]  `json:"created_at_ms"`
}

// check requires the fields without which an order cannot be acted on.
func (w orderWire) check() error {
	if w.ID == 0 || w.PairID == 0 || w.State == 0 {
		return errors.New("order has no id, pair_id or status_id")
	}
	if w.Side != SideBuy && w.Side != SideSell {
		return fmt.Errorf("order %d has the unknown side %q", w.ID, w.Side)
	}
	if err := wire.Present("amount_nr", string(w.Amount), "filled_nr", string(w.Filled)); err != nil {
		return fmt.Errorf("order %d: %w", w.ID, err)
	}
	return nil
}

func (w orderWire) order() Order {
	return Order{
		ID:             w.ID,
		PairID:         w.PairID,
		Pair:           w.Pair.Value,
		Side:           w.Side,
		Type:           strings.TrimSpace(w.Type.Value.En),
		State:          w.State,
		Price:          string(w.Price.Value),
		Amount:         string(w.Amount),
		QuoteAmount:    string(w.QuoteAmount.Value),
		AveragePrice:   string(w.AveragePrice.Value),
		Filled:         string(w.Filled),
		FilledPercent:  string(w.FilledPercent.Value),
		TotalPayment:   string(w.TotalPayment),
		NetReceived:    string(w.NetReceived),
		Fee:            string(w.Fee.Value),
		FeeCurrencyID:  w.FeeCurrencyID.Value,
		StopPrice:      string(w.StopPrice.Value),
		LimitPrice:     string(w.LimitPrice.Value),
		StopLimitPrice: string(w.StopLimitPrice.Value),
		ReferenceID:    string(w.ReferenceID.Value),
		CreatedAt:      w.CreatedAt.Value.Time,
	}
}

type orderEnvelope struct{ envelope[orderWire] }

func (e *orderEnvelope) check() error {
	if err := e.envelope.check(); err != nil {
		return err
	}
	return e.Data.check()
}

type ordersEnvelope struct {
	envelope[[]orderWire]
	Count *int64 `json:"count"`
}

func (e *ordersEnvelope) check() error {
	if err := e.envelope.check(); err != nil {
		return err
	}
	if e.Count == nil {
		return errors.New("response has no count")
	}
	for _, w := range *e.Data {
		if err := w.check(); err != nil {
			return err
		}
	}
	return nil
}

// Order returns one order.
//
// https://docs.ramzinex.ir/#operation/specialOrder2Id
func (c *Client) Order(ctx context.Context, orderID int64) (*Order, error) {
	if err := checkID("order", orderID); err != nil {
		return nil, err
	}
	var out orderEnvelope
	if err := c.do(ctx, privateRead(fmt.Sprintf("/v1.0/exchange/users/me/orders2/%d", orderID)), &out); err != nil {
		return nil, err
	}
	if out.Data.ID != orderID {
		return nil, fmt.Errorf("ramzinex: asked for order %d, got order %d", orderID, out.Data.ID)
	}
	order := out.Data.order()
	return &order, nil
}

// OrdersQuery filters [Client.Orders]. Zero fields are not sent.
type OrdersQuery struct {
	PairIDs []int64
	Side    string // [SideBuy] or [SideSell].
	State   int    // One of the OrderState constants.
	Offset  int
	Limit   int
}

// OrdersPage is one page of orders.
type OrdersPage struct {
	Orders []Order
	Total  int64 // Number of matching orders on all pages.
}

type ordersBody struct {
	PairIDs []int64 `json:"pairs,omitempty"`
	IsBuy   *bool   `json:"isBuy,omitempty"`
	State   int     `json:"states,omitempty"`
	Offset  int     `json:"offset,omitempty"`
	Limit   int     `json:"limit,omitempty"`
}

func (q OrdersQuery) matches(w orderWire) bool {
	return (len(q.PairIDs) == 0 || slices.Contains(q.PairIDs, w.PairID)) &&
		(q.Side == "" || q.Side == w.Side) && (q.State == 0 || q.State == w.State)
}

// Orders returns one page of the account's orders. An order that does not fit the
// query is an error: the documentation is not consistent about the name of the
// side filter, so the exchange could ignore it. Leave Side empty then.
//
// https://docs.ramzinex.ir/#operation/ordersId
func (c *Client) Orders(ctx context.Context, q OrdersQuery) (*OrdersPage, error) {
	for _, id := range q.PairIDs {
		if err := checkID("pair", id); err != nil {
			return nil, err
		}
	}
	if q.State < 0 || q.State > OrderStatePartiallyFilled {
		return nil, fmt.Errorf("ramzinex: unknown order state %d", q.State)
	}
	if q.Offset < 0 || q.Limit < 0 {
		return nil, errors.New("ramzinex: Offset and Limit must not be negative")
	}
	body := ordersBody{PairIDs: q.PairIDs, State: q.State, Offset: q.Offset, Limit: q.Limit}
	if q.Side != "" {
		if err := checkSide(q.Side); err != nil {
			return nil, err
		}
		isBuy := q.Side == SideBuy
		body.IsBuy = &isBuy
	}

	r := privateRead("/v1.0/exchange/users/me/orders3")
	r.method, r.body = http.MethodPost, body // A read, although it is a POST.
	var out ordersEnvelope
	if err := c.do(ctx, r, &out); err != nil {
		return nil, err
	}
	page := &OrdersPage{Orders: make([]Order, len(*out.Data)), Total: *out.Count}
	for i, w := range *out.Data {
		if !q.matches(w) {
			return nil, r.wrap(fmt.Errorf("the exchange ignored the filter: order %d is a %s of pair %d in state %d",
				w.ID, w.Side, w.PairID, w.State))
		}
		page.Orders[i] = w.order()
	}
	return page, nil
}

const (
	openOrdersPageSize = 100
	openOrdersAttempts = 4
)

var errListChanged = errors.New("the list of open orders changed while it was read")

// OpenOrders returns all orders in [OrderStateOpen], in the given markets or, if
// there are none, in all markets. Orders in [OrderStatePartiallyFilled] are a
// separate state: use [Client.Orders].
//
// It reads as many pages as needed, and starts over if an order opens or closes
// in between. If that keeps happening, it returns an error, not a list with gaps.
//
// https://docs.ramzinex.ir/#operation/ordersId
func (c *Client) OpenOrders(ctx context.Context, pairIDs ...int64) ([]Order, error) {
	var err error
	for range openOrdersAttempts {
		var orders []Order
		if orders, err = c.openOrders(ctx, pairIDs); !errors.Is(err, errListChanged) {
			return orders, err
		}
	}
	return nil, fmt.Errorf("ramzinex: %w, %d times", err, openOrdersAttempts)
}

// openOrders reads the pages once. Each page starts with the last order of the
// page before: if it is not there, the list has shifted and orders may be missing.
func (c *Client) openOrders(ctx context.Context, pairIDs []int64) ([]Order, error) {
	orders := []Order{}
	seen := map[int64]bool{}
	q := OrdersQuery{PairIDs: pairIDs, State: OrderStateOpen, Limit: openOrdersPageSize}
	var total int64
	for {
		page, err := c.Orders(ctx, q)
		if err != nil {
			return nil, err
		}
		next := page.Orders
		if len(orders) == 0 {
			total = page.Total
		} else {
			if page.Total != total || len(next) == 0 || next[0].ID != orders[len(orders)-1].ID {
				return nil, errListChanged
			}
			next = next[1:]
		}
		if int64(len(orders)+len(next)) > total || len(next) == 0 && int64(len(orders)) < total {
			return nil, errListChanged
		}
		for _, order := range next {
			if seen[order.ID] {
				return nil, errListChanged
			}
			seen[order.ID] = true
			orders = append(orders, order)
		}
		if int64(len(orders)) == total {
			return orders, nil
		}
		q.Offset = len(orders) - 1
	}
}
