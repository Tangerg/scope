// Package wirejson owns strict replacement of validated Core wire values.
package wirejson

import (
	jsonv2 "encoding/json/v2"
	"fmt"
)

// Decode replaces dst only after the full wire value passes admission. T is
// the wire type, so decoding it bypasses the domain value's own JSON method.
func Decode[T any](data []byte, dst *T, invalid error, name string, validate func(*T) error) error {
	if dst == nil {
		return fmt.Errorf("%w: %s receiver is nil", invalid, name)
	}
	var candidate T
	if err := jsonv2.Unmarshal(data, &candidate, jsonv2.RejectUnknownMembers(true)); err != nil {
		return fmt.Errorf("%w: decode %s: %w", invalid, name, err)
	}
	if err := validate(&candidate); err != nil {
		return err
	}
	*dst = candidate
	return nil
}
