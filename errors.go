package ramzinex

import (
	"encoding/json"
	"fmt"
	"strconv"

	t "github.com/darhelm/go-ramzinex/types"
)

type GoRamzinexError struct {
	Message string
	Err     error
}

func (e *GoRamzinexError) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("%s: %v", e.Message, e.Err)
	}
	return e.Message
}

func (e *GoRamzinexError) Unwrap() error { return e.Err }

type RequestError struct {
	GoRamzinexError
	Operation string
}

type APIError struct {
	GoRamzinexError

	Status int16 `json:"status"`

	Description struct {
		En string `json:"en"`
		Fa string `json:"fa"`
	} `json:"description"`

	Data       []interface{} `json:"data"`
	StatusCode int

	Fields map[string][]string
}

func parseErrorResponse(statusCode int, respBody []byte) *APIError {
	apiErr := &APIError{
		StatusCode: statusCode,
		Fields:     make(map[string][]string),
	}

	var base t.ErrorResponse
	_ = json.Unmarshal(respBody, &base)

	if base.Status != 0 {
		apiErr.Status = base.Status
		apiErr.Fields["status"] = []string{strconv.Itoa(int(base.Status))}
	}

	if base.Description.En != "" {
		apiErr.Fields["description.en"] = []string{base.Description.En}

		apiErr.Message = base.Description.En
		apiErr.GoRamzinexError.Message = base.Description.En
	}

	if base.Description.Fa != "" {
		apiErr.Fields["description.fa"] = []string{base.Description.Fa}
	}

	if base.Data != nil {
		items := make([]string, 0, len(base.Data))
		for _, item := range base.Data {
			items = append(items, fmt.Sprintf("%v", item))
		}
		apiErr.Fields["data"] = items
	}

	raw := map[string]any{}
	_ = json.Unmarshal(respBody, &raw)

	for k, v := range raw {

		if _, exists := apiErr.Fields[k]; exists {
			continue
		}

		switch val := v.(type) {
		case string:
			apiErr.Fields[k] = []string{val}

		case []any:
			strs := make([]string, 0, len(val))
			for _, x := range val {
				strs = append(strs, fmt.Sprintf("%v", x))
			}
			apiErr.Fields[k] = strs

		default:
			apiErr.Fields[k] = []string{fmt.Sprintf("%v", val)}
		}
	}

	if apiErr.Message == "" {
		apiErr.Message = fmt.Sprintf("Ramzinex API error (%d)", statusCode)
		apiErr.GoRamzinexError.Message = apiErr.Message
	}

	return apiErr
}
