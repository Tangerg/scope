package anthropic

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/Tangerg/scope/core/content"

	sdkanthropic "github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/packages/param"
	"github.com/anthropics/anthropic-sdk-go/v2/shared/constant"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/media"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/core/tool"
)

const (
	requestFieldModel         = "model"
	requestFieldMessages      = "messages"
	requestFieldSystem        = "system"
	requestFieldTools         = "tools"
	requestFieldStream        = "stream"
	requestFieldMaxTokens     = "max_tokens"
	requestFieldTemperature   = "temperature"
	requestFieldToolChoice    = "tool_choice"
	requestFieldTopK          = "top_k"
	requestFieldTopP          = "top_p"
	requestFieldStopSequences = "stop_sequences"
	requestFieldOutputConfig  = "output_config"
	outputConfigFieldFormat   = "format"
	outputConfigFieldEffort   = "effort"
)

const (
	// RequestExtensionKey holds top-level request fields that Core does not
	// have.
	RequestExtensionKey          = Provider + "/request"
	protocolReasoningKindKey     = "anthropic/reasoning_kind"
	protocolReasoningProviderKey = "anthropic/reasoning_provider"
	protocolStopSequenceKey      = "anthropic/stop_sequence"
	protocolUsageKey             = "anthropic/usage"
	inlineDocumentDigestPrefix   = "urn:sha256:"
)

type protocolRequest struct {
	params    *sdkanthropic.MessageNewParams
	documents protocolDocumentSources
	discovery *messagesDiscovery
}

func mapProtocolRequest(defaults chat.Options, req *chat.Request, dialect Dialect) (*protocolRequest, error) {
	req, err := req.Resolve(defaults)
	if err != nil {
		return nil, fmt.Errorf("anthropic: request: %w", err)
	}
	if err = dialect.validateOptions(req.Options); err != nil {
		return nil, err
	}
	fields, err := extensionFields(req, dialect)
	if err != nil {
		return nil, err
	}
	options := req.Options
	fields = withSampling(fields, options)
	outputConfig, err := decodeOutputConfig(fields, protocolRequestExtensionKey(dialect.Provider))
	if err != nil {
		return nil, err
	}
	params := sdkanthropic.MessageNewParams{OutputConfig: outputConfig, Model: options.Model, MaxTokens: protocolDefaultMaxTokens}
	params.SetExtraFields(fields)
	if options.MaxOutputTokens != nil {
		params.MaxTokens = *options.MaxOutputTokens
	}
	if len(options.Stop) > 0 {
		params.StopSequences = slices.Clone(options.Stop)
	}
	if req.ToolChoice != nil {
		params.ToolChoice = mapProtocolToolChoice(*req.ToolChoice)
	}
	params.OutputConfig.Effort = sdkanthropic.OutputConfigEffort(options.ReasoningEffort)
	discovery, err := newMessagesDiscovery(req, dialect)
	if err != nil {
		return nil, err
	}
	mapper := protocolMessageMapper{provider: dialect.Provider, discovery: discovery}
	system, messages, err := mapper.mapMessages(req.Messages)
	if err != nil {
		return nil, err
	}
	params.System = append(params.System, system...)
	params.Messages = append(params.Messages, messages...)
	if err = mapProtocolOutputFormat(options.OutputFormat, dialect, &params); err != nil {
		return nil, err
	}
	tools, err := discovery.tools(req)
	if err != nil {
		return nil, err
	}
	params.Tools = append(params.Tools, tools...)
	return &protocolRequest{params: &params, documents: mapper.documents, discovery: discovery}, nil
}

func extensionFields(req *chat.Request, dialect Dialect) (map[string]any, error) {
	fields, err := dialect.nativeFields(req.Options.Extensions)
	if err != nil || dialect.PrepareRequest == nil {
		return fields, err
	}
	if fields == nil {
		fields = make(map[string]any)
	}
	if err = dialect.PrepareRequest(req, fields); err != nil {
		return nil, fmt.Errorf("anthropic: prepare %s request: %w", dialect.Provider, err)
	}
	return fields, rejectCoreOwnedFields(fields, protocolRequestExtensionKey(dialect.Provider))
}

