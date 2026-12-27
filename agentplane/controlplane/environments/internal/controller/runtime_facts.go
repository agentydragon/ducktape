package sandboxcontroller

import (
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	environmentruntimestatepb "github.com/agentydragon/ducktape/agentplane/proto/environmentruntimestatepb"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
)

// QuiesceStage is directly observed Runtime quiesce progress.
type QuiesceStage uint8

const (
	QuiesceNone QuiesceStage = iota
	QuiesceDraining
	QuiesceFlushing
	QuiesceQuiesced
)

// EnvironmentRuntimeFacts are the current incarnation's directly observed facts.
type EnvironmentRuntimeFacts struct {
	Stage               QuiesceStage
	IdleSince           *time.Time
	SetupsRunning       bool
	AutosuspendBlockers []environmentapi.AutosuspendBlocker
}

// runtimeFactsFromProto validates a direct Runtime snapshot at the observation boundary.
func runtimeFactsFromProto(message *environmentruntimestatepb.EnvironmentRuntimeFacts) (EnvironmentRuntimeFacts, error) {
	var facts EnvironmentRuntimeFacts
	switch message.GetQuiesceStage() {
	case sessionpb.QuiesceStage_QUIESCE_STAGE_UNSPECIFIED:
	case sessionpb.QuiesceStage_QUIESCE_STAGE_DRAINING:
		facts.Stage = QuiesceDraining
	case sessionpb.QuiesceStage_QUIESCE_STAGE_FLUSHING:
		facts.Stage = QuiesceFlushing
	case sessionpb.QuiesceStage_QUIESCE_STAGE_QUIESCED:
		facts.Stage = QuiesceQuiesced
	default:
		return EnvironmentRuntimeFacts{}, fmt.Errorf("unknown Environment Runtime quiesce stage %d", message.GetQuiesceStage())
	}
	facts.SetupsRunning = message.GetSetupsRunning()
	if timestamp := message.GetIdleSince(); timestamp != nil {
		if err := timestamp.CheckValid(); err != nil {
			return EnvironmentRuntimeFacts{}, err
		}
		idleSince := timestamp.AsTime()
		facts.IdleSince = &idleSince
	}
	for _, blocker := range message.GetAutosuspendBlockers() {
		fact := environmentapi.AutosuspendBlocker{Reason: environmentapi.AutosuspendBlockerReason(blocker.GetReason())}
		if blocker.SessionId != nil {
			sessionID := blocker.GetSessionId()
			fact.SessionID = &sessionID
		}
		facts.AutosuspendBlockers = append(facts.AutosuspendBlockers, fact)
	}
	if err := environmentapi.ValidateAutosuspendBlockers(facts.AutosuspendBlockers); err != nil {
		return EnvironmentRuntimeFacts{}, err
	}
	return facts, nil
}
