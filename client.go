package ramzinex

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	t "github.com/darhelm/go-ramzinex/types"
	u "github.com/darhelm/go-ramzinex/utils"
)

// Constants defining the API base URL and version.
const (
	// BaseUrl is the root URL for the Ramzinex Market API.
	BaseUrl = "https://api.ramzinex.com/exchange/api/"
)

// ClientOptions represents the configuration options for creating a new API client.
// These options allow customization of the HTTP client, authentication tokens
type ClientOptions struct {
	// HttpClient is the custom HTTP client to be used for API requests.
	// If nil, the default HTTP client is used.
	HttpClient *http.Client

	// Timeout specifies the request timeout duration for the HTTP client.
	Timeout time.Duration

	// BaseUrl is the base URL of the API. Defaults to the constant BaseUrl
	// if not provided.
	BaseUrl string

	// ApiKey is the token used for authenticated API requests.
	ApiKey string

	// PrivateToken is the token used for authenticated API requests.
	PrivateToken string
}

// Client represents the API client for interacting with the Ramzinex Market API.
// It manages authentication, base URL, and API requests.
type Client struct {
	// HttpClient is the HTTP client used for API requests.
	// Defaults to the Go standard library's http.DefaultClient.
	HttpClient *http.Client

	// BaseUrl is the base URL of the API used by this client.
	// Defaults to the constant BaseUrl.
	BaseUrl string

	// ApiKey is the API key for authentication.
	ApiKey string

	// PrivateToken is the API Secret for authentication.
	PrivateToken string

	// Authentication2 is the API Secret for authentication.
	Authentication2 string
}

// NewClient initializes a new Ramzinex API client using the provided configuration
// options. It sets up the HTTP client, assigns API credentials, and applies any
// optional overrides such as custom base URLs or timeouts.
//
// Parameters:
//   - opts: ClientOptions with the following fields:
//   - HttpClient: optional custom HTTP client. If nil, a new http.Client
//     is created using opts.Timeout.
//   - Timeout: request timeout used when creating a default HttpClient.
//   - BaseUrl: optional override for the API base URL. Defaults to BaseUrl
//     ("https://api1.Ramzinex.org") if empty.
//   - ApiKey: API key used for authenticated endpoints.
//   - ApiSecret: API secret used for request signing.
//
// Returns:
//   - A pointer to an initialized Client.
//   - Never returns an error, because no network operations or authentication
//     are performed inside NewClient.
//
// Behavior:
//   - If opts.BaseUrl is provided, it overrides the default BaseUrl.
//   - If opts.HttpClient is nil, a new http.Client is constructed using
//     opts.Timeout.
//   - ApiKey and ApiSecret are stored on the client for use in authenticated
//     requests.
//   - No authentication request is performed.
//   - No token refresh logic is invoked.
//
// Example:
//
//	opts := ClientOptions{
//	    ApiKey:    "your-api-key",
//	    ApiSecret: "your-secret",
//	    Timeout:   5 * time.Second,
//	}
//
//	client, err := NewClient(opts)
//	if err != nil {
//	    panic(err)
//	}
//
//	// The client is now ready to call API methods:
//	info, _ := client.GetMarketInformation()
func NewClient(opts ClientOptions) (*Client, error) {
	client := &Client{
		BaseUrl: BaseUrl,
	}

	if opts.BaseUrl != "" {
		client.BaseUrl = opts.BaseUrl
	}

	if opts.ApiKey != "" {
		client.ApiKey = opts.ApiKey
	}

	if opts.PrivateToken != "" {
		client.PrivateToken = opts.PrivateToken
	}

	if opts.HttpClient != nil {
		client.HttpClient = opts.HttpClient
	} else {
		client.HttpClient = &http.Client{
			Timeout: opts.Timeout,
		}
	}

	return client, nil
}

