package wire

import "errors"

var (
	ErrBadLength = errors.New("wire: bad frame length")
	ErrTooLarge = errors.New("wire: frame too large")
)
