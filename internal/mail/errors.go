package mail

import "errors"

type publicError struct {
	message string
	cause   error
}

func (e publicError) Error() string {
	if e.cause == nil {
		return e.message
	}
	return e.message + ": " + e.cause.Error()
}

func (e publicError) Unwrap() error { return e.cause }

func safe(message string) error { return publicError{message: message} }

// PublicError exposes only locally authored diagnostics to MCP clients.
func PublicError(err error) string {
	var public publicError
	if errors.As(err, &public) {
		return public.Error()
	}
	return "mail operation failed"
}
