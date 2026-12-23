package toolfunc

import (
	"context"

	"github.com/Tangerg/scope/core/tool"
)

type function[In, Out any] = tool.Func[In, Out]

type concurrent[In, Out any] struct {
	function[In, Out]
}

func (concurrent[In, Out]) ConcurrencyPolicy() func(tool.Invocation) (string, bool) {
	return func(tool.Invocation) (string, bool) { return "", true }
}

func NewConcurrent[In, Out any](config tool.FuncConfig, call func(context.Context, In) (Out, error)) (tool.Tool, error) {
	f, err := tool.NewFunc(config, call)
	if err != nil {
		return nil, err
	}
	return concurrent[In, Out]{f}, nil
}
