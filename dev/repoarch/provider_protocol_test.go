package repoarch

import "testing"

func TestProviderProtocolsKeepDependencyDirection(t *testing.T) {
	for _, test := range []struct {
		source string
		target string
		allow  bool
	}{
		{source: "vectorstores/elasticsearch", target: "vectorstores/protocol/elastic", allow: true},
		{source: "vectorstores/opensearch", target: "vectorstores/protocol/elastic", allow: true},
		{source: "vectorstores/protocol/elastic", target: "core", allow: true},
		{source: "vectorstores/protocol/elastic", target: "vectorstores/elasticsearch"},
		{source: "vectorstores/protocol/elastic", target: "vectorstores/protocol/another"},
		{source: "vectorstores/elasticsearch", target: "vectorstores/opensearch"},
		{source: "vectorstores/elasticsearch", target: "models/protocol/openai"},
		{source: "models/openai", target: "models/protocol/openai", allow: true},
		{source: "models/protocol/openai", target: "core", allow: true},
		{source: "models/protocol/openai", target: "models/openai"},
		{source: "models/protocol/openai", target: "vectorstores/protocol/elastic"},
		{source: "core", target: "vectorstores/protocol/elastic"},
		{source: "vectorstores/redis", target: "vectorstores/protocol/keyword", allow: true},
		{source: "vectorstores/protocol/keyword", target: "core", allow: true},
		{source: "vectorstores/protocol/keyword", target: "vectorstores/redis"},
		{source: "core", target: "vectorstores/protocol/keyword"},
		{source: "tools/web/tavily", target: "tools", allow: true},
		{source: "tools/web/tavily", target: "httpguard", allow: true},
		{source: "tools/web/tavily", target: "tools/web/jina"},
		{source: "tools", target: "tools/web/tavily"},
		{source: "models/mistral", target: "httpguard", allow: true},
		{source: "core", target: "jsonschema", allow: true},
		{source: "core", target: "httpguard", allow: true},
		{source: "jsonschema", target: "core"},
		{source: "httpguard", target: "core"},
		{source: "httpguard", target: "jsonschema"},
		{source: "safeguard", target: "core", allow: true},
		{source: "core", target: "safeguard"},
	} {
		t.Run(test.source+"/"+test.target, func(t *testing.T) {
			source := repositoryModule{dir: test.source, layer: moduleLayer(test.source)}
			target := repositoryModule{dir: test.target, layer: moduleLayer(test.target)}
			if allowed := allowedRepositoryDependency(source, target); allowed != test.allow {
				t.Fatalf("dependency %s -> %s allowed = %t, want %t", test.source, test.target, allowed, test.allow)
			}
			if test.allow && source.layer <= target.layer {
				t.Fatalf("dependency %s -> %s does not descend toward the foundation", test.source, test.target)
			}
		})
	}
}