func rejectCoreOwnedFields(fields map[string]any, extensionKey string) error {
	for _, name := range []string{requestFieldModel, requestFieldMessages, requestFieldSystem, requestFieldTools, requestFieldStream, requestFieldMaxTokens, requestFieldTemperature, requestFieldToolChoice, requestFieldTopK, requestFieldTopP, requestFieldStopSequences} {
		if _, exists := fields[name]; exists {
			return fmt.Errorf("anthropic: extension %q field %q: %w", extensionKey, name, metadata.ErrCoreOwnedField)
		}
	}
	return nil
}

func withSampling(fields map[string]any, options chat.Options) map[string]any {
	for _, sampling := range []struct {
		name  string
		value any
		set   bool
	}{
		{requestFieldTemperature, options.Temperature, options.Temperature != nil},
		{requestFieldTopK, options.TopK, options.TopK != nil},
		{requestFieldTopP, options.TopP, options.TopP != nil},
	} {
		if !sampling.set {
			continue
		}
		if fields == nil {
			fields = make(map[string]any)
		}
		fields[sampling.name] = sampling.value
	}
	return fields
}

func mapProtocolToolChoice(choice chat.ToolChoice) sdkanthropic.ToolChoiceUnionParam {
	disableParallel := param.Opt[bool]{}
	switch choice.Parallelism {
	case chat.ToolParallelismAllow:
		disableParallel = param.NewOpt(false)
	case chat.ToolParallelismSingle:
		disableParallel = param.NewOpt(true)
	}
	var mapped sdkanthropic.ToolChoiceUnionParam
	switch choice.Mode {
	case chat.ToolChoiceAuto:
		mapped.OfAuto = &sdkanthropic.ToolChoiceAutoParam{DisableParallelToolUse: disableParallel}
	case chat.ToolChoiceNone:
		none := sdkanthropic.NewToolChoiceNoneParam()
		mapped.OfNone = &none
	case chat.ToolChoiceRequired:
		mapped.OfAny = &sdkanthropic.ToolChoiceAnyParam{DisableParallelToolUse: disableParallel}
	case chat.ToolChoiceNamed:
		mapped = sdkanthropic.ToolChoiceParamOfTool(choice.Name)
		mapped.OfTool.DisableParallelToolUse = disableParallel
	}
	return mapped
}

func projectMessageInputTokenCount(params *sdkanthropic.MessageNewParams) (*sdkanthropic.MessageCountTokensParams, error) {
	encoded, err := jsonv2.Marshal(params)
	if err != nil {
		return nil, fmt.Errorf("anthropic: encode input token count request: %w", err)
	}
	var projected sdkanthropic.MessageCountTokensParams
	if err := jsonv2.Unmarshal(encoded, &projected); err != nil {
		return nil, fmt.Errorf("anthropic: project input token count request: %w", err)
	}
	projected.Messages = params.Messages
	projected.Model = params.Model
	projected.System.OfTextBlockArray = params.System
	projected.OutputConfig = params.OutputConfig
	if params.Tools != nil {
		projected.Tools = make([]sdkanthropic.MessageCountTokensToolUnionParam, len(params.Tools))
		for index, definition := range params.Tools {
			projected.Tools[index] = sdkanthropic.MessageCountTokensToolUnionParam(definition)
		}
	}
	return &projected, nil
}

func decodeOutputConfig(fields map[string]any, extensionKey string) (sdkanthropic.OutputConfigParam, error) {
	value, exists := fields[requestFieldOutputConfig]
	if !exists {
		return sdkanthropic.OutputConfigParam{}, nil
	}
	var extraFields map[string]any
	if object, ok := value.(map[string]any); ok {
		if _, exists := object[outputConfigFieldFormat]; exists {
			return sdkanthropic.OutputConfigParam{}, fmt.Errorf("anthropic: extension %q field %q.format belongs to options.output_format: %w", extensionKey, requestFieldOutputConfig, metadata.ErrCoreOwnedField)
		}
		if _, exists := object[outputConfigFieldEffort]; exists {
			return sdkanthropic.OutputConfigParam{}, fmt.Errorf("anthropic: extension %q field %q.effort belongs to options.reasoning_effort: %w", extensionKey, requestFieldOutputConfig, metadata.ErrCoreOwnedField)
		}
		extraFields = maps.Clone(object)
	}
	encoded, err := jsonv2.Marshal(value)
	if err != nil {
		return sdkanthropic.OutputConfigParam{}, fmt.Errorf("anthropic: extension %q field %q: %w", extensionKey, requestFieldOutputConfig, err)
	}
	var config sdkanthropic.OutputConfigParam
	if err := jsonv2.Unmarshal(encoded, &config); err != nil {
		return sdkanthropic.OutputConfigParam{}, fmt.Errorf("anthropic: extension %q field %q: %w", extensionKey, requestFieldOutputConfig, err)
	}
	if len(extraFields) > 0 {
		config.SetExtraFields(extraFields)
	}
	delete(fields, requestFieldOutputConfig)
	return config, nil
}

