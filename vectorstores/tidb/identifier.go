package tidb

import (
	"fmt"
	"regexp"
	"strings"
)

var identifierPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

type identifier string

func (i identifier) validate(field string) error {
	if !identifierPattern.MatchString(string(i)) {
		return fmt.Errorf("tidb: %s=%q must match %s", field, i, identifierPattern)
	}
	return nil
}

// Column identity is case insensitive even for quoted names.
func (i identifier) columnKey() string { return strings.ToLower(string(i)) }

func (i identifier) sql() string {
	return "`" + string(i) + "`"
}
