package interaction

import (
	"context"
	"fmt"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/tool"
)

type executableTool struct {
	binding tool.Binding
	// advertiser is nil for a Tool that reveals no deferred Tools.
	advertiser AdvertisingTool
}

// A declaration defect follows a completed external call. It must preserve the
// result and must never turn that call into an unknown outcome.
func (e executableTool) call(ctx context.Context, input tool.Invocation, manifest toolManifest, name string) (outcome toolDispatchResult, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			outcome, err = toolDispatchResult{}, &run.CallbackPanicError{Operation: "Tool.Call", Value: recovered}
		}
	}()
	result, err := e.binding.Call(ctx, input)
	outcome, err = settleToolCall(result, err)
	if err != nil || e.advertiser == nil || outcome.Completion == nil || outcome.Completion.Disposition != ResultSucceeded {
		return outcome, err
	}
	if err := e.advertise(input, result, manifest, name, &outcome); err != nil {
		outcome.AdvertisementFailure = run.NormalizeDiagnostic(err.Error())
	}
	return outcome, nil
}

func (e executableTool) advertise(input tool.Invocation, result tool.Result, manifest toolManifest, name string, outcome *toolDispatchResult) (err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = &run.CallbackPanicError{Operation: "AdvertisingTool.AdvertiseDeferred", Value: recovered}
		}
	}()
	declared, err := e.advertiser.AdvertiseDeferred(input, result)
	if err == nil {
		err = manifest.declareAdvertisements(name, outcome, declared)
	}
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidToolAdvertisement, err)
	}
	return nil
}
