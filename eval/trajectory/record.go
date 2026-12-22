package trajectory

import (
	"cmp"
	"fmt"
	"slices"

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
	if m.Settlement == nil || m.Settlement.Response == nil || m.Settlement.Response.Message == nil {
		return nil
	}
	return m.Settlement.Response.Message.ToolCalls()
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
	models []*ModelCall
	tools  []*ToolCall
	paths  processPaths
	usage  []*UsageEntry
	// undeclared is the first dispatcher Effect whose Program the Coverage does
	// not name, or zero when every one is declared.
	undeclared run.EffectID
}

// Only unresolved Effects need an address. The same call is updated in
// place when an investigation resolves its unknown outcome.
type pendingCall interface {
	settle(run.EffectSettled, usageLedger) error
}

type pendingPreparation struct{}

func projectCalls(log run.Log, coverage *Coverage) (callProjection, error) {
	if coverage == nil {
		return callProjection{}, nil
	}
	projection := callProjection{paths: processPaths{log.Root: rootProcessPath}}
	protocols, err := coverage.protocols()
	if err != nil {
		return callProjection{}, err
	}
	programs := make(map[run.ProcessID]protocol)
	usage := make(usageLedger)
	pending := make(map[run.EffectID]pendingCall)
	for _, entry := range log.Entries {
		if start, ok := entry.Start(); ok {
			programs[start.Process] = protocols[start.Program]
			continue
		}
		switch record := entry.Record.(type) {
		case run.Stepped:
			for intent := range record.Intents() {
				if err := projection.intended(intent, programs[record.Process], pending); err != nil {
					return callProjection{}, err
				}
			}
		case run.EffectSettled:
			call := pending[record.ID]
			if call == nil {
				continue
			}
			if err := call.settle(record, usage); err != nil {
				return callProjection{}, err
			}
			if record.Outcome.Status() != run.SettlementStatusUnknown {
				delete(pending, record.ID)
			}
		}
	}
	requests, requestsErr := interaction.ModelRequests(log, coverage.Interactions...)
	if requestsErr != nil {
		return callProjection{}, fmt.Errorf("%w: %w", ErrInvalidTrajectory, requestsErr)
	}
	for _, model := range projection.models {
		model.Request = requests[model.EffectID]
	}
	// Intents are already in step and index order within a process.
	if len(programs) > 1 {
		if err := projection.order(log); err != nil {
			return callProjection{}, err
		}
	}
	projection.usage = usage.entries(projection.paths)
	return projection, nil
}

func (c *callProjection) intended(intent run.EffectIntent, declaredProtocol protocol, pending map[run.EffectID]pendingCall) error {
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
		model := &ModelCall{EffectID: intent.ID, Sequence: call.Sequence}
		c.models = append(c.models, model)
		pending[intent.ID] = model
	case interaction.ToolCallIntent:
		tool := &ToolCall{EffectID: intent.ID, ContinuationOf: call.ContinuationOf, Call: call.Call}
		c.tools = append(c.tools, tool)
		pending[intent.ID] = tool
	case interaction.PreparationIntent:
		pending[intent.ID] = pendingPreparation{}
	}
	return nil
}

func (m *ModelCall) settle(record run.EffectSettled, usage usageLedger) error {
	settlement, err := interaction.DecodeModelSettlement(record.Outcome)
	if err != nil {
		return fmt.Errorf("%w: model settlement %s: %w", ErrInvalidTrajectory, record.ID, err)
	}
	if m.Settlement != nil {
		if err := m.Settlement.ValidateResolution(settlement.Outcome); err != nil {
			return fmt.Errorf("%w: model resolution %s: %w", ErrInvalidTrajectory, record.ID, err)
		}
	}
	if err := usage.recordReceipts(record.ID, settlement.Receipts); err != nil {
		return err
	}
	if err := usage.recordGeneration(*m, settlement); err != nil {
		return err
	}
	m.Settlement = &settlement
	return nil
}

func (t *ToolCall) settle(record run.EffectSettled, usage usageLedger) error {
	settlement, err := interaction.DecodeToolSettlement(t.Call, record.Outcome)
	if err != nil {
		return fmt.Errorf("%w: tool settlement %s: %w", ErrInvalidTrajectory, record.ID, err)
	}
	t.Settlement = &settlement
	return usage.recordReceipts(record.ID, settlement.Receipts)
}

func (pendingPreparation) settle(record run.EffectSettled, usage usageLedger) error {
	receipts, err := interaction.DecodePreparationReceipts(record.Outcome)
	if err != nil {
		return fmt.Errorf("%w: preparation settlement %s: %w", ErrInvalidTrajectory, record.ID, err)
	}
	return usage.recordReceipts(record.ID, receipts)
}

type delegateAddress struct {
	parent run.ProcessID
	key    run.ChildKey
}

// Ordinals follow the intents of each process before any cross-process
// ordering. A provider may choose different call IDs for the same decisions.
func (c *callProjection) order(log run.Log) error {
	segments := make(map[delegateAddress]string)
	ordinals := make(map[run.ProcessID]uint64)
	for _, model := range c.models {
		process := model.EffectID.Process
		ordinals[process]++
		for index, decision := range model.toolDecisions() {
			key, err := interaction.DelegateChildKey(model.Sequence, decision)
			if err != nil {
				return err
			}
			segments[delegateAddress{process, key}] = fmt.Sprintf("@delegate/%020d/%010d", ordinals[process], index)
		}
	}
	for _, entry := range log.Entries {
		record, ok := entry.Record.(run.Spawned)
		if !ok {
			continue
		}
		// Log.Walk established the parent and admitted it before this start.
		parent, _ := record.Process.Parent()
		key, _ := record.Process.Key()
		segment := key.String()
		if semantic, ok := segments[delegateAddress{parent, key}]; ok {
			segment = semantic
		}
		c.paths[record.Process] = c.paths[parent] + "/" + segment
	}
	slices.SortFunc(c.models, func(left, right *ModelCall) int {
		return c.paths.compare(left.EffectID, right.EffectID)
	})
	slices.SortFunc(c.tools, func(left, right *ToolCall) int {
		return c.paths.compare(left.EffectID, right.EffectID)
	})
	return nil
}

type processPaths map[run.ProcessID]string

func (p processPaths) compare(left, right run.EffectID) int {
	if left.Process == right.Process {
		return left.Compare(right)
	}
	return cmp.Compare(p[left.Process], p[right.Process])
}
