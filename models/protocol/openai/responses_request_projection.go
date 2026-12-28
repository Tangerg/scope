package openai

import (
	"errors"
	"fmt"
	"maps"
	"slices"

	sdkopenai "github.com/openai/openai-go/v4"
	"github.com/openai/openai-go/v4/packages/param"
	"github.com/openai/openai-go/v4/responses"
	"github.com/openai/openai-go/v4/shared"

	"github.com/Tangerg/scope/core/chat"
)

type responsesRequestProjection struct {
	request   *chat.Request
	dialect   ResponsesDialect
	native    responses.ResponseNewParams
	discovery *responsesDiscovery
}

func newResponsesRequestProjection(request *chat.Request, defaults chat.Options, dialect ResponsesDialect) (*responsesRequestProjection, error) {
	request, err := request.Resolve(defaults)
	if err != nil {
		return nil, fmt.Errorf("openai: responses: request: %w", err)
	}
	if err = dialect.validateOptions(request.Options); err != nil {
		return nil, err
	}
	native, err := dialect.requestExtension(request.Options.Extensions)
	if err != nil {
		return nil, err
	}
	discovery, err := newResponsesDiscovery(request, dialect.Provider)
	if err != nil {
		return nil, err
	}
	return &responsesRequestProjection{request: request, dialect: dialect, native: native, discovery: discovery}, nil
}

func (r *responsesRequestProjection) project() (*responses.ResponseNewParams, error) {
	if err := r.projectOptions(); err != nil {
		return nil, err
	}
	if err := r.projectToolChoice(); err != nil {
		return nil, err
	}
	items, err := mapResponsesInput(r.request.Messages, responsesReasoningCodec{provider: r.dialect.Provider}, r.discovery)
	if err != nil {
		return nil, err
	}
	r.native.Input.OfInputItemList = items
	r.native.Tools, err = r.discovery.tools(r.request)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(r.native.Include, responses.ResponseIncludableReasoningEncryptedContent) {
		r.native.Include = append(r.native.Include, responses.ResponseIncludableReasoningEncryptedContent)
	}
	if r.discovery != nil {
		if choice := r.request.ToolChoice; choice != nil && choice.Parallelism == chat.ToolParallelismAllow {
			return nil, fmt.Errorf("%w: native tool search requires ordered tool calls", chat.ErrInvalidRequest)
		}
		r.native.ParallelToolCalls = sdkopenai.Bool(false)
	}
	if err := r.projectDialect(); err != nil {
		return nil, err
	}
	return &r.native, nil
}

func (r *responsesRequestProjection) projectOptions() error {
	options := r.request.Options
	r.native.Model = shared.ResponsesModel(options.Model)
	if options.MaxOutputTokens != nil {
		r.native.MaxOutputTokens = sdkopenai.Int(*options.MaxOutputTokens)
	}
	if options.Temperature != nil {
		r.native.Temperature = sdkopenai.Float(*options.Temperature)
	}
	if options.TopP != nil {
		r.native.TopP = sdkopenai.Float(*options.TopP)
	}
	r.native.Reasoning.Effort = sdkopenai.ReasoningEffort(options.ReasoningEffort)
	if options.OutputFormat != nil {
		format, err := mapResponsesOutputFormat(options.OutputFormat)
		if err != nil {
			return err
		}
		r.native.Text.Format = format
	}
	return nil
}

func (r *responsesRequestProjection) projectToolChoice() error {
	choice := r.request.ToolChoice
	if choice == nil {
		return nil
	}
	switch choice.Mode {
	case chat.ToolChoiceAuto:
		r.native.ToolChoice.OfToolChoiceMode = sdkopenai.Opt(responses.ToolChoiceOptionsAuto)
	case chat.ToolChoiceNone:
		r.native.ToolChoice.OfToolChoiceMode = sdkopenai.Opt(responses.ToolChoiceOptionsNone)
	case chat.ToolChoiceRequired:
		r.native.ToolChoice.OfToolChoiceMode = sdkopenai.Opt(responses.ToolChoiceOptionsRequired)
	case chat.ToolChoiceNamed:
		if r.discovery != nil {
			if r.discovery.mode == chat.ToolDiscoveryClient && choice.Name == chat.ToolSearchName {
				return fmt.Errorf("%w: openai: responses: forced choice of native tool search", errors.ErrUnsupported)
			}
			if r.discovery.offers[choice.Name].namespace != "" {
				return fmt.Errorf("%w: openai: responses: forced choice of a namespaced tool", errors.ErrUnsupported)
			}
		}
		r.native.ToolChoice.OfFunctionTool = &responses.ToolChoiceFunctionParam{Name: choice.Name}
	}
	switch choice.Parallelism {
	case chat.ToolParallelismAllow:
		r.native.ParallelToolCalls = sdkopenai.Bool(true)
	case chat.ToolParallelismSingle:
		r.native.ParallelToolCalls = sdkopenai.Bool(false)
	}
	return nil
}

func (r *responsesRequestProjection) projectDialect() error {
	if r.dialect.PrepareRequest == nil {
		return nil
	}
	compatible := &CompatibleResponsesRequest{extraFields: maps.Clone(r.native.ExtraFields())}
	for _, include := range r.native.Include {
		compatible.Include = append(compatible.Include, string(include))
	}
	if r.native.Store.Valid() {
		compatible.Store = new(r.native.Store.Value)
	}
	if err := r.dialect.PrepareRequest(r.request, compatible); err != nil {
		return err
	}
	if err := compatible.Validate(); err != nil {
		return err
	}
	r.native.Include = nil
	for _, include := range compatible.Include {
		r.native.Include = append(r.native.Include, responses.ResponseIncludable(include))
	}
	r.native.Store = param.Opt[bool]{}
	if compatible.Store != nil {
		r.native.Store = sdkopenai.Bool(*compatible.Store)
	}
	if compatible.BuiltInTools != nil && r.native.Tools == nil {
		r.native.Tools = make([]responses.ToolUnionParam, 0, len(compatible.BuiltInTools))
	}
	for _, raw := range compatible.BuiltInTools {
		r.native.Tools = append(r.native.Tools, param.Override[responses.ToolUnionParam](raw))
	}
	r.native.SetExtraFields(compatible.extraFields)
	return nil
}
