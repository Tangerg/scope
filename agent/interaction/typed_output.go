package interaction

import (
	"errors"
	"fmt"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/chatclient"
)

const outputFormatFeedback = "Return a complete value that conforms to the requested output format."

// OutputContract binds a model request format to the decoder that admits
// completions. Its zero value leaves format selection to the input.
type OutputContract struct {
	format *chat.OutputFormat
	check  func(*chat.Response) error
}

// TypedOutput fixes format for every model call, including prepared requests
// and retries. Invalid values prompt correction within MaxModelCalls. Provider
// refusals and incomplete responses are terminal. Decode a successful
// ModelResponse with the same format to obtain T.
func TypedOutput[T any](format chatclient.Format[T]) OutputContract {
	return OutputContract{
		format: new(format.Contract()),
		check: func(response *chat.Response) error {
			_, err := format.Decode(response)
			return err
		},
	}
}

func (o OutputContract) admit(input Input) error {
	if o.format != nil && input.Options.OutputFormat != nil {
		return fmt.Errorf("%w: the program supplies the output format", ErrInvalidInput)
	}
	return nil
}

func (o OutputContract) project(input Input) Input {
	if o.format != nil {
		input.Options.OutputFormat = o.format
	}
	return input
}

func (o OutputContract) decide(response *chat.Response) (CompletionDecision, error) {
	if o.format == nil {
		return AcceptCompletion(), nil
	}
	if response == nil {
		return CompletionDecision{}, fmt.Errorf("%w: typed output requires a model response", ErrInvalidModelResponse)
	}
	if err := o.check(response); err != nil {
		if _, outcome := errors.AsType[*chatclient.OutputCompletionError](err); outcome || !errors.Is(err, chatclient.ErrInvalidOutput) {
			return CompletionDecision{}, err
		}
		return RejectCompletion(outputFormatFeedback)
	}
	return AcceptCompletion(), nil
}
