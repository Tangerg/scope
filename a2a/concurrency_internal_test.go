package a2a

import (
	"testing"

	sdka2a "github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"

	toolcontract "github.com/Tangerg/scope/core/tool"
)

func TestToolConcurrencyPolicyComesOnlyFromTheHost(t *testing.T) {
	exclusive, err := newRemoteTool(remoteToolConfig{
		client: new(a2aclient.Client),
		card:   &sdka2a.AgentCard{Name: "Remote Agent"},
		name:   "remote_agent",
	})
	if err != nil {
		t.Fatal(err)
	}
	if exclusive.ConcurrencyPolicy() != nil {
		t.Fatal("a tool without a host policy must not declare parallel execution")
	}

	var received toolcontract.Invocation
	remote, err := newRemoteTool(remoteToolConfig{
		client: new(a2aclient.Client),
		card:   &sdka2a.AgentCard{Name: "Remote Agent"},
		concurrencyPolicy: func(invocation toolcontract.Invocation) (string, bool) {
			received = invocation
			return "shared-account", true
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	binding, err := toolcontract.Bind(remote)
	if err != nil {
		t.Fatal(err)
	}
	invocation, err := binding.Contract().Prepare(toolcontract.Request{Name: binding.Contract().Definition().Name, Arguments: `{"message":"write"}`}, toolcontract.Admission{})
	if err != nil {
		t.Fatal(err)
	}
	key, concurrent := remote.ConcurrencyPolicy()(invocation)
	if key != "shared-account" || !concurrent || string(received.Arguments()) != `{"message":"write"}` {
		t.Fatalf("policy result = %q, %v; arguments = %s", key, concurrent, received.Arguments())
	}
}
