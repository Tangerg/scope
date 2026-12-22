package runtest

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/samber/lo"

	"github.com/Tangerg/scope/agent/run"
)

type ProgramResolverConformanceConfig struct {
	Resolver run.ProgramResolver

	// Resolvable lists every Program the resolver must return for that
	// Program's own reference. At least one is required. The suite derives
	// its name-collision probes from these, so a resolver that falls back by
	// name is detected without the caller constructing the collision.
	Resolvable []run.Program[run.Payload, run.Payload]

	// Unresolvable lists references the resolver must reject. It may be empty;
	// the derived collision probes already exercise rejection.
	Unresolvable []run.ProgramRef
}

func (p ProgramResolverConformanceConfig) Validate() error {
	if lo.IsNil(p.Resolver) {
		return errors.New("runtest: ProgramResolver conformance Resolver is nil")
	}
	if len(p.Resolvable) == 0 {
		return errors.New("runtest: ProgramResolver conformance requires at least one resolvable Program")
	}
	seen := make(map[run.ProgramRef]struct{}, len(p.Resolvable))
	for index, program := range p.Resolvable {
		if !program.Valid() {
			return fmt.Errorf("runtest: ProgramResolver conformance Resolvable[%d] is invalid", index)
		}
		reference := program.Ref()
		if _, duplicate := seen[reference]; duplicate {
			return fmt.Errorf("runtest: ProgramResolver conformance Resolvable[%d] repeats %s", index, reference)
		}
		seen[reference] = struct{}{}
	}
	for index, reference := range p.Unresolvable {
		if !reference.Valid() {
			return fmt.Errorf("runtest: ProgramResolver conformance Unresolvable[%d] is invalid", index)
		}
		if _, resolvable := seen[reference]; resolvable {
			return fmt.Errorf(
				"runtest: ProgramResolver conformance Unresolvable[%d] is also listed as resolvable", index,
			)
		}
	}
	return nil
}

// RunProgramResolverConformance verifies the behavior a ProgramResolver
// promises but no build checks: exact reference matching, rejection of a
// reference that only shares a name, rejection of unknown references, and
// lookups that stay independent of their order, repetition, and concurrency.
//
// Boundedness, absence of remote input/output, and absence of Process
// re-entry cannot be observed from outside an implementation and remain the
// implementation's own tests. Run this suite under -race so the concurrency
// case can report a data race.
func RunProgramResolverConformance(t *testing.T, config ProgramResolverConformanceConfig) {
	t.Helper()
	if err := config.Validate(); err != nil {
		t.Fatal(err)
	}

	for _, check := range []struct {
		name   string
		verify func(ProgramResolverConformanceConfig) error
	}{
		{"repeated exact references resolve to their binding", verifyExactResolution},
		{"a name collision does not resolve", verifyNameCollisionRejected},
		{"unknown references are rejected", verifyUnknownReferencesRejected},
		{"concurrent lookups agree", verifyConcurrentResolution},
	} {
		t.Run(check.name, func(t *testing.T) {
			if err := check.verify(config); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// verifyExactResolution looks each Program up again after all the others, so a
// resolver that answers from its previous lookup is caught.
func verifyExactResolution(config ProgramResolverConformanceConfig) error {
	for range 2 {
		for _, program := range config.Resolvable {
			if err := requireResolution(config.Resolver, program); err != nil {
				return err
			}
		}
	}
	return nil
}

func verifyNameCollisionRejected(config ProgramResolverConformanceConfig) error {
	for _, program := range config.Resolvable {
		collision, err := nameCollisionReference(program)
		if err != nil {
			return err
		}
		resolved, resolveErr := callResolve(config.Resolver, collision)
		if resolveErr == nil {
			return fmt.Errorf(
				"runtest: resolver answered %s by name; it returned %s for different frozen configuration",
				collision.Name(), resolved.Ref(),
			)
		}
	}
	return nil
}

func verifyUnknownReferencesRejected(config ProgramResolverConformanceConfig) error {
	for _, reference := range config.Unresolvable {
		resolved, err := callResolve(config.Resolver, reference)
		if err == nil {
			return fmt.Errorf(
				"runtest: resolver answered unknown reference %s with %s",
				reference.Name(), resolved.Ref(),
			)
		}
	}
	return nil
}

func verifyConcurrentResolution(config ProgramResolverConformanceConfig) error {
	failures := make([]error, 2*len(config.Resolvable))
	var group sync.WaitGroup
	for index := range failures {
		group.Go(func() {
			failures[index] = requireResolution(config.Resolver, config.Resolvable[index%len(config.Resolvable)])
		})
	}
	group.Wait()
	return errors.Join(failures...)
}

// Only an exact-reference resolver rejects a binding with the same name,
// contract and implementation but different frozen configuration.
func nameCollisionReference(program run.Program[run.Payload, run.Payload]) (run.ProgramRef, error) {
	reference := program.Ref()
	probe, err := reference.Build().Bind[run.Payload, run.Payload](run.BindingConfig{
		Definition:    program.Definition(),
		Revision:      "runtest.resolver.collision",
		Configuration: reference.String(),
	})
	if err != nil {
		return run.ProgramRef{}, fmt.Errorf("runtest: derive a name collision for %s: %w", reference.Name(), err)
	}
	collision := probe.Ref()
	if collision == reference {
		return run.ProgramRef{}, fmt.Errorf("runtest: name collision probe for %s reproduced the original reference", reference.Name())
	}
	return collision, nil
}

// requireResolution looks program up by its own reference.
func requireResolution(resolver run.ProgramResolver, program run.Program[run.Payload, run.Payload]) error {
	reference := program.Ref()
	resolved, err := callResolve(resolver, reference)
	if err != nil {
		return fmt.Errorf("runtest: resolver rejected its own binding %s: %w", reference.Name(), err)
	}
	if !resolved.Valid() {
		return fmt.Errorf("runtest: resolver returned an invalid Program for %s", reference.Name())
	}
	if resolved.Ref() != reference {
		return fmt.Errorf("runtest: resolver answered %s with %s", reference, resolved.Ref())
	}
	return nil
}

func callResolve(resolver run.ProgramResolver, reference run.ProgramRef) (run.Program[run.Payload, run.Payload], error) {
	return contain("ProgramResolver.Resolve", func() (run.Program[run.Payload, run.Payload], error) { return resolver.Resolve(reference) })
}
