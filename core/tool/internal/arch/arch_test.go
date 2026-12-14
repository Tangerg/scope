package arch_test

import (
	"reflect"
	"testing"

	"github.com/Tangerg/scope/core/tool"
)

// Planning values must not prolong executable capability lifetimes. Only the
// input validator may be retained; every other function or interface is
// rejected, including one hidden behind a Tool-owned private struct.
func TestContractAndInvocationDoNotRetainExecutionAuthority(t *testing.T) {
	owner := reflect.TypeFor[tool.Contract]().PkgPath()
	visited := make(map[reflect.Type]bool)
	var inspect func(reflect.Type)
	inspect = func(value reflect.Type) {
		if visited[value] {
			return
		}
		visited[value] = true
		switch value.Kind() {
		case reflect.Interface, reflect.Func:
			t.Errorf("planning representation retains executable authority through %v", value)
		case reflect.Pointer, reflect.Array, reflect.Slice, reflect.Chan:
			inspect(value.Elem())
		case reflect.Map:
			inspect(value.Key())
			inspect(value.Elem())
		case reflect.Struct:
			if value.PkgPath() != owner {
				return
			}
			for field := range value.Fields() {
				if value.Name() == "contractState" && field.Name == "validate" {
					if field.Type != reflect.TypeFor[func([]byte) error]() {
						t.Errorf("input validator type = %v", field.Type)
					}
					continue
				}
				inspect(field.Type)
			}
		}
	}
	inspect(reflect.TypeFor[tool.Contract]())
	inspect(reflect.TypeFor[tool.Invocation]())
}
