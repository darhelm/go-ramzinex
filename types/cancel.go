package types

type CancelOrderResponse struct {
	Status int16 `json:"code"`

	// Description provides a human-readable description of the problem.
	Description string `json:"description"`

	// Detail may contain additional explanation or field-specific validation errors.
	Data []interface{} `json:"data"`
}
