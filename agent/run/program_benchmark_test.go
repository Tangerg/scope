package run

import (
	"strconv"
	"testing"
)

func BenchmarkBindStaticChildren(b *testing.B) {
	runtime := kernelRuntime(b, Config{})
	compiler := runtime.Compiler()
	settings := struct{ Limit int }{Limit: 8}
	for _, sample := range []struct {
		name          string
		children      int
		shared        bool
		configuration any
	}{
		{"leaf", 0, false, nil},
		{"configured_leaf", 0, false, settings},
		{"single", 1, false, settings},
		{"pair", 2, false, settings},
		{"distinct_16", 16, false, settings},
		{"shared_64", 64, true, settings},
	} {
		b.Run(sample.name, func(b *testing.B) {
			children := make([]Program[Payload, Payload], sample.children)
			for i := range children {
				if sample.shared && i > 0 {
					children[i] = children[0]
					continue
				}
				children[i] = lifecycleEchoProgram(b, runtime, "test.child_"+strconv.Itoa(i)).Erase()
			}
			config := BindingConfig{
				Definition:    &treeFixtureDefinition{descriptor: kernelDescriptor(b, "test.parent"), children: children},
				Children:      children,
				Revision:      "parent",
				Configuration: sample.configuration,
			}
			b.ReportAllocs()
			for b.Loop() {
				if _, err := Bind[int, int](compiler, config); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkResolveStaticChild(b *testing.B) {
	runtime := kernelRuntime(b, Config{})
	for _, count := range []int{2, 16, 128} {
		b.Run(strconv.Itoa(count), func(b *testing.B) {
			children := make([]Program[Payload, Payload], count)
			refs := make([]ProgramRef, count)
			for i := range children {
				children[i] = lifecycleEchoProgram(b, runtime, "test.child_"+strconv.Itoa(i)).Erase()
				refs[i] = children[i].ProgramRef()
			}
			parent := treeFixtureParent(b, runtime, false, Budget{}, children...).Erase()
			b.ReportAllocs()
			i := 0
			for b.Loop() {
				if _, err := runtime.resolve(parent, refs[i]); err != nil {
					b.Fatal(err)
				}
				i = (i + 1) % count
			}
		})
	}
}
