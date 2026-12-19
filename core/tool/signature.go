package tool

import (
	jsonv2 "encoding/json/v2"
	"fmt"
	"reflect"

	"github.com/samber/lo"

	"github.com/Tangerg/scope/jsonschema"
	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

// Signature owns the typed codec and both of its schema projections.
// Input numbers decoded into any retain their spelling as json.Number. Custom
// decoders must be deterministic, bounded and free of external effects because
// admission uses the same decoder before execution. Admission of a typed input
// is that strict decode followed by the input's own Validate method when it
// declares one, so a request type states its domain rules once. Validate must
// explicitly return an InputRejection for model-correctable input; other errors
// are internal defects. Output bypasses the JSON
// codec to preserve media. Strings are text-only outputs and declare no Details
// schema; other values encode into Details under the reflected output schema.
// The declared output type selects the codec once, so interface values cannot
// change the advertised output contract at runtime.
type Signature[In, Out any] struct {
	input       jsonschema.Schema
	output      jsonschema.Schema
	outputCodec signatureOutputCodec
}

type signatureOutputCodec uint8

const (
	signatureJSONOutput signatureOutputCodec = iota
	signatureTextOutput
	signatureDirectOutput
)

func NewSignature[In, Out any]() (Signature[In, Out], error) {
	inputType := reflect.TypeFor[In]()
	if inputType.Kind() == reflect.Pointer {
		inputType = inputType.Elem()
	}
	if inputType.Kind() != reflect.Struct {
		return Signature[In, Out]{}, fmt.Errorf("%w: function input type %s must be a struct or pointer to struct", ErrInvalidTool, inputType)
	}
	input, err := jsonschema.For[In]()
	if err != nil {
		return Signature[In, Out]{}, err
	}
	signature := Signature[In, Out]{input: input, outputCodec: signatureJSONOutput}
	switch outputType := reflect.TypeFor[Out](); {
	case outputType == reflect.TypeFor[Output]():
		signature.outputCodec = signatureDirectOutput
	case outputType.Kind() == reflect.String:
		signature.outputCodec = signatureTextOutput
	default:
		output, err := jsonschema.For[Out]()
		if err != nil {
			return Signature[In, Out]{}, err
		}
		signature.output = output
	}
	return signature, nil
}

func (s Signature[In, Out]) InputSchema() jsonschema.Schema  { return s.input }
func (s Signature[In, Out]) OutputSchema() jsonschema.Schema { return s.output }

func (s Signature[In, Out]) Decode(invocation Invocation) (In, error) {
	if !s.input.Valid() {
		var zero In
		return zero, fmt.Errorf("%w: signature is zero", ErrInvalidTool)
	}
	return admitInput[In]([]byte(invocation.Arguments()))
}

func (Signature[In, Out]) InputValidator() func([]byte) error {
	return func(arguments []byte) error {
		_, err := admitInput[In](arguments)
		return err
	}
}

// validatingInput is the domain admission a typed input may declare beyond its
// schema. Either receiver kind is honored, so a type need not choose one for it.
type validatingInput interface{ Validate() error }

func admitInput[In any](arguments []byte) (In, error) {
	input, err := jsoncodec.Unmarshal[In](arguments)
	if err != nil {
		// Custom decoders may include private diagnostics in their error text.
		return input, rejectInput("arguments cannot be decoded into the tool's input type", err)
	}
	validator, declared := any(&input).(validatingInput)
	if !declared {
		validator, declared = any(input).(validatingInput)
	}
	if !declared {
		return input, nil
	}
	if lo.IsNil(validator) {
		return input, rejectInput("input must not be null", ErrInvalidRequest)
	}
	if validationErr := validator.Validate(); validationErr != nil {
		var zero In
		return zero, validationErr
	}
	return input, nil
}

func (s Signature[In, Out]) Encode(output Out) (Output, error) {
	if !s.input.Valid() {
		return Output{}, fmt.Errorf("%w: signature is zero", ErrInvalidTool)
	}
	switch s.outputCodec {
	case signatureDirectOutput:
		result := any(output).(Output)
		if err := result.Validate(); err != nil {
			return Output{}, err
		}
		return result.Clone(), nil
	case signatureTextOutput:
		result := NewTextOutput(reflect.ValueOf(output).String())
		if err := result.Validate(); err != nil {
			return Output{}, err
		}
		return result, nil
	}
	encoded, err := jsonv2.Marshal(output)
	if err != nil {
		return Output{}, err
	}
	result, err := NewJSONOutput(encoded)
	if err != nil {
		return Output{}, err
	}

	return result, nil
}
