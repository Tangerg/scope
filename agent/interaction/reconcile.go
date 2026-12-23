package interaction

import (
	"fmt"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
)

func declaredEffect[I, O any](program run.Program[I, O], request run.EffectRequest, op operation) (*definition, effectEnvelope, error) {
	definition, err := definitionOf(program)
	if err != nil {
		return nil, effectEnvelope{}, err
	}
	if !request.Valid() || program.Ref() != request.ProgramRef() {
		return nil, effectEnvelope{}, fmt.Errorf("%w: exact bound program and captured effect required", ErrInvalidProtocol)
	}
	envelope, err := decodeEffect(request.Effect().Payload())
	if err != nil {
		return nil, effectEnvelope{}, err
	}
	if actual := envelope.operation(); actual != op {
		return nil, effectEnvelope{}, fmt.Errorf("%w: a %s effect cannot settle as %s", ErrInvalidProtocol, actual, op)
	}
	return definition, envelope, nil
}

// SettleModelResult returns the settlement that gives an Unknown model call the
// response a Host found.
func SettleModelResult[I, O any](program run.Program[I, O], request run.EffectRequest, response *chat.Response) (run.Settlement, error) {
	definition, _, err := declaredEffect(program, request, operationModelCall)
	if err != nil {
		return run.Settlement{}, err
	}
	return definition.settle(resultEnvelope{ModelResult: response})
}

// SettlePreparedContext returns the settlement that gives an Unknown context
// preparation the result a Host found. The Runtime checks it against the
// conversation when the Host resolves the Effect.
func SettlePreparedContext[I, O any](program run.Program[I, O], request run.EffectRequest, prepared PreparedContext) (run.Settlement, error) {
	definition, _, err := declaredEffect(program, request, operationPrepare)
	if err != nil {
		return run.Settlement{}, err
	}
	if err := prepared.validate(definition); err != nil {
		return run.Settlement{}, err
	}
	return definition.settlePreparedContext(nil, prepared, nil)
}

// SettleToolResult returns the settlement that gives an Unknown tool call the
// result a Host found. The output of a [DiscoveryTool] discloses the same tools
// as in a live call.
func SettleToolResult[I, O any](program run.Program[I, O], request run.EffectRequest, result tool.Result, disposition ResultDisposition) (run.Settlement, error) {
	definition, envelope, err := declaredEffect(program, request, operationToolCall)
	if err != nil {
		return run.Settlement{}, err
	}
	call := envelope.ToolCall.Call
	entry, found := definition.tools.tool(call.Name)
	if !found {
		return run.Settlement{}, fmt.Errorf("%w: no bound Tool for %q", ErrInvalidProtocol, call.Name)
	}
	if _, prepareErr := entry.prepare(call, tool.Admission{}); prepareErr != nil {
		return run.Settlement{}, fmt.Errorf("%w: recovery input: %w", ErrInvalidProtocol, prepareErr)
	}
	if err = result.Validate(); err != nil {
		return run.Settlement{}, fmt.Errorf("%w: Tool recovery result: %w", ErrInvalidProtocol, err)
	}
	outcome, err := definiteToolResult(result, disposition)
	if err != nil {
		return run.Settlement{}, err
	}
	if outcome.Completion != nil {
		if outcome, err = definition.completeCall(call.Name, *outcome.Completion); err != nil {
			return run.Settlement{}, err
		}
	}
	return outcome.settlement()
}
