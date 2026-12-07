package interaction

import (
	"fmt"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
)

func recoveryDefinition[I, O any](program run.Program[I, O], request run.EffectRequest) (*definition, error) {
	definition, err := definitionOf(program)
	if err != nil {
		return nil, err
	}
	if !request.Valid() || program.ProgramRef() != request.ProgramRef() {
		return nil, fmt.Errorf("%w: exact bound program and captured effect required", ErrInvalidProtocol)
	}
	return definition, nil
}

// SettleModelResult validates an investigated model response against the exact
// bound program and original effect. The effective input is already frozen.
func SettleModelResult[I, O any](program run.Program[I, O], request run.EffectRequest, response *chat.Response) (run.Settlement, error) {
	definition, err := recoveryDefinition(program, request)
	if err != nil {
		return run.Settlement{}, err
	}
	envelope, err := decodeEffect(request.Effect().Payload())
	if err != nil {
		return run.Settlement{}, err
	}
	if envelope.operation() != operationModelCall || response == nil {
		return run.Settlement{}, ErrInvalidProtocol
	}
	return definition.settleModelResponse(response, nil, nil)
}

// SettlePreparedContext validates investigated messages for a context effect
// without repeating the preparer or the model.
func SettlePreparedContext[I, O any](program run.Program[I, O], request run.EffectRequest, messages []chat.Message) (run.Settlement, error) {
	definition, err := recoveryDefinition(program, request)
	if err != nil {
		return run.Settlement{}, err
	}
	envelope, err := decodeEffect(request.Effect().Payload())
	if err != nil {
		return run.Settlement{}, err
	}
	if envelope.operation() != operationPrepare {
		return run.Settlement{}, ErrInvalidProtocol
	}
	return definition.settlePreparedContext(envelope.Preparation, messages, nil)
}

// SettleToolResult admits investigated output for the exact Tool in request.
// The bound discovery projection derives any disclosure from that output.
func SettleToolResult[I, O any](program run.Program[I, O], request run.EffectRequest, result tool.Result, disposition ResultDisposition) (run.Settlement, error) {
	definition, err := recoveryDefinition(program, request)
	if err != nil {
		return run.Settlement{}, err
	}
	manifest := definition.tools
	invocation, err := ToolInvocationFromRequest(request)
	if err != nil {
		return run.Settlement{}, err
	}
	call := invocation.ToolCall()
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
	manifest.projectResult(call.Name, &outcome)
	if outcome.Completion != nil {
		if err := definition.validateCallResult(call.Name, *outcome.Completion, outcome.AdvertisementFailure); err != nil {
			return run.Settlement{}, err
		}
	}
	return outcome.settlement()
}
