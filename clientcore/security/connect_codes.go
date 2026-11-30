package security

import "github.com/Lewin671/remote-agent/shared/devicesec"

const (
	ConnectCodeCanceled           = devicesec.ConnectCodeCanceled
	ConnectCodeUnknown            = devicesec.ConnectCodeUnknown
	ConnectCodeInvalidArgument    = devicesec.ConnectCodeInvalidArgument
	ConnectCodeDeadlineExceeded   = devicesec.ConnectCodeDeadlineExceeded
	ConnectCodeNotFound           = devicesec.ConnectCodeNotFound
	ConnectCodeAlreadyExists      = devicesec.ConnectCodeAlreadyExists
	ConnectCodePermissionDenied   = devicesec.ConnectCodePermissionDenied
	ConnectCodeResourceExhausted  = devicesec.ConnectCodeResourceExhausted
	ConnectCodeFailedPrecondition = devicesec.ConnectCodeFailedPrecondition
	ConnectCodeAborted            = devicesec.ConnectCodeAborted
	ConnectCodeOutOfRange         = devicesec.ConnectCodeOutOfRange
	ConnectCodeUnimplemented      = devicesec.ConnectCodeUnimplemented
	ConnectCodeInternal           = devicesec.ConnectCodeInternal
	ConnectCodeUnavailable        = devicesec.ConnectCodeUnavailable
	ConnectCodeDataLoss           = devicesec.ConnectCodeDataLoss
	ConnectCodeUnauthenticated    = devicesec.ConnectCodeUnauthenticated

	connectCodeCanceled           = ConnectCodeCanceled
	connectCodeUnknown            = ConnectCodeUnknown
	connectCodeInvalidArgument    = ConnectCodeInvalidArgument
	connectCodeDeadlineExceeded   = ConnectCodeDeadlineExceeded
	connectCodeNotFound           = ConnectCodeNotFound
	connectCodeAlreadyExists      = ConnectCodeAlreadyExists
	connectCodePermissionDenied   = ConnectCodePermissionDenied
	connectCodeResourceExhausted  = ConnectCodeResourceExhausted
	connectCodeFailedPrecondition = ConnectCodeFailedPrecondition
	connectCodeAborted            = ConnectCodeAborted
	connectCodeUnavailable        = ConnectCodeUnavailable
	connectCodeUnauthenticated    = ConnectCodeUnauthenticated
)

// ConnectCodeName maps a numeric ConnectRPC status code to its canonical snake_case name.
func ConnectCodeName(code int32) string {
	return devicesec.ConnectCodeName(code)
}