func mapProtocolOutputFormat(format *chat.OutputFormat, dialect Dialect, params *sdkanthropic.MessageNewParams) error {
	if format == nil || format.Type == chat.OutputFormatText {
		return nil
	}
	if !dialect.NativeJSONSchema || format.Type != chat.OutputFormatJSONSchema {
		return fmt.Errorf("%w: anthropic: %s Messages does not support %q", chat.ErrUnsupportedOutputFormat, dialect.Provider, format.Type)
	}
	schema, err := format.SchemaAs[metadata.Map]()
	if err != nil {
		return err
	}
	params.OutputConfig.Format = sdkanthropic.JSONOutputFormatParam{Schema: schema.RawValues()}
	return nil
}

type protocolMessageMapper struct {
	provider  string
	documents protocolDocumentSources
	discovery *messagesDiscovery
}

func (p *protocolMessageMapper) mapMessages(messages []chat.Message) ([]sdkanthropic.TextBlockParam, []sdkanthropic.MessageParam, error) {
	var system []sdkanthropic.TextBlockParam
	conversation := make([]sdkanthropic.MessageParam, 0, len(messages))
	for i := range messages {
		message := messages[i]
		switch message.Role {
		case chat.RoleSystem:
			for j := range message.Parts {
				system = append(system, sdkanthropic.TextBlockParam{Text: message.Parts[j].Text})
			}
		case chat.RoleUser:
			blocks, err := p.mapUserParts(message.Parts)
			if err != nil {
				return nil, nil, fmt.Errorf("anthropic: messages[%d]: %w", i, err)
			}
			conversation = append(conversation, sdkanthropic.NewUserMessage(blocks...))
		case chat.RoleAssistant:
			blocks, err := p.mapAssistant(message)
			if err != nil {
				return nil, nil, fmt.Errorf("anthropic: messages[%d]: %w", i, err)
			}
			conversation = append(conversation, sdkanthropic.NewAssistantMessage(blocks...))
		case chat.RoleTool:
			blocks := make([]sdkanthropic.ContentBlockParamUnion, 0, len(message.Parts))
			for j := range message.Parts {
				result := message.Parts[j].ToolResult
				block, err := p.mapToolResult(*result)
				if err != nil {
					return nil, nil, fmt.Errorf("anthropic: messages[%d].parts[%d]: %w", i, j, err)
				}
				blocks = append(blocks, block)
			}
			conversation = append(conversation, sdkanthropic.NewUserMessage(blocks...))
		default:
			return nil, nil, fmt.Errorf("anthropic: messages[%d]: unsupported role %q", i, message.Role)
		}
	}
	return system, conversation, p.discovery.finishRequest()
}

func (p *protocolMessageMapper) mapToolResult(result chat.ToolResult) (sdkanthropic.ContentBlockParamUnion, error) {
	if p.discovery != nil && p.discovery.mode == chat.ToolDiscoveryClient && result.Name == chat.ToolSearchName {
		return p.discovery.clientResult(result)
	}
	blocks := make([]sdkanthropic.ToolResultBlockParamContentUnion, 0, max(1, len(result.Output.Content)))
	if len(result.Output.Content) == 0 {
		blocks = append(blocks, sdkanthropic.ToolResultBlockParamContentUnion{
			OfText: &sdkanthropic.TextBlockParam{Text: string(result.Output.Details)},
		})
	} else {
		for index := range result.Output.Content {
			part := result.Output.Content[index]
			switch part.Kind {
			case content.Text:
				blocks = append(blocks, sdkanthropic.ToolResultBlockParamContentUnion{
					OfText: &sdkanthropic.TextBlockParam{Text: part.Text},
				})
			case content.Media:
				mapped, err := p.mapMedia(part.Media)
				if err != nil {
					return sdkanthropic.ContentBlockParamUnion{}, fmt.Errorf("tool output content[%d]: %w", index, err)
				}
				switch {
				case mapped.OfImage != nil:
					blocks = append(blocks, sdkanthropic.ToolResultBlockParamContentUnion{OfImage: mapped.OfImage})
				case mapped.OfDocument != nil:
					blocks = append(blocks, sdkanthropic.ToolResultBlockParamContentUnion{OfDocument: mapped.OfDocument})
				default:
					return sdkanthropic.ContentBlockParamUnion{}, fmt.Errorf("tool output content[%d]: unsupported mapped media", index)
				}
			default:
				return sdkanthropic.ContentBlockParamUnion{}, fmt.Errorf("tool output content[%d]: unsupported part %q", index, part.Kind)
			}
		}
	}
	return sdkanthropic.ContentBlockParamUnion{OfToolResult: &sdkanthropic.ToolResultBlockParam{
		ToolUseID: result.ID,
		IsError:   sdkanthropic.Bool(result.IsError),
		Content:   blocks,
	}}, nil
}

