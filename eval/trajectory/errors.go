package trajectory

import "errors"

var (
	ErrIncompleteRecording = errors.New("eval/trajectory: incomplete recording")
	ErrInvalidTrajectory   = errors.New("eval/trajectory: invalid trajectory")
	ErrInvalidSample       = errors.New("eval/trajectory: invalid sample")
)
