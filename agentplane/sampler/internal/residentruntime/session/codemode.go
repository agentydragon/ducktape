package session

import (
	"context"
	"encoding/json"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/actions"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/intentrecord"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"
	samplersettings "github.com/agentydragon/ducktape/agentplane/sampler/internal/settings"
)

type CodeMode struct {
	budgets          samplersettings.ToolBudgets
	store            *sessionstore.Store
	owner            sessionstore.Owner
	invokeTool       func(context.Context, string, json.RawMessage) (any, error)
	actions          *actions.Session
	settleWorkerTool func(context.Context, string, *intentrecord.ToolResult, json.RawMessage, string) error
}

type execPreparationError struct{ cause error }

func (e *execPreparationError) Error() string {
	return "Error: JavaScript was not executed because tool preparation failed: " + e.cause.Error()
}
