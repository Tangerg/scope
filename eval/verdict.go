package eval

import "fmt"

// Verdict states whether a subject passes. It is unspecified if the evaluation
// only measures.
type Verdict string

const (
	VerdictUnspecified Verdict = ""
	VerdictPass        Verdict = "pass"
	VerdictFail        Verdict = "fail"
)

func (v Verdict) Validate() error {
	switch v {
	case VerdictUnspecified, VerdictPass, VerdictFail:
		return nil
	default:
		return fmt.Errorf("%w: unsupported verdict %q", ErrInvalidReport, v)
	}
}

func (v Verdict) Decided() bool {
	return v == VerdictPass || v == VerdictFail
}