// assertAuth validates that the client is currently authenticated by checking
// whether an ApiKey is available.
//
// Parameters:
//   - client: A pointer to the Client instance.
//
// Returns:
//   - nil if the client contains a non-empty ApiKey.
//   - A *GoRamzinexError if ApiKey is empty.
//
// Behavior:
//   - This function does not perform any network I/O.
//   - It is used internally before making authenticated requests.
//
// Errors:
//   - "api key is empty" when ApiKey is missing.
//   - "api secret is empty" when ApiSecret is missing.
//
// Example:
//
//	if err := assertAuth(client); err != nil {
//	    return err
//	}
func assertAuth(client *Client) error {
	if client.ApiKey == "" {
		return &GoRamzinexError{
			Message: "api key is empty",
			Err:     nil,
		}
	}

	if client.Authentication2 == "" {
		return &GoRamzinexError{
			Message: "authentication2 is empty",
			Err:     nil,
		}
	}

	return nil
}

func (c *Client) Authenticate() (*t.ApiKeyInfoResponse, error) {
	if c.ApiKey == "" || c.PrivateToken == "" {
		return nil, &GoRamzinexError{
			Message: "API key and/or secret key are empty",
			Err:     nil,
		}
	}

	reqBody := map[string]string{
		"api_key": c.ApiKey,
		"secret":  c.PrivateToken,
	}

	var authResponse t.ApiKeyInfoResponse
	err := c.ApiRequest("POST", "/usr/authenticate/", "v1.0", false, reqBody, &authResponse)

	if err != nil {
		// Check for specific API errors here
		var apiErr *APIError
		if errors.As(err, &apiErr) {
			switch apiErr.StatusCode {
			case 401:
				return nil, err
			case 429:
				return nil, err
			default:
				return nil, err
			}
		}
		return nil, err
	}

	// Update the client's tokens with the newly received ones
	c.Authentication2 = authResponse.Data.Token

	return &authResponse, nil
}

// createApiURI constructs a fully qualified Ramzinex API URL using the client's
// base URL, an optional version prefix, and the raw endpoint path.
//
// Parameters:
//   - endpoint: The API endpoint (MUST begin with a leading slash), for example:
//     "/market/orders/add"
//     "/options"
//     "/orderbook/BTCUSDT/"
//   - version: Optional API version string such as "v2" or "v3".
//     If empty, no version segment is inserted.
//
// Returns:
//   - A fully qualified URL as:
//   - Without version:  {BaseUrl}{endpoint}
//   - With version:     {BaseUrl}/{version}{endpoint}
//
// Behavior:
//   - BaseUrl must NOT have a trailing slash (e.g. "https://apiv2.Ramzinex.ir").
//   - Endpoint MUST begin with "/", and is appended as-is.
//   - Version MUST NOT begin with "/", the function prepends one automatically.
//
// Examples:
//
//	c.BaseUrl = "https://apiv2.Ramzinex.ir"
//
//	createApiURI("/market/stats", "")
//	→ "https://apiv2.Ramzinex.ir/market/stats"
//
//	createApiURI("/options", "v2")
//	→ "https://apiv2.Ramzinex.ir/v2/options"
//
//	createApiURI("/orderbook/BTCUSDT", "v3")
//	→ "https://apiv2.Ramzinex.ir/v3/orderbook/BTCUSDT"
func (c *Client) createApiURI(endpoint string, version string) string {
	return fmt.Sprintf("%s%s%s", c.BaseUrl, version, endpoint)
}

