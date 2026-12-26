package schedules

import "errors"

// ErrorKind classifies domain errors produced by the schedules manager so the
// daemon RPC layer can map them to transport status codes without coupling
// schedules to connectrpc.
type ErrorKind int

const (
	ErrorKindUnknown ErrorKind = iota
	ErrorKindInvalidArgument
	ErrorKindNotFound
	ErrorKindPermissionDenied
	ErrorKindFailedPrecondition
	ErrorKindAborted
	ErrorKindResourceExhausted
	ErrorKindUnavailable
)

// DomainError wraps a schedules domain error with a transport-agnostic kind.
type DomainError struct {
	Kind ErrorKind
	Err  error
}

func (e *DomainError) Error() string {
	if e == nil || e.Err == nil {
		return ""
	}
	return e.Err.Error()
}

func (e *DomainError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

func domainError(kind ErrorKind, err error) error {
	if err == nil {
		return nil
	}
	return &DomainError{Kind: kind, Err: err}
}

// ErrorKindOf returns the ErrorKind associated with err, or ErrorKindUnknown.
func ErrorKindOf(err error) ErrorKind {
	var de *DomainError
	if errors.As(err, &de) {
		return de.Kind
	}
	return ErrorKindUnknown
}
