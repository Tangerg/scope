package child

import (
	"context"
	"encoding/json/jsontext"
	"iter"
	"slices"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

// Group is the children one strategy awaits together, in the order it started
// them.
type Group struct {
	members []Invocation
	// open finds the children still awaited. It is a projection of members that
	// a snapshot omits and Bind rebuilds.
	open map[run.ProcessID]int
}

// NewGroup holds invocations that Bind has yet to name.
func NewGroup(invocations ...Invocation) Group { return Group{members: invocations} }

// Start opens one more child under parent and returns its start Effect.
func (g *Group) Start(parent run.ProcessID, spec run.ChildSpec) (run.Effect, error) {
	invocation, effect, err := Start(parent, spec)
	if err != nil {
		return run.Effect{}, err
	}
	g.track(invocation.Process(), len(g.members))
	g.members = append(g.members, invocation)
	return effect, nil
}

func (g *Group) track(id run.ProcessID, position int) {
	if g.open == nil {
		g.open = make(map[run.ProcessID]int)
	}
	g.open[id] = position
}

// Accept applies message to the open child it answers and returns the child's
// position, or -1 for a message that answers none of them.
func (g *Group) Accept(message run.Message) int {
	id, answered := answer(message)
	position, open := g.open[id]
	if !open {
		return -1
	}
	delete(g.open, id)
	g.members[position] = answered
	return position
}

func (g Group) Len() int { return len(g.members) }

// Open counts the children that have yet to answer.
func (g Group) Open() int { return len(g.open) }

func (g Group) Member(position int) Invocation { return g.members[position] }

func (g Group) All() iter.Seq2[int, Invocation] { return slices.All(g.members) }

// Bind names every open child of a restored group by the strategy's keys.
func (g *Group) Bind(ctx context.Context, parent run.ProcessID, key func(position int) (run.ChildKey, error)) error {
	g.open = nil
	for position := range g.members {
		if err := ctx.Err(); err != nil {
			return err
		}
		member := &g.members[position]
		if member.Done() {
			continue
		}
		name, err := key(position)
		if err != nil {
			return err
		}
		if err := member.Bind(parent, name); err != nil {
			return err
		}
		g.track(member.Process(), position)
	}
	return nil
}

func (g Group) MarshalJSONTo(encoder *jsontext.Encoder) error {
	return jsoncodec.Encode(encoder, &g.members)
}

func (g *Group) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	members, err := jsoncodec.Decode[[]Invocation](decoder)
	if err != nil {
		return err
	}
	*g = NewGroup(members...)
	return nil
}