func (p *protocolMessageMapper) mapUserParts(parts []chat.Part) ([]sdkanthropic.ContentBlockParamUnion, error) {
	blocks := make([]sdkanthropic.ContentBlockParamUnion, 0, len(parts))
	for i := range parts {
		switch parts[i].Kind {
		case chat.PartText:
			if len(parts[i].Citations) != 0 {
				return nil, fmt.Errorf("%w: user text cannot carry Anthropic citations", errors.ErrUnsupported)
			}
			blocks = append(blocks, sdkanthropic.NewTextBlock(parts[i].Text))
		case chat.PartMedia:
			block, err := p.mapMedia(parts[i].Media)
			if err != nil {
				return nil, fmt.Errorf("parts[%d]: %w", i, err)
			}
			blocks = append(blocks, block)
		default:
			return nil, fmt.Errorf("parts[%d]: unsupported user part %q", i, parts[i].Kind)
		}
	}
	return blocks, nil
}

func (p *protocolMessageMapper) mapMedia(value *media.Media) (sdkanthropic.ContentBlockParamUnion, error) {
	mediaType := value.Type()
	if mediaType.TopLevel() == media.TopLevelImage {
		switch value.Source.Kind {
		case media.SourceBytes:
			data, bytesErr := value.Bytes()
			if bytesErr != nil {
				return sdkanthropic.ContentBlockParamUnion{}, bytesErr
			}
			return sdkanthropic.NewImageBlockBase64(string(mediaType), base64.StdEncoding.EncodeToString(data)), nil
		case media.SourceURI:
			uri, uriErr := value.URI()
			if uriErr != nil {
				return sdkanthropic.ContentBlockParamUnion{}, uriErr
			}
			return sdkanthropic.NewImageBlock(sdkanthropic.URLImageSourceParam{URL: uri}), nil
		default:
			return sdkanthropic.ContentBlockParamUnion{}, fmt.Errorf("image source %q is unsupported", value.Source.Kind)
		}
	}
	if mediaType == media.Type(constant.ValueOf[constant.ApplicationPDF]()) {
		var block sdkanthropic.ContentBlockParamUnion
		switch value.Source.Kind {
		case media.SourceBytes:
			data, bytesErr := value.Bytes()
			if bytesErr != nil {
				return sdkanthropic.ContentBlockParamUnion{}, bytesErr
			}
			block = sdkanthropic.NewDocumentBlock(sdkanthropic.Base64PDFSourceParam{Data: base64.StdEncoding.EncodeToString(data)})
		case media.SourceURI:
			uri, uriErr := value.URI()
			if uriErr != nil {
				return sdkanthropic.ContentBlockParamUnion{}, uriErr
			}
			block = sdkanthropic.NewDocumentBlock(sdkanthropic.URLPDFSourceParam{URL: uri})
		default:
			return sdkanthropic.ContentBlockParamUnion{}, fmt.Errorf("PDF source %q is unsupported", value.Source.Kind)
		}
		if value.Name != "" {
			block.OfDocument.Title = param.NewOpt(value.Name)
		}
		p.bindDocument(value)
		return block, nil
	}
	return sdkanthropic.ContentBlockParamUnion{}, fmt.Errorf("media MIME %q is unsupported", mediaType)
}

