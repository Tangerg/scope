package chatclient

import (
	"errors"
	"fmt"
	"strings"

	"github.com/Tangerg/scope/core/chat"
	corejsonschema "github.com/Tangerg/scope/jsonschema"
	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

// OutputCompletionError reports a response that did not stop naturally and so
// has no typed value. It unwraps to ErrInvalidOutput.
type OutputCompletionError struct {
	FinishReason chat.FinishReason
	Refusal      string
}

func (o *OutputCompletionError) Error() string {
	if o.Refusal != "" {
		return fmt.Sprintf("chatclient: output ended with %q: refusal: %s", o.FinishReason, o.Refusal)
	}
	return fmt.Sprintf("chatclient: output ended with %q", o.FinishReason)
}

func (*OutputCompletionError) Unwrap() error { return ErrInvalidOutput }

var (
	ErrInvalidOutputFormat = errors.New("chatclient: invalid output format")

	ErrInvalidOutput = errors.New("chatclient: invalid output")
)

// Format pairs the output format requested of the provider with the decoder of
// the response. Pass it to [Client.Output], or call Decode on a response
// obtained elsewhere.
type Format[T any] struct {
	contract chat.OutputFormat
	decoder  func([]byte) (T, error)
}

// Text requests plain text and returns it unchanged.
func Text() Format[string] {
	return Format[string]{
		contract: chat.OutputFormat{Type: chat.OutputFormatText},
		decoder:  func(raw []byte) (string, error) { return string(raw), nil },
	}
}

// JSON requests JSON output and rejects members that T does not declare. JSON
// and JSONSchema decode numbers into any as json.Number.
func JSON[T any]() Format[T] {
	return Format[T]{
		contract: chat.OutputFormat{Type: chat.OutputFormatJSON},
		decoder:  jsoncodec.Unmarshal[T],
	}
}

type JSONSchemaConfig struct {
	Name        string
	Description string
}

func JSONSchema[T any](config JSONSchemaConfig) (Format[T], error) {
	schema, err := corejsonschema.For[T]()
	if err != nil {
		return Format[T]{}, fmt.Errorf("%w: derive schema: %w", ErrInvalidOutputFormat, err)
	}
	contract := chat.OutputFormat{
		Type:        chat.OutputFormatJSONSchema,
		Name:        config.Name,
		Description: config.Description,
		Schema:      schema,
	}
	if err := contract.Validate(); err != nil {
		return Format[T]{}, fmt.Errorf("%w: %w", ErrInvalidOutputFormat, err)
	}
	return Format[T]{contract: contract, decoder: jsoncodec.Unmarshal[T]}, nil
}

// Contract returns the output format to request when the response goes to
// Decode.
func (f Format[T]) Contract() chat.OutputFormat { return f.contract }

func (f Format[T]) validate() error {
	if f.decoder == nil {
		return fmt.Errorf("%w: nil decoder", ErrInvalidOutputFormat)
	}
	return nil
}

// Decode applies the rules of [Client.Output] to a response obtained elsewhere.
func (f Format[T]) Decode(response *chat.Response) (T, error) {
	var zero T
	if err := f.validate(); err != nil {
		return zero, err
	}
	return f.decodeResponse(response)
}

func (f Format[T]) decodeResponse(response *chat.Response) (T, error) {
	var zero T
	if err := response.Validate(); err != nil {
		return zero, fmt.Errorf("%w: response: %w", ErrInvalidOutput, err)
	}
	text, err := f.completedText(response)
	if err != nil {
		return zero, err
	}
	return f.decodeText(text)
}

func (f Format[T]) completedText(output *chat.Response) (string, error) {
	var refusal strings.Builder
	var unsupported chat.PartKind
	if output.Message != nil {
		for _, part := range output.Message.Parts {
			switch part.Kind {
			case chat.PartRefusal:
				refusal.WriteString(part.Text)
			case chat.PartText, chat.PartReasoning:
			default:
				unsupported = part.Kind
			}
		}
	}
	if output.FinishReason != chat.FinishReasonStop || refusal.Len() != 0 {
		return "", &OutputCompletionError{FinishReason: output.FinishReason, Refusal: refusal.String()}
	}
	if unsupported != "" {
		return "", fmt.Errorf("%w: typed output cannot contain %q parts", ErrInvalidOutput, unsupported)
	}
	text := output.Text()
	if text == "" {
		return "", fmt.Errorf("%w: completed output contains no text", ErrInvalidOutput)
	}
	return text, nil
}

func (f Format[T]) decodeText(text string) (T, error) {
	raw := []byte(text)
	if f.contract.Type == chat.OutputFormatJSONSchema {
		if err := f.contract.Schema.Validate(raw); err != nil {
			var zero T
			return zero, fmt.Errorf("%w: decode: %w", ErrInvalidOutput, err)
		}
	}
	value, err := f.decoder(raw)
	if err != nil {
		var zero T
		return zero, fmt.Errorf("%w: decode: %w", ErrInvalidOutput, err)
	}
	return value, nil
}
