package bedrock

import (
	"errors"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime/types"

	corechat "github.com/Tangerg/scope/core/chat"
)

func textDeltaEvent(text string) types.ConverseStreamOutput {
	return &types.ConverseStreamOutputMemberContentBlockDelta{
		Value: types.ContentBlockDeltaEvent{
			ContentBlockIndex: aws.Int32(0),
			Delta:             &types.ContentBlockDeltaMemberText{Value: text},
		},
	}
}

func messageStopEvent(reason types.StopReason) types.ConverseStreamOutput {
	return &types.ConverseStreamOutputMemberMessageStop{
		Value: types.MessageStopEvent{StopReason: reason},
	}
}

func TestChunkAccumulatorTracksTerminalEvent(t *testing.T) {
	t.Parallel()

	accumulator := newStartedConverseStream(t, "model")
	if _, _, err := accumulator.add(textDeltaEvent("half")); err != nil {
		t.Fatalf("add(text) = %v, want nil", err)
	}
	if accumulator.terminated() {
		t.Fatal("terminated() = true after a content delta, want false")
	}

	if _, _, err := accumulator.add(blockStopEvent(0)); err != nil {
		t.Fatal(err)
	}
	response, include, err := accumulator.add(messageStopEvent(types.StopReasonEndTurn))
	if err != nil || !include {
		t.Fatalf("add(messageStop) = (%v, %t), want (nil, true)", err, include)
	}
	if response.FinishReason != "" {
		t.Fatalf("FinishReason = %q on the messageStop delta, want it held for the terminal delta",
			response.FinishReason)
	}
	if !accumulator.terminated() {
		t.Fatal("terminated() = false after messageStop, want true")
	}

	terminal, err := accumulator.complete(response)
	if err != nil {
		t.Fatalf("complete() = %v, want nil", err)
	}
	if terminal.FinishReason != corechat.FinishReasonStop || terminal.Metadata.NativeFinishReason != string(types.StopReasonEndTurn) {
		t.Fatalf("FinishReason = %q (native %q), want %q", terminal.FinishReason, terminal.Metadata.NativeFinishReason, corechat.FinishReasonStop)
	}
}

func TestCompleteRefusesAStreamThatNeverFinished(t *testing.T) {
	t.Parallel()

	accumulator := newStartedConverseStream(t, "model")
	delta, _, err := accumulator.add(textDeltaEvent("half"))
	if err != nil {
		t.Fatalf("add(text) = %v, want nil", err)
	}
	if _, err := accumulator.complete(delta); err == nil {
		t.Fatal("complete() = nil error, want a missing-terminal error")
	}
	if _, err := accumulator.complete(nil); err == nil {
		t.Fatal("complete(nil) = nil error, want a missing-terminal error")
	}
}

func TestChunkAccumulatorRejectsContentAfterMessageStop(t *testing.T) {
	for name, event := range map[string]types.ConverseStreamOutput{
		"start": &types.ConverseStreamOutputMemberContentBlockStart{Value: types.ContentBlockStartEvent{}},
		"delta": textDeltaEvent("late content"),
		"stop":  messageStopEvent(types.StopReasonMaxTokens),
	} {
		t.Run(name, func(t *testing.T) {
			accumulator := newStartedConverseStream(t, "model")
			if _, _, err := accumulator.add(messageStopEvent(types.StopReasonEndTurn)); err != nil {
				t.Fatal(err)
			}
			if _, _, err := accumulator.add(event); !errors.Is(err, corechat.ErrInvalidResponse) {
				t.Fatalf("%s after messageStop = %v, want ErrInvalidResponse", name, err)
			}
		})
	}
}
