package phiguard

import "errors"

// Code is a coarse category for errors shown to clients. A code says what
// happened at the boundary and nothing more.
type Code string

const (
	// ErrUnauthenticated means no or bad credentials.
	ErrUnauthenticated Code = "unauthenticated"
	// ErrForbidden means authenticated but not allowed.
	ErrForbidden Code = "forbidden"
	// ErrNotFound means the object does not exist or must not be revealed.
	ErrNotFound Code = "not_found"
	// ErrInvalid means the request was malformed or failed validation.
	ErrInvalid Code = "invalid"
	// ErrInternal means something failed inside the service.
	ErrInternal Code = "internal"
)

// ClientError is an error safe to return to a client: it holds only a Code
// and never the text of the error it came from.
type ClientError struct {
	Code Code
}

// Error returns the code itself, so no data can ride along.
func (e *ClientError) Error() string {
	if e == nil {
		return ""
	}
	return string(e.Code)
}

// ClientOf turns any error into a *ClientError holding only its code. If the
// error chain already carries a *ClientError, its code is kept, unless that
// code is empty, in which case it becomes ErrInternal; any other error
// becomes ErrInternal. The result never contains the wrapped error's text.
// ClientOf(nil) is nil.
func ClientOf(err error) *ClientError {
	if err == nil {
		return nil
	}
	var ce *ClientError
	if errors.As(err, &ce) && ce.Code != "" {
		return &ClientError{Code: ce.Code}
	}
	return &ClientError{Code: ErrInternal}
}