// Request sends an HTTP request to a full Ramzinex URL and handles:
//   - optional authentication
//   - automatic TOTP header placement
//   - request serialization (JSON or query params)
//   - response deserialization
//   - structured API error handling
//
// Parameters:
//   - method: "GET" or "POST".
//   - url: Fully constructed URL (already includes version when needed).
//   - auth: Whether the request requires an Authorization header.
//   - otpRequired: Whether X-TOTP should be sent for this specific request.
//   - body: For GET, serialized into URL params; for POST, JSON-encoded.
//   - result: Optional pointer to the output struct into which JSON is unmarshaled.
//
// Returns:
//   - nil on success.
//   - *RequestError on network/encoding issues.
//   - *APIError when Ramzinex returns status != 2xx.
//
// Behavior:
//   - GET: struct → ?a=b&c=d via StructToURLParams.
//   - POST: struct → JSON in request body.
//   - If auth=true:
//   - handleAutoRefresh() is executed when AutoRefresh is enabled.
//   - assertAuth() ensures ApiKey is set.
//   - User-Agent and Authorization headers are required.
//   - X-TOTP header is added when otpRequired=true.
//   - On error HTTP status, parseErrorResponse() maps Ramzinex JSON error objects
//     into APIError (fields: status, code, message, detail).
//
// Dependencies:
//   - StructToURLParams
//   - assertAuth()
//   - handleAutoRefresh()
//   - parseErrorResponse()
//
// Errors:
//   - "failed to marshal request body"
//   - "failed to convert struct to URL params"
//   - "failed to send request"
//   - "failed to unmarshal response"
//   - APIError (status, code, message, detail)
//
// Example:
//
//	var res t.OrderStatus
//	err := client.Request("POST", url, true, true, params, &res)
//	if err != nil {
//	    return err
//	}
func (c *Client) Request(method string, url string, auth bool, body interface{}, result interface{}) error {
	var reqBody []byte
	var err error

	if method == "GET" {
		if body != nil {
			urlParams, err := u.StructToURLParams(body)
			if err != nil {
				return &RequestError{
					GoRamzinexError: GoRamzinexError{
						Message: "failed to convert struct to URL params",
						Err:     err,
					},
					Operation: "preparing request parameters",
				}
			}
			url += "?" + urlParams
		}
	}

	if method == "POST" {
		if body != nil {
			reqBody, err = json.Marshal(body)
			if err != nil {
				return &RequestError{
					GoRamzinexError: GoRamzinexError{
						Message: "failed to marshal request body",
						Err:     err,
					},
					Operation: "preparing request body",
				}
			}
		}
	}

	req, err := http.NewRequest(method, url, bytes.NewBuffer(reqBody))
	if err != nil {
		return &RequestError{
			GoRamzinexError: GoRamzinexError{
				Message: "failed to create request",
				Err:     err,
			},
			Operation: "creating request",
		}
	}

	req.Header.Set("Content-Type", "application/json")

	if auth {
		if err := assertAuth(c); err != nil {
			return &GoRamzinexError{
				Message: "authentication validation failed",
				Err:     err,
			}
		}

		req.Header.Set("x-api-key", "Bearer "+c.ApiKey)
		req.Header.Set("Authorization2", "Bearer "+c.Authentication2)
	}

	resp, err := c.HttpClient.Do(req)
	if err != nil {
		return &RequestError{
			GoRamzinexError: GoRamzinexError{
				Message: "failed to send request",
				Err:     err,
			},
			Operation: "sending request",
		}
	}
	defer func(Body io.ReadCloser) {
		_ = Body.Close()
	}(resp.Body)

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return &RequestError{
			GoRamzinexError: GoRamzinexError{
				Message: "failed to read response body",
				Err:     err,
			},
			Operation: "reading response",
		}
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return parseErrorResponse(resp.StatusCode, respBody)
	}

	if result != nil {
		if err = json.Unmarshal(respBody, result); err != nil {
			return &RequestError{
				GoRamzinexError: GoRamzinexError{
					Message: "failed to unmarshal response",
					Err:     err,
				},
				Operation: "parsing response",
			}
		}
	}

	return nil
}

