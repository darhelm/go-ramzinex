package ramzinex

import "errors"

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
