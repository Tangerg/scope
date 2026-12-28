package mcp

import (
	"context"

	sdkmcp "github.com/Tangerg/go-sdk/mcp"

	"github.com/Tangerg/scope/core/tool"
)

type sessionProgress struct {
	notify func(context.Context, *sdkmcp.ProgressNotificationParams) error
	token  any
}

func (s sessionProgress) ReportProgress(ctx context.Context, progress tool.Progress) error {
	return s.notify(ctx, &sdkmcp.ProgressNotificationParams{
		ProgressToken: s.token,
		Progress:      progress.Completed,
		Total:         progress.Total,
		Message:       progress.Message,
	})
}

func requestProgress(request *sdkmcp.CallToolRequest) tool.ProgressReporter {
	if request == nil || request.Session == nil || request.Params == nil {
		return nil
	}
	token := request.Params.GetProgressToken()
	if token == nil {
		return nil
	}
	return sessionProgress{notify: request.Session.NotifyProgress, token: token}
}