// ApiRequest is a convenience wrapper that builds a Ramzinex API URL using
// createApiURI() and delegates the actual HTTP call to Request().
//
// Parameters:
//   - method: HTTP method ("GET", "POST").
//   - endpoint: The endpoint path, such as "/market/orders/add".
//   - version: Ramzinex version string ("v2", "v3"). May be empty.
//   - auth: Whether this call requires Authorization: Token <key>.
//   - otpRequired: Whether this endpoint requires X-TOTP.
//   - body: Struct for GET params or POST JSON body.
//   - result: Destination struct for response JSON.
//
// Returns:
//   - nil on success.
//   - See Request() for structured errors.
//
// Behavior:
//   - Constructs URL = BaseUrl + "/api/{version}/{endpoint}".
//   - Passes all fields to Request() unchanged.
//
// Example:
//
//	var stats t.Tickers
//	err := client.ApiRequest("GET", "/market/stats", "", false, false, params, &stats)
func (c *Client) ApiRequest(method, endpoint string, version string, auth bool, body interface{}, result interface{}) error {
	url := c.createApiURI(endpoint, version)
	return c.Request(method, url, auth, body, result)
}

// GetMarketsInformation retrieves full market metadata from Ramzinex,
// including symbol configurations, precision rules, filters, and
// trading permissions.
//
// Endpoint:
//
//	GET /r/api/v1/exchangeInfo
//
// Returns:
//   - []*t.MarketInformation: list of market definitions provided by Ramzinex.
//   - error on network or API failure.
//
// Behavior:
//   - No authentication required.
//   - Returns exchange-wide configuration for all markets.
//
// Example:
//
//	info, err := client.GetMarketInformation()
//	if err != nil { panic(err) }
//	fmt.Println(info[0].Symbol)
func (c *Client) GetMarketsInformation() (*t.AllPairsResponse, error) {
	var marketInfo *t.AllPairsResponse
	err := c.ApiRequest("GET", "/exchange/pairs", "v2.0", false, nil, &marketInfo)
	if err != nil {
		return nil, err
	}
	return marketInfo, nil
}

func (c *Client) GetMarketInformation(pairId int64) (*t.SinglePairData, error) {
	var marketInfo *t.SinglePairData
	err := c.ApiRequest("GET", fmt.Sprintf("/exchange/pairs/%d", pairId), "v2.0", false, nil, &marketInfo)
	if err != nil {
		return nil, err
	}
	return marketInfo, nil
}

// GetOrderBook returns the current depth (order book) for a specific market.
//
// Endpoint:
//
//	GET /r/api/v1/depth?symbol=SYMBOL
//
// Params:
//   - params.Symbol: market symbol (BTCUSDT, BTCIRT, etc.)
//
// Returns:
//   - *t.OrderBook including raw bids and asks.
//   - error on failure.
//
// Behavior:
//   - No authentication required.
//   - Depth is returned in aggregated form: [][]string.
//
// Example:
//
//	book, _ := client.GetOrderBook(t.GetOrderBookParams{Symbol: "BTCUSDT"})
//	fmt.Println(book.Bids[0])
func (c *Client) GetOrderBook(pairId int64) (*t.OrderBookResponse, error) {
	if pairId == 0 {
		return nil, &GoRamzinexError{
			Message: "pairId is required for getting order book",
			Err:     nil,
		}
	}

	var orderBook *t.OrderBookResponse
	err := c.ApiRequest("GET", fmt.Sprintf("/exchange/orderbooks/%d/buys_sells", pairId), "v1.0", false, nil, &orderBook)
	if err != nil {
		return nil, err
	}
	return orderBook, nil
}

func (c *Client) GetOrderBooks() (*t.AllOrderBooksResponse, error) {
	var orderBooks *t.AllOrderBooksResponse
	err := c.ApiRequest("GET", "/exchange/orderbooks/buys_sells", "v1.0", false, nil, &orderBooks)
	if err != nil {
		return nil, err
	}
	return orderBooks, nil
}

func (c *Client) GetTickers() (*t.TickersResponse, error) {
	var tickers *t.TickersResponse
	err := c.ApiRequest("GET", "/exchange/chart/statistics-24", "v1.0", false, nil, &tickers)
	if err != nil {
		return nil, err
	}
	return tickers, nil
}

