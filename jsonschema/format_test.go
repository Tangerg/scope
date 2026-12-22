package jsonschema_test

import (
	"testing"

	"github.com/Tangerg/scope/jsonschema"
)

func TestValidBase64AdmitsOnlyStandardPaddedText(t *testing.T) {
	for value, valid := range map[string]bool{
		"":         true,
		"QUJD":     true,
		"QUI=":     true,
		"QQ==":     true,
		"+/+/":     true,
		"Q":        false,
		"Q===":     false,
		"====":     false,
		"QU=D":     false,
		"QQ==QUJD": false,
		"-_-_":     false,
		"QUJ\n":    false,
		"QUJé":     false,
	} {
		if got := jsonschema.ValidBase64(value); got != valid {
			t.Errorf("ValidBase64(%q) = %t, want %t", value, got, valid)
		}
	}
}
