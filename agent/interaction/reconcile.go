package interaction

import (
	"fmt"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
)

// declaredEffect returns what program binds and what request asks for, once it
// proves that program declared request as an Effect of op.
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

// SettleModelResult validates an investigated model response against the exact
// bound program and original effect. The effective input is already frozen.
func SettleModelResult[I, O any](program run.Program[I, O], request run.EffectRequest, response *chat.Response) (run.Settlement, error) {
	definition, _, err := declaredEffect(program, request, operationModelCall)
	if err != nil {
		return run.Settlement{}, err
	}
	return definition.settle(resultEnvelope{ModelResult: response})
}

// SettlePreparedContext records an investigated preparation for a context
// effect without repeating the preparer or the model. The Runtime checks it
// against the conversation the preparation was offered when the Host resolves
// the effect.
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

// SettleToolResult admits investigated output for the exact Tool in request.
// The bound discovery projection derives any disclosure from that output.
func SettleToolResult[I, O any](program run.Program[I, O], request run.EffectRequest, result tool.Result, disposition ResultDisposition) (run.Settlement, error) {
	definition, envelope, err := declaredEffect(program, request, operationToolCall)
	if err != nil {
		return run.Settlement{}, err
	}
	call, manifest := envelope.ToolCall.Call, definition.tools
	entry, found := manifest.entries[call.Name]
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
		if err := definition.validateResultOutput(call.Name, *outcome.Completion); err != nil {
			return run.Settlement{}, err
		}
		manifest.projectResult(call.Name, &outcome)
	}
	return outcome.settlement()
}
