package runtimeproxy

import (
	"sync"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/runtimeproxy/forwarding"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const runtimeConnectionUnavailable = "Environment Runtime connection is not available on this replica"

// connections is this replica's table of authenticated Runtime observations.
type connections struct {
	mu    sync.RWMutex
	local map[string]*forwarding.Connection
}

func newConnections() *connections {
	return &connections{local: make(map[string]*forwarding.Connection)}
}

func (c *connections) accept(connection *forwarding.Connection) {
	c.mu.Lock()
	previous := c.local[connection.Identity.Uid]
	c.local[connection.Identity.Uid] = connection
	c.mu.Unlock()
	if previous != nil {
		previous.End(forwarding.ErrSuperseded)
	}
}

func (c *connections) remove(connection *forwarding.Connection, err error) {
	c.mu.Lock()
	if c.local[connection.Identity.Uid] == connection {
		delete(c.local, connection.Identity.Uid)
	}
	c.mu.Unlock()
	connection.End(err)
}

func (c *connections) holder(environmentUID string) (*forwarding.Connection, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	connection := c.local[environmentUID]
	if connection == nil {
		return nil, status.Error(codes.Unavailable, runtimeConnectionUnavailable)
	}
	select {
	case <-connection.Ended:
		return nil, connection.Err()
	default:
		return connection, nil
	}
}