func (p *protocolMessageMapper) bindDocument(value *media.Media) {
	var source content.CitationSource
	switch {
	case value.Source.Kind == media.SourceURI:
		source = content.CitationSource{Kind: content.CitationSourceURI, Value: value.Source.URI}
	case value.ID != "":
		source = content.CitationSource{Kind: content.CitationSourceReference, Value: value.ID}
	default:
		digest := sha256.Sum256(value.Source.Bytes)
		source = content.CitationSource{Kind: content.CitationSourceURI, Value: fmt.Sprintf("%s%x", inlineDocumentDigestPrefix, digest)}
	}
	p.documents = append(p.documents, source)
}

func (p *protocolMessageMapper) mapAssistant(message chat.Message) ([]sdkanthropic.ContentBlockParamUnion, error) {
	if len(message.Parts) == 0 {
		return nil, errors.New("assistant metadata has no replayable Messages content")
	}
	blocks := make([]sdkanthropic.ContentBlockParamUnion, 0, len(message.Parts))
	for i := range message.Parts {
		block, include, err := p.mapAssistantPart(i, message.Parts[i])
		if err != nil {
			return nil, err
		}
		if include {
			blocks = append(blocks, block)
		}
	}
	return blocks, nil
}

func (p *protocolMessageMapper) mapAssistantPart(index int, part chat.Part) (sdkanthropic.ContentBlockParamUnion, bool, error) {
	switch part.Kind {
	case chat.PartText, chat.PartRefusal:
		return sdkanthropic.NewTextBlock(part.Text), true, nil
	case chat.PartReasoning:
		return mapProtocolReasoningPart(index, part, p.provider)
	case chat.PartToolCall:
		if err := p.discovery.bindClientCall(*part.ToolCall); err != nil {
			return sdkanthropic.ContentBlockParamUnion{}, false, err
		}
		return mapProtocolToolCall(*part.ToolCall), true, nil
	case chat.PartDiscovery:
		if part.Discovery.Provider != p.provider {
			return sdkanthropic.ContentBlockParamUnion{}, false, fmt.Errorf("parts[%d]: %w: discovery replay requires its original binding", index, errors.ErrUnsupported)
		}
		block, err := p.discovery.replay(part.Discovery)
		if err != nil {
			return sdkanthropic.ContentBlockParamUnion{}, false, fmt.Errorf("parts[%d]: %w", index, err)
		}
		return block, true, nil
	default:
		return sdkanthropic.ContentBlockParamUnion{}, false, fmt.Errorf("parts[%d]: unsupported assistant part %q", index, part.Kind)
	}
}

func mapProtocolReasoningPart(index int, part chat.Part, provider string) (sdkanthropic.ContentBlockParamUnion, bool, error) {
	kind, found, err := reasoningBlockKindFor(part, provider)
	if err != nil {
		return sdkanthropic.ContentBlockParamUnion{}, false, fmt.Errorf("parts[%d]: %w", index, err)
	}
	if !found {
		return sdkanthropic.ContentBlockParamUnion{}, false, nil
	}
	switch kind {
	case ReasoningBlockThinking:
		return sdkanthropic.NewThinkingBlock(string(part.ReasoningState), part.Text), true, nil
	case ReasoningBlockRedacted:
		return sdkanthropic.NewRedactedThinkingBlock(string(part.ReasoningState)), true, nil
	default:
		return sdkanthropic.ContentBlockParamUnion{}, false, fmt.Errorf("parts[%d].metadata[%q]: unknown kind %q", index, protocolReasoningKindKey, kind)
	}
}

func mapProtocolToolCall(call chat.ToolCall) sdkanthropic.ContentBlockParamUnion {
	return sdkanthropic.NewToolUseBlock(call.ID, json.RawMessage(call.Request().Input()), call.Name)
}

func mapProtocolTools(definitions []tool.Definition) ([]sdkanthropic.ToolUnionParam, error) {
	tools := make([]sdkanthropic.ToolUnionParam, 0, len(definitions))
	for i := range definitions {
		var encodedSchema metadata.Map
		if err := jsonv2.Unmarshal(definitions[i].InputSchema.JSON(), &encodedSchema); err != nil {
			return nil, fmt.Errorf("anthropic: tools[%d].input_schema: %w", i, err)
		}
		encodedSchema.Delete("type")
		declaration := sdkanthropic.ToolParam{
			Name:        definitions[i].Name,
			Description: param.NewOpt(definitions[i].Description),
			InputSchema: sdkanthropic.ToolInputSchemaParam{ExtraFields: encodedSchema.RawValues()},
		}
		tools = append(tools, sdkanthropic.ToolUnionParam{OfTool: &declaration})
	}
	return tools, nil
}
