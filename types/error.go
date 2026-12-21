package types

// ErrorResponse represents the standard error payload returned by
// Tabdeal's REST API. as referenced by https://docs.tabdeal.org/#fdf8f43585
//
// When a request fails, Tabdeal typically includes:
//   - code: a short machine-readable identifier describing the error type
//   - msg: a human-readable explanation of the error
//   - detail: optional additional context, validation messages,
//     or endpoint-specific information
//
// Not all endpoints include the same fields, so the structure is designed
// to be flexible while still capturing the core error information.
type ErrorResponse struct {
	// Status is an optional short identifier describing the error category.
	Status int16 `json:"code"`

	// Description provides a human-readable description of the problem.
	Description struct {
		En string `json:"en"`
		Fa string `json:"fa"`
	} `json:"description"`

	// Detail may contain additional explanation or field-specific validation errors.
	Data []interface{} `json:"data"`
}
