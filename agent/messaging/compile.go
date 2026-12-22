package messaging

import (
	"context"
	"errors"

	"github.com/samber/lo"

	"github.com/Tangerg/scope/agent/operation"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/invocation"
)

// ErrNilDeliveryPort rejects construction without a delivery authority.
var ErrNilDeliveryPort = errors.New("messaging: delivery port is required")

// DeliveryPort admits one Signal to the supplied concrete recipient. The
// implementation owns destination authority and payload validation, preserves
// the recipient across replay, and uses atomic single-Signal admission. Sender
// is the process that performs the delivery; its Parent is the process that
// started it. A nil error confirms that this exact Signal was admitted, either
// by this call or an earlier identical delivery. New and duplicate admissions
// share the same acknowledgment contract; the mailbox owns admission accounting.
//
// An error cannot prove that neither this attempt nor a previous one was
// admitted, so it leaves the delivery Unknown. Only a port that reconciled the
// recipient's authoritative receipts returns an invocation.Failure. Calls must
// honor ctx, be bounded and concurrency-safe. Retention must preserve identity
// conflicts and admission evidence for the entire replay obligation.
type DeliveryPort interface {
	Deliver(ctx context.Context, sender, recipient run.ProcessID, signal run.Signal) error
}

// Config binds the only delivery authority the Program uses.
type Config struct {
	Name        string
	Description string
	Port        DeliveryPort
}

// Compile returns the Program that delivers its input. Several recipients are
// several deliveries, each with its own process and visible outcome.
func Compile(compiler *run.Compiler, config Config) (run.Program[Message, Receipt], error) {
	if lo.IsNil(config.Port) {
		return run.Program[Message, Receipt]{}, ErrNilDeliveryPort
	}
	return operation.Compile(compiler, operation.Config[Message, Receipt]{
		Name: config.Name, Description: config.Description,
		// The recipient admits each SignalID once, and one delivery has one SignalID.
		Safety: operation.Idempotent,
		Perform: func(ctx context.Context, request operation.Request[Message]) (Receipt, error) {
			signal, err := request.Input.signal(request.EffectID)
			if err != nil {
				return Receipt{}, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
			}
			if err := config.Port.Deliver(ctx, request.EffectID.Process, request.Input.Recipient, signal); err != nil {
				return Receipt{}, err
			}
			return Receipt{SignalID: signal.ID()}, nil
		},
	})
}
