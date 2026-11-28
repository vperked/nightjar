package record

import "errors"

var ErrUnavailable = errors.New("database unavailable")

type UpdateTarget struct {
	ID          string
	Spec, State []byte
}