func (c *Client) GetTopAskOrBid(pairId int64, side string) (float64, error) {
	if pairId == 0 {
		return 0, &GoRamzinexError{
			Message: "pairId is required for getting order book top price",
			Err:     nil,
		}
	}

	if side == "" {
		return 0, &GoRamzinexError{
			Message: "pairId is required for getting order book top price",
			Err:     nil,
		}
	}

	type topPrice struct {
		Data   float64 `json:"data"`
		Status int64   `json:"status"`
	}

	var topMarketPrice *topPrice
	err := c.ApiRequest("GET", fmt.Sprintf("/exchange/orderbooks/%d/market_%s_price", pairId, side), "v1.0", false, nil, &topMarketPrice)
	if err != nil {
		return 0, err
	}
	return topMarketPrice.Data, nil
}

// GetRecentTrades retrieves most recent trades for a market.
//
// Endpoint:
//
//	GET /r/api/v1/trades?symbol=SYMBOL&limit=...
//
// Params:
//   - Symbol (required)
//   - Limit (optional)
//
// Returns:
//   - []*t.Trade sorted newest → oldest.
//   - error on API or network failure.
//
// Behavior:
//   - No authentication required.
//
// Example:
//
//	trades, _ := client.GetRecentTrades(t.GetRecentTradesParams{Symbol: "BTCUSDT"})
//	fmt.Println(trades[0].Price)
func (c *Client) GetRecentTrades(pairId int64) (*t.Trade, error) {
	if pairId == 0 {
		return nil, &GoRamzinexError{
			Message: "pairId is required for getting recent trades",
			Err:     nil,
		}
	}

	var trades *t.Trade
	err := c.ApiRequest("GET", fmt.Sprintf("/exchange/orderbooks/%d/trades", pairId), "v1.0", false, nil, &trades)
	if err != nil {
		return nil, err
	}
	return trades, nil
}

func (c *Client) GetAvailableBalanceForCurrency(currencyId int64) (*t.BaseBalanceStatus, error) {
	if currencyId == 0 {
		return nil, &GoRamzinexError{
			Message: "currencyId is required for getting available balance",
			Err:     nil,
		}
	}

	var balance *t.BaseBalanceStatus
	err := c.ApiRequest("GET", fmt.Sprintf("/exchange/users/me/funds/available/currency/%d/", currencyId), "v1.0", true, nil, &balance)
	if err != nil {
		return nil, err
	}
	return balance, nil
}

func (c *Client) GetTotalBalanceForCurrency(currencyId int64) (*t.BaseBalanceStatus, error) {
	if currencyId == 0 {
		return nil, &GoRamzinexError{
			Message: "currencyId is required for getting total balance",
			Err:     nil,
		}
	}

	var balance *t.BaseBalanceStatus
	err := c.ApiRequest("GET", fmt.Sprintf("/exchange/users/me/funds/total/currency/%d/", currencyId), "v1.0", true, nil, &balance)
	if err != nil {
		return nil, err
	}
	return balance, nil
}

func (c *Client) GetFrozenBalanceForCurrency(currencyId int64) (*t.BaseBalanceStatus, error) {
	if currencyId == 0 {
		return nil, &GoRamzinexError{
			Message: "currencyId is required for getting frozen balances",
			Err:     nil,
		}
	}

	var balance *t.BaseBalanceStatus
	err := c.ApiRequest("GET", fmt.Sprintf("/exchange/users/me/funds/total/currency/%d/", currencyId), "v1.0", true, nil, &balance)
	if err != nil {
		return nil, err
	}
	return balance, nil
}

