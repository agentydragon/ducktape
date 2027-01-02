package session

import (
	"context"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/actions"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executor"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"
	samplersettings "github.com/agentydragon/ducktape/agentplane/sampler/internal/settings"
)

// CodeModeToolBinder binds the owning Session's Executor and Actions identity.
type CodeModeToolBinder struct {
	store   *sessionstore.Store
	actions *actions.Client
	budgets samplersettings.ToolBudgets
}

func NewCodeModeToolBinder(store *sessionstore.Store, actionClient *actions.Client, budgets samplersettings.ToolBudgets) *CodeModeToolBinder {
	return &CodeModeToolBinder{store: store, actions: actionClient, budgets: budgets}
}

func (b *CodeModeToolBinder) Bind(ctx context.Context, owner sessionstore.Owner, executor *executor.Executor) (*CodeMode, error) {
	code := &CodeMode{budgets: b.budgets, store: b.store, owner: owner}
	if executor != nil {
		code.invokeTool = executor.Invoke
		code.perCommandEnvironment = executor.PerCommandEnvironment()
	}
	if b.actions != nil {
		retained, err := b.store.GetSessionForConversation(ctx, owner)
		if err != nil {
			return nil, err
		}
		identity, err := retained.ExecutionIdentity()
		if err != nil {
			return nil, err
		}
		code.actions, err = b.actions.Bind(retained.ID, identity)
		if err != nil {
			return nil, err
		}
	}
	return code, nil
}
