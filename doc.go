// Package ramzinex is an unofficial client for the spot API of the Ramzinex
// cryptocurrency exchange.
//
// Create a [Client] with [NewClient]. Market data needs no credentials;
// balances and orders need an API key and its secret.
//
// Markets and currencies are identified by numeric IDs, listed by
// [Client.Markets] and [Client.Currencies]. Prices and amounts are decimal
// strings with the value the exchange sent. Prices in markets quoted in rial
// are in rial, not toman. Times are in UTC.
//
// A response without its essential fields is an error, never a zero value.
// Failures reported by the exchange are of type [APIError]. An error of an order
// or a cancellation that matches [ErrOutcomeUnknown] may have taken effect: see
// [Client.PlaceOrder].
//
// Live updates over a WebSocket are in the package
// [github.com/darhelm/go-ramzinex/stream].
package ramzinex