// GetWallets retrieves funding wallet balances for the authenticated user.
//
// Endpoint:
//
//	GET /api/v1/get-funding-asset?asset=...
//
// Params:
//   - Asset (optional): filter by a specific asset.
//
// Authentication:
//   - Required. Uses X-MBX-APIKEY header.
//
// Returns:
//   - []*t.Wallet containing asset, free, and freeze amounts.
//   - error if authentication is missing or API responds with error.
//
// Example:
//
//	balances, _ := client.GetWallets(t.GetWalletParams{Asset: "USDT"})
//	fmt.Println(balances[0].Free)
func (c *Client) GetWallets() (*t.Wallet, error) {
	var wallets *t.Wallet
	err := c.ApiRequest("GET", "/exchange/users/me/funds/summaryDesktop", "v1.0", true, nil, &wallets)
	if err != nil {
		return nil, err
	}
	return wallets, nil
}

// CreateOrder submits a new spot order to Ramzinex.
//
// Endpoint:
//
//	POST /api/v1/order
//
// Params (t.CreateOrderParams):
//   - Side ("BUY"/"SELL")
//   - Type ("LIMIT", "MARKET")
//   - Quantity (required)
//   - Price (for limit orders)
//   - StopPrice (for stop orders)
//   - Symbol/RamzinexSymbol (from BaseSymbolParams)
//
// Authentication:
//   - Required. Signs parameters using API secret.
//
// Returns:
//   - *t.CreateOrderResponse with full order details and fills.
//   - error on failure.
//
// Example:
//
//	resp, _ := client.CreateOrder(t.CreateOrderParams{
//	    Symbol: "BTCUSDT",
//	    Side: "BUY",
//	    Type: "LIMIT",
//	    Quantity: 0.01,
//	    Price: 950000000,
//	})
func (c *Client) CreateLimitOrder(params t.CreateOrderParams) (*t.CreateOrderResponse, error) {
	var createOrderResponse *t.CreateOrderResponse
	err := c.ApiRequest("POST", "/exchange/users/me/orders/limit", "v1.0", true, params, &createOrderResponse)
	if err != nil {
		return nil, err
	}
	return createOrderResponse, nil
}

func (c *Client) CreateMarketOrder(params t.CreateOrderParams) (*t.CreateOrderResponse, error) {
	var createOrderResponse *t.CreateOrderResponse
	err := c.ApiRequest("POST", "/exchange/users/me/orders/market", "v2.0", true, params, &createOrderResponse)
	if err != nil {
		return nil, err
	}
	return createOrderResponse, nil
}

// CancelOrder cancels a single active order.
//
// Endpoint:
//
//	DELETE /api/v1/order?symbol=...&orderId=...
//
// Params:
//   - Symbol
//   - OrderId OR OrigClientOrderId
//
// Authentication:
//   - Required. Signed request.
//
// Returns:
//   - *t.CancelOrderResponse containing BaseOrderResponse
//   - error on API or network failure.
//
// Example:
//
//	client.CancelOrder(t.CancelOrderParams{
//	    Symbol: "BTCUSDT",
//	    OrderId: 1234567,
//	})
func (c *Client) CancelOrder(orderId int64) (*t.CancelOrderResponse, error) {
	var cancelOrderStatus *t.CancelOrderResponse
	err := c.ApiRequest("POST", fmt.Sprintf("/exchange/users/me/orders/%d/cancel", orderId), "v1.0", true, nil, &cancelOrderStatus)
	if err != nil {
		return nil, err
	}
	return cancelOrderStatus, nil
}

// CancelOrderBulk cancels all open orders for a symbol.
//
// Endpoint:
//
//	DELETE /api/v1/openOrders?symbol=...
//
// Params:
//   - Symbol (from BaseSymbolParams)
//
// Authentication:
//   - Required.
//
// Returns:
//   - []*t.CancelOrderResponse for all canceled orders.
//   - error on API or network failure.
//
// Example:
//
//	resp, _ := client.CancelOrderBulk(t.CancelOrderBulkParams{
//	    Symbol: "BTCUSDT",
//	})
func (c *Client) CancelAllOpenOrders() (*t.CancelOrderResponse, error) {
	var cancelAllOpenOrdersResponse *t.CancelOrderResponse
	err := c.ApiRequest("POST", "/exchange/users/me/cancelAllOpenOrders", "v1.0", true, nil, &cancelAllOpenOrdersResponse)
	if err != nil {
		return nil, err
	}
	return cancelAllOpenOrdersResponse, nil
}

