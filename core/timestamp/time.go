// Package timestamp checks that a protocol timestamp survives RFC 3339
// encoding.
package timestamp

import (
	"errors"
	"time"
)

// Validate accepts a time that JSON preserves. It also accepts the zero time,
// which an optional field leaves out through omitzero.
func Validate(value time.Time) error {
	if value.IsZero() {
		return nil
	}
	if _, err := value.MarshalJSON(); err != nil {
		return err
	}
	// RFC 3339 records offsets in minutes; Go silently truncates offset seconds.
	_, offset := value.Zone()
	if offset%int(time.Minute/time.Second) != 0 {
		return errors.New("timestamp zone offset must use whole minutes for lossless RFC 3339 encoding")
	}
	return nil
}
