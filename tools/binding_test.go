package tools_test

import (
	"reflect"
	"testing"

	"github.com/Tangerg/scope/core/tool"
	"github.com/Tangerg/scope/tools/fs"
	"github.com/Tangerg/scope/tools/httpreq"
	"github.com/Tangerg/scope/tools/shell"
	"github.com/Tangerg/scope/tools/web"
)

func TestBuiltinsDoNotExposeReplaceableExecution(t *testing.T) {
	caller := reflect.TypeFor[tool.Caller]()
	check := func(executable tool.Tool, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		t.Run(executable.Definition().Name, func(t *testing.T) {
			model := reflect.Indirect(reflect.ValueOf(executable)).Type()
			for field := range model.NumField() {
				member := model.Field(field)
				if member.IsExported() && (member.Type.Implements(caller) || member.Type.Kind() == reflect.Func) {
					t.Errorf("%s exposes replaceable execution in %s; binding cannot freeze its declared contract", model, member.Name)
				}
			}
		})
	}
	files := new(fs.LocalExecutor)
	check(fs.NewReadTool(files))
	check(fs.NewWriteTool(files))
	check(fs.NewEditTool(files))
	check(fs.NewGlobTool(files))
	check(fs.NewGrepTool(files))
	check(fs.NewApplyPatchTool(files))
	check(shell.NewTool(shell.Config{Executor: new(shell.LocalExecutor)}))
	check(httpreq.NewTool(new(httpreq.Client)))
	// Construction inspects contracts and never invokes a backend.
	ports := struct {
		web.Searcher
		web.Fetcher
	}{}
	check(web.NewSearchTool(ports))
	check(web.NewFetchTool(ports))
}
