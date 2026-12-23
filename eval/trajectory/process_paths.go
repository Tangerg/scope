package trajectory

import (
	"cmp"
	"fmt"
	"slices"

	"github.com/Tangerg/scope/agent/interaction"
	"github.com/Tangerg/scope/agent/run"
)

const rootProcessPath = "root"

type processPaths map[run.ProcessID]string

func newProcessPaths(log run.Log, delegates []interaction.DelegateAttribution) processPaths {
	segments := make(map[run.ProcessID]string, len(delegates))
	for _, delegate := range delegates {
		segments[delegate.ProcessID()] = fmt.Sprintf("@delegate/%020d/%010d", delegate.ModelCallSequence(), delegate.ToolCallIndex())
	}
	paths := processPaths{log.Root: rootProcessPath}
	for _, entry := range log.Entries {
		record, ok := entry.Record.(run.Spawned)
		if !ok {
			continue
		}
		parent, _ := record.Process.Parent()
		segment, delegated := segments[record.Process]
		if !delegated {
			key, _ := record.Process.Key()
			segment = key.String()
		}
		paths[record.Process] = paths[parent] + "/" + segment
	}
	return paths
}

func (p processPaths) sort[E any](entries []E, effect func(E) run.EffectID) {
	slices.SortStableFunc(entries, func(a, b E) int {
		return cmp.Compare(p[effect(a).Process], p[effect(b).Process])
	})
}
