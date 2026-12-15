package engine

import "fmt"

// APIError is a failure reported back to the UI with a stable code the UI
// can switch on. Message is human readable.
type APIError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *APIError) Error() string { return e.Message }

func invalidf(format string, args ...any) *APIError {
	return &APIError{Code: "invalid", Message: fmt.Sprintf(format, args...)}
}

func notFoundf(format string, args ...any) *APIError {
	return &APIError{Code: "not_found", Message: fmt.Sprintf(format, args...)}
}
