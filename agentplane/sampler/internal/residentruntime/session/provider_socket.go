package session

import (
	"context"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/agentydragon/ducktape/agentplane/sampler/providers/responses"
	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
)

// socketHandshake is what a Responses WebSocket is opened with. A call may use the Driver's socket only when its
// handshake is the same.
type socketHandshake struct {
	connection    string
	baseURL       string
	authorization string
	headers       map[string]string
}

// newSocketHandshake attributes the socket to the Session alone and adds the route's extra headers, which an
// HTTP call would send itself.
func newSocketHandshake(model *samplerconfig.Model, connection *samplerconfig.Connection, attribution providerAttribution, extraHeaders map[string]string) (socketHandshake, error) {
	authorization, headers, err := sessionAuthorization(connection, attribution)
	if err != nil {
		return socketHandshake{}, err
	}
	for name, value := range extraHeaders {
		if _, exists := headers[strings.ToLower(name)]; exists {
			return socketHandshake{}, protocol.ErrInvalid
		}
		headers[name] = value
	}
	return socketHandshake{connection: model.GetConnection(), baseURL: connection.GetBaseUrl(), authorization: authorization, headers: headers}, nil
}

func (h socketHandshake) key() string {
	names := slices.Sorted(maps.Keys(h.headers))
	parts := []string{h.connection, h.baseURL, h.authorization}
	for _, name := range names {
		parts = append(parts, name, h.headers[name])
	}
	return strings.Join(parts, "\x00")
}

// providerSocket returns the Driver's Responses WebSocket for a call with handshake. It opens one when there is
// none, the handshake differs, or the socket broke or aged out; opened reports that. The continuation belongs to
// the socket that produced it, so replacing the socket drops it. Nil when the handshake fails. A new socket buffers
// messageBuffer received messages.
func (r *Driver) providerSocket(ctx context.Context, sessionID string, client *http.Client, handshake socketHandshake, messageBuffer int) (socket *responses.Socket, opened bool) {
	key := handshake.key()
	if r.socket != nil && r.socketKey == key && r.socket.Usable() {
		return r.socket, false
	}
	r.closeSocket()
	socket, err := responses.DialSocket(ctx, client, handshake.baseURL, handshake.authorization, handshake.headers, messageBuffer)
	if err != nil {
		slog.Warn("central sampler could not open a Responses WebSocket; this request goes over HTTP in full", "session_id", sessionID, "error", err)
		return nil, false
	}
	r.socket, r.socketKey = socket, key
	return socket, true
}

// closeSocket closes the Driver's socket and drops the continuation it holds.
func (r *Driver) closeSocket() {
	if r.socket != nil {
		r.socket.Close()
		r.socket, r.socketKey = nil, ""
	}
	r.continuation = nil
}
