package modeltest

import (
	"os"
	"strings"
	"testing"
)

const envKeyPrefix = "SCOPE_TEST_"

// RequireKey reads SCOPE_TEST_<PROVIDER>_KEY and skips the test when it is
// empty.
func RequireKey(t *testing.T, provider string) string {
	t.Helper()
	name := envKeyPrefix + strings.ToUpper(provider) + "_KEY"
	v := os.Getenv(name)
	if v == "" {
		t.Skipf("set %s to run this integration test", name)
	}
	return v
}

// RequireEnv skips the test when the variable is empty.
func RequireEnv(t *testing.T, name string) string {
	t.Helper()
	v := os.Getenv(name)
	if v == "" {
		t.Skipf("set %s to run this integration test", name)
	}
	return v
}

// LookupEnv reports an empty variable as absent.
func LookupEnv(name string) (string, bool) {
	v := os.Getenv(name)
	return v, v != ""
}
