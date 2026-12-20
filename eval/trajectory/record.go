package trajectory

import (
	"fmt"

	"github.com/Tangerg/scope/agent/interaction"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
)

// These detached projections cannot advance a call. The intent and latest
// settlement in Trajectory.Log remain its only persisted representation.
type ModelCall struct {
	EffectID   run.EffectID                 `json:"effect_id"`
	Sequence   uint64                       `json:"sequence"`
	Request    *chat.Request                `json:"request"`
	Settlement *interaction.ModelSettlement `json:"settlement,omitzero"`
}

func (m ModelCall) Clone() ModelCall {
	m.Request = m.Request.Clone()
	if m.Settlement != nil {
		m.Settlement = new(m.Settlement.Clone())
	}
	return m
}

func (m ModelCall) toolDecisions() []chat.ToolCall {
	if m.Settlement == nil || m.Settlement.Response == nil || m.Settlement.Response.Output.Message == nil {
		return nil
	}
	var calls []chat.ToolCall
	for _, part := range m.Settlement.Response.Output.Message.Parts {
		if part.Kind == chat.PartToolCall {
			calls = append(calls, *part.ToolCall)
		}
	}
	return calls
}

type ToolCall struct {
	EffectID       run.EffectID                `json:"effect_id"`
	ContinuationOf run.EffectID                `json:"continuation_of,omitzero"`
	Call           chat.ToolCall               `json:"call"`
	Settlement     *interaction.ToolSettlement `json:"settlement,omitzero"`
}

func (t ToolCall) Clone() ToolCall {
	if t.Settlement != nil {
		t.Settlement = new(t.Settlement.Clone())
	}
	return t
}

// Outcome is the committed classification of the call, or ToolOutcomeInvalid
// while its intent awaits a settlement.
func (t ToolCall) Outcome() interaction.ToolOutcome {
	if t.Settlement == nil {
		return interaction.ToolOutcomeInvalid
	}
	return t.Settlement.Outcome
}

type callProjection struct {
	models map[run.EffectID]ModelCall
	tools  map[run.EffectID]ToolCall
	usage  []*UsageEntry
	// undeclared is the first dispatcher Effect whose Program the Coverage does
	// not name, or zero when every one is declared.
	undeclared run.EffectID
}

func projectCalls(log run.Log, coverage *Coverage) (callProjection, error) {
	if coverage == nil {
		return callProjection{}, nil
	}
	projection := callProjection{
		models: make(map[run.EffectID]ModelCall),
		tools:  make(map[run.EffectID]ToolCall),
	}
	protocols, err := coverage.protocols()
	if err != nil {
		return callProjection{}, err
	}
	programs := make(map[run.ProcessID]protocol)
	usage := make(usageLedger)
	preparations := make(map[run.EffectID]bool)
	for _, entry := range log.Entries {
		if start, ok := entry.Start(); ok {
			programs[start.Process] = protocols[start.Program]
			continue
		}
		switch record := entry.Record.(type) {
		case run.Stepped:
			for intent := range record.Intents() {
				if err := projection.intended(intent, programs[record.Process], preparations); err != nil {
					return callProjection{}, err
				}
			}
		case run.EffectSettled:
			if err := projection.settle(record, preparations, usage); err != nil {
				return callProjection{}, err
			}
		}
	}
	projection.usage = usage.entries()
	return projection, nil
}

func (c *callProjection) intended(intent run.EffectIntent, declaredProtocol protocol, preparations map[run.EffectID]bool) error {
	switch declaredProtocol {
	case protocolOpaque:
		return nil
	case protocolUndeclared:
		if !c.undeclared.Valid() && intent.Effect.Target() == run.EffectTargetDispatcher {
			c.undeclared = intent.ID
		}
		return nil
	}
	declared, err := interaction.DecodeDispatchIntent(intent.Effect)
	if err != nil {
		return fmt.Errorf("%w: interaction intent %s: %w", ErrInvalidTrajectory, intent.ID, err)
	}
	switch call := declared.(type) {
	case interaction.ModelCallIntent:
		c.models[intent.ID] = ModelCall{EffectID: intent.ID, Sequence: call.Sequence, Request: call.Request}
	case interaction.ToolCallIntent:
		c.tools[intent.ID] = ToolCall{EffectID: intent.ID, ContinuationOf: call.ContinuationOf, Call: call.Call}
	case interaction.PreparationIntent:
		preparations[intent.ID] = true
	}
	return nil
}

func (c *callProjection) settle(record run.EffectSettled, preparations map[run.EffectID]bool, usage usageLedger) error {
	if call, found := c.models[record.ID]; found {
		settlement, err := interaction.DecodeModelSettlement(record.Outcome)
		if err != nil {
			return fmt.Errorf("%w: model settlement %s: %w", ErrInvalidTrajectory, record.ID, err)
		}
		if call.Settlement != nil {
			if err := call.Settlement.ValidateResolution(settlement.Outcome); err != nil {
				return fmt.Errorf("%w: model resolution %s: %w", ErrInvalidTrajectory, record.ID, err)
			}
		}
		if err := usage.recordReceipts(record.ID, settlement.Receipts); err != nil {
			return err
		}
		if err := usage.recordGeneration(call, settlement); err != nil {
			return err
		}
		call.Settlement = &settlement
		c.models[record.ID] = call
		return nil
	}
	if call, found := c.tools[record.ID]; found {
		settlement, err := interaction.DecodeToolSettlement(call.Call, record.Outcome)
		if err != nil {
			return fmt.Errorf("%w: tool settlement %s: %w", ErrInvalidTrajectory, record.ID, err)
		}
		call.Settlement = &settlement
		c.tools[record.ID] = call
		return usage.recordReceipts(record.ID, settlement.Receipts)
	}
	if preparations[record.ID] {
		receipts, err := interaction.DecodePreparationReceipts(record.Outcome)
		if err != nil {
			return fmt.Errorf("%w: preparation settlement %s: %w", ErrInvalidTrajectory, record.ID, err)
		}
		if record.Outcome.Status() != run.SettlementStatusUnknown {
			delete(preparations, record.ID)
		}
		return usage.recordReceipts(record.ID, receipts)
	}
	return nil
}
