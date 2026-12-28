package managed

import (
	"encoding/json"
	jsonv2 "encoding/json/v2"

	sdkmcp "github.com/Tangerg/go-sdk/mcp"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/mcp/internal/elicitation"
)

const formInputKey = "answer"

type formReply struct {
	action string
	answer run.Payload
}

func parseFormReply(responses sdkmcp.InputResponseMap) (formReply, error) {
	if len(responses) != 1 {
		return formReply{}, errArguments
	}
	reply, ok := responses[formInputKey].(*sdkmcp.ElicitResult)
	if !ok || reply == nil || !elicitation.ValidResponse(reply.Action, reply.Content != nil) {
		return formReply{}, errArguments
	}
	if reply.Content == nil {
		return formReply{action: reply.Action}, nil
	}
	for _, value := range reply.Content {
		switch value.(type) {
		case bool, string, json.Number:
		default:
			return formReply{}, errArguments
		}
	}
	content, err := jsonv2.Marshal(reply.Content, jsonv2.Deterministic(true))
	if err != nil {
		return formReply{}, errArguments
	}
	answer, err := run.ParsePayload(content)
	if err != nil {
		return formReply{}, errArguments
	}
	return formReply{action: elicitation.Accept, answer: answer}, nil
}

func (f formReply) rejection(pending bool) error {
	if !pending {
		return errContinuation
	}
	switch f.action {
	case elicitation.Decline:
		return rpc(CodeDeclined, "form declined; no answer was submitted")
	case elicitation.Cancel:
		return rpc(CodeCanceled, "form canceled; no answer was submitted")
	default:
		return errArguments
	}
}
