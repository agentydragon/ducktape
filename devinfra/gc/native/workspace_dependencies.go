package main

// workspaceDisposition describes whether dependents may proceed in this run.
// Preview includes eligible worktrees. Prune requires a completed removal.
type workspaceDisposition uint8

const (
	workspaceRetained workspaceDisposition = iota
	worktreeReleased
	cloneReleased
)

type workspaceResolved struct {
	path        string
	disposition workspaceDisposition
}

func (workspaceResolved) gitEvent() {}

// A coordinator owns the scheduler. Callbacks run synchronously on that
// coordinator and enqueue eligible work in its bounded worker pools.
type workspaceDependencies struct {
	resolved map[string]workspaceDisposition
	waiting  map[string][]func(workspaceDisposition)
}

func newWorkspaceDependencies() *workspaceDependencies {
	return &workspaceDependencies{make(map[string]workspaceDisposition), make(map[string][]func(workspaceDisposition))}
}

// afterAll dispatches when every checkout releases, or as soon as one stays.
// It returns true if the caller is still waiting, e.g. to report a provisional finding.
func (s *workspaceDependencies) afterAll(paths []string, dispatch func(workspaceDisposition)) bool {
	remaining := len(paths)
	if remaining == 0 {
		dispatch(worktreeReleased)
		return false
	}
	observe := func(outcome workspaceDisposition) {
		if remaining == 0 {
			return
		}
		remaining--
		if outcome == workspaceRetained || remaining == 0 {
			remaining = 0
			dispatch(outcome)
		}
	}
	for _, path := range paths {
		if outcome, ok := s.resolved[path]; ok {
			observe(outcome)
			if remaining == 0 {
				break
			}
		} else {
			s.waiting[path] = append(s.waiting[path], observe)
		}
	}
	return remaining != 0
}

func (s *workspaceDependencies) resolve(event workspaceResolved) {
	s.resolved[event.path] = event.disposition
	for _, observe := range s.waiting[event.path] {
		observe(event.disposition)
	}
	delete(s.waiting, event.path)
}
