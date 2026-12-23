package anthropic

import (
	"errors"
	"fmt"
	"slices"

	anthropicsdk "github.com/anthropics/anthropic-sdk-go/v2"

	corechat "github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/metadata"
)

const (
	CompatibleRequestExtensionSuffix = "/anthropic_request"
	CompatibleStreamExtensionSuffix  = "/anthropic_stream_event"
)

// Dialect describes how a provider differs from Anthropic.
type Dialect struct {
	// Provider is the namespace for request extensions, response metadata, and
	// reasoning that goes back to the provider.
	Provider         string
	Revision         MessagesRevision
	APIKeyScheme     APIKeyScheme
	SupportsSampling bool
	// NativeJSONSchema sends a JSON Schema as output_config.format. Without it
	// such an output format fails with [corechat.ErrUnsupportedOutputFormat].
	NativeJSONSchema    bool
	NativeToolDiscovery bool
	// PrepareRequest adds the provider's fields to the map. It reads the
	// request, whose options already include the defaults, and changes only the
	// map.
	PrepareRequest func(*corechat.Request, map[string]any) error
}

var reasoningEfforts = []corechat.ReasoningEffort{
	corechat.ReasoningEffort(anthropicsdk.OutputConfigEffortLow),
	corechat.ReasoningEffort(anthropicsdk.OutputConfigEffortMedium),
	corechat.ReasoningEffort(anthropicsdk.OutputConfigEffortHigh),
	corechat.ReasoningEffort(anthropicsdk.OutputConfigEffortXhigh),
	corechat.ReasoningEffort(anthropicsdk.OutputConfigEffortMax),
}

func (d Dialect) validateOptions(options corechat.Options) error {
	if options.FrequencyPenalty != nil {
		return errors.New("anthropic: options.frequency_penalty is not supported")
	}
	if options.PresencePenalty != nil {
		return errors.New("anthropic: options.presence_penalty is not supported")
	}
	for _, sampling := range []struct {
		name string
		set  bool
	}{
		{requestFieldTemperature, options.Temperature != nil},
		{requestFieldTopK, options.TopK != nil},
		{requestFieldTopP, options.TopP != nil},
	} {
		if sampling.set && !d.SupportsSampling {
			return fmt.Errorf("anthropic: options.%s is not supported by %s Messages", sampling.name, d.Provider)
		}
	}
	if options.ReasoningEffort != "" && !slices.Contains(reasoningEfforts, options.ReasoningEffort) {
		return fmt.Errorf("anthropic: options.reasoning_effort has unsupported value %q", options.ReasoningEffort)
	}
	if err := mapProtocolOutputFormat(options.OutputFormat, d, &anthropicsdk.MessageNewParams{}); err != nil {
		return err
	}
	fields, err := d.nativeFields(options.Extensions)
	if err != nil {
		return err
	}
	_, err = decodeOutputConfig(fields, protocolRequestExtensionKey(d.Provider))
	return err
}

func (d Dialect) nativeFields(extensions metadata.Extensions) (map[string]any, error) {
	extensionKey := protocolRequestExtensionKey(d.Provider)
	encoded, _, err := extensions.Decode[metadata.Map](extensionKey)
	if err != nil {
		return nil, err
	}
	fields, err := encoded.Values()
	if err != nil {
		return nil, err
	}
	return fields, rejectCoreOwnedFields(fields, extensionKey)
}

func protocolRequestExtensionKey(provider string) string {
	if provider == Provider {
		return RequestExtensionKey
	}
	return provider + CompatibleRequestExtensionSuffix
}

func protocolStreamEventExtensionKey(provider string) string {
	if provider == Provider {
		return StreamEventExtensionKey
	}
	return provider + CompatibleStreamExtensionSuffix
}