// GetOrdersHistory retrieves historical orders for the authenticated user.
//
// Endpoint:
//
//	GET /api/v1/allOrders?symbol=...&startTime=...&endTime=...&limit=...
//
// Params:
//   - Symbol
//   - StartTime / EndTime (optional)
//   - Limit (optional)
//
// Authentication:
//   - Required.
//
// Returns:
//   - []*t.BaseOrderResponse
//   - error
//
// Example:
//
//	history, _ := client.GetOrdersHistory(t.GetUserOrdersHistoryParams{
//	    Symbol: "BTCUSDT",
//	    Limit: 50,
//	})
func (c *Client) GetOrdersHistory(params t.GetOrderStatusParams) (*t.OrderHistoryResponse, error) {
	var orders *t.OrderHistoryResponse
	err := c.ApiRequest("GET", "/exchange/users/me/orders3", "v1.0", true, params, &orders)
	if err != nil {
		return nil, err
	}
	return orders, nil
}

// GetOpenOrders retrieves all currently-open orders for a market.
//
// Endpoint:
//
//	GET /api/v1/openOrders?symbol=...
//
// Params:
//   - Symbol (from BaseSymbolParams)
//
// Authentication:
//   - Required.
//
// Returns:
//   - []*t.BaseOrderResponse
//
// Example:
//
//	open, _ := client.GetOpenOrders(t.GetOpenOrdersParams{Symbol: "BTCUSDT"})
func (c *Client) GetOpenOrders(params t.GetOrderStatusParams) (*t.OrderHistoryResponse, error) {
	var orders *t.OrderHistoryResponse
	params.States = 1
	err := c.ApiRequest("GET", "/exchange/users/me/orders3", "v1.0", true, params, &orders)
	if err != nil {
		return nil, err
	}
	return orders, nil
}

// GetOrderStatus retrieves the full status of a specific order.
//
// Endpoint:
//
//	GET /api/v1/order?symbol=...&orderId=... OR &origClientOrderId=...
//
// Params:
//   - OrderId or OrigClientOrderId
//
// Authentication:
//   - Required.
//
// Returns:
//   - *t.OrderStatusResponse
//
// Example:
//
//	st, _ := client.GetOrderStatus(t.GetOrderStatusParams{OrderId: 1234})
func (c *Client) GetOrderStatus(orderId int64) (*t.OrderStatusResponse, error) {
	var orders *t.OrderStatusResponse
	err := c.ApiRequest("GET", fmt.Sprintf("/exchange/users/me/orders2/%d", orderId), "v1.0", true, nil, &orders)
	if err != nil {
		return nil, err
	}
	return orders, nil
}

// GetUserTrades returns the authenticated user's trade history for a symbol.
//
// Endpoint:
//
//	GET /api/v1/myTrades?symbol=...&fromId=...
//
// Params:
//   - Symbol
//   - FromId (pagination, optional)
//
// Authentication:
//   - Required.
//
// Returns:
//   - []*t.UserTradeResponse
//   - error
//
// Example:
//
//	trades, _ := client.GetUserTrades(t.GetUserTradesParams{
//	    Symbol: "BTCUSDT",
//	})
func (c *Client) GetUserTrades(params t.GetOrderStatusParams) (*t.OrderHistoryResponse, error) {
	var trades *t.OrderHistoryResponse
	params.States = 3
	err := c.ApiRequest("GET", "/exchange/users/me/orders3", "v1.0", true, params, &trades)
	if err != nil {
		return nil, err
	}
	return trades, nil
}
