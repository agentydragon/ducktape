package store

import identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"

// SessionExecution is the exact Identity incarnation a Session executes as.
type SessionExecution struct{ Identity *identitypb.Identity }
