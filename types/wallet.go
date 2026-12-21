package types

type BaseBalanceStatus struct {
	Status int64   `json:"status"`
	Data   float64 `json:"data"`
}

type BaseWallet struct {
	CurrencyId int64   `json:"currency_id"`
	TotalNr    float64 `json:"total_nr"`
	InOrderNr  float64 `json:"in_order_nr"`
}

// Wallet represents a single wallet entry for a specific asset in the
// user's Tabdeal account. Each entry reports the available balance
// ("free") as well as the blocked balance ("freeze"), which includes
// amounts locked by open orders or pending operations.
//
// All balance values are returned as strings to preserve precision.
type Wallet struct {
	Status int64        `json:"status"`
	Data   []BaseWallet `json:"data"`
}
