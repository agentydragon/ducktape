package executor

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync"

	"github.com/agentydragon/ducktape/agentplane/env/api/executorpb"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executor/transport"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/toolcontract"
)

// A target owns its transport and native handles. All targets use the same
// authenticated connection, owner lifetime and process-change notifications.
type targets struct {
	mu      sync.Mutex
	config  transport.Config
	byUID   map[string]*Executor
	stopped bool
	closed  bool
}

func (e *Executor) forEnvironment(ctx context.Context, uid string) (*Executor, error) {
	if strings.TrimSpace(uid) == "" {
		return nil, missingField("environment_uid")
	}
	targets := e.targets
	targets.mu.Lock()
	defer targets.mu.Unlock()
	if targets.closed {
		return nil, context.Canceled
	}
	if target := targets.byUID[uid]; target != nil {
		return target, nil
	}
	owner, err := e.owner.ForEnvironment(uid)
	if err != nil {
		return nil, err
	}
	incarnation, err := e.store.ExecutorIncarnation(ctx, owner)
	if err != nil {
		return nil, err
	}
	retained, err := e.store.ExecutorSessionToResume(ctx, owner)
	if err != nil {
		return nil, err
	}
	target := &Executor{
		store: e.store, owner: owner, budgets: e.budgets, codexPath: e.codexPath, inherit: e.inherit,
		environment: e.environment, processChanges: e.processChanges, processLocks: map[string]*sync.Mutex{},
		stopping: targets.stopped, targeted: true,
	}
	bindings := &storeBindings{store: e.store, owner: owner, workspacePrepared: &target.workspacePrepared}
	config := targets.config
	config.EnvironmentUID, config.InitialSessionID = uid, retained
	config.Scope = &executorpb.ExecutionScope{ExpectedIncarnationUid: incarnation, IdentityUid: config.Scope.IdentityUid}
	config.Bindings, config.Journal = bindings, bindings
	target.transport = transport.New(config)
	targets.byUID[uid] = target
	return target, nil
}

func (e *Executor) commandTarget(ctx context.Context, name string, arguments json.RawMessage) (*Executor, json.RawMessage, error) {
	if e.targets == nil {
		return e, arguments, nil
	}
	var input struct {
		EnvironmentUID string          `json:"environment_uid"`
		Patch          json.RawMessage `json:"patch"`
	}
	if err := decodeFunctionArguments(name, arguments, &input); err != nil {
		return nil, nil, err
	}
	if name == "apply_patch" {
		if input.Patch == nil {
			return nil, nil, missingField("patch")
		}
		arguments = input.Patch
	}
	target, err := e.forEnvironment(ctx, input.EnvironmentUID)
	return target, arguments, err
}

func (e *Executor) processTarget(ctx context.Context, uid *string) (*Executor, error) {
	// Setup scripts still belong to the fixed placement during this rollout.
	if uid == nil {
		return e, nil
	}
	if e.targets == nil {
		return nil, errors.New("targeted process on a fixed Session")
	}
	return e.forEnvironment(ctx, *uid)
}

// A targeted command never creates a directory or substitutes the fixed cwd.
func (e *Executor) commandDirectory(ctx context.Context) (string, error) {
	if !e.targeted {
		return e.cwd, nil
	}
	if _, err := operationValue(e.transport.EnsureSession(ctx)); err != nil {
		return "", err
	}
	root := e.transport.WorkspaceRoot()
	if !filepath.IsAbs(root) {
		return "", &toolcontract.Rejection{Message: "Environment did not report an absolute workspace root"}
	}
	return root, nil
}

func (t *targets) close() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.closed = true
	var err error
	for _, target := range t.byUID {
		err = errors.Join(err, target.close())
	}
	return err
}
