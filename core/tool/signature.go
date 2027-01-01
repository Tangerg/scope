package tool

import (
	jsonv2 "encoding/json/v2"
	"fmt"
	"reflect"

	"github.com/samber/lo"

	"github.com/Tangerg/scope/jsonschema"
	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

// Signature decodes the input of a tool and encodes its output, with schemas
// derived from both types.
//
// Decoding is strict and keeps numbers in any as json.Number. It then calls the
// input's Validate method, if there is one, under the rules of
// [InputValidatingTool]. The same rules hold for a custom decoder.
//
// An [Output] passes through unchanged, a string becomes text, and any other
// type becomes Details.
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

// Decode reads arguments in the input type's JSON spelling. The caller
// checks the advertised schema before translating any field names.
// Only an [InputRejection] may be shown to the model.
func (s Signature[In, Out]) Decode(arguments []byte) (input In, err error) {
	if !s.input.Valid() {
		return input, fmt.Errorf("%w: signature is zero", ErrInvalidTool)
	}
	defer sealValidation(&err)
	return admitInput[In](arguments)
}

func (Signature[In, Out]) InputValidator() func([]byte) error {
	return func(arguments []byte) error {
		_, err := admitInput[In](arguments)
		return err
	}
}

type validatingInput interface{ Validate() error }

func admitInput[In any](arguments []byte) (In, error) {
	input, err := jsoncodec.Unmarshal[In](arguments)
	if err != nil {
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
		return Output{}, fmt.Errorf("tool: encode function result: %w", err)
	}
	return NewJSONOutput(encoded)
}
