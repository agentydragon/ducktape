// Package environmentruntimeclient shares the per-RPC transport used to reach an environment's connected Environment
// Runtime.
package environmentruntimeclient

import (
	"context"
	"errors"
	"strings"
	"time"

	environmentruntimepb "github.com/agentydragon/ducktape/agentplane/env/runtime/control/environmentruntimepb"
	"github.com/agentydragon/ducktape/agentplane/grpc/bearer"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"google.golang.org/grpc/metadata"
)

// Config describes one call through the Environment Runtime proxy. Every call owns a fresh connection so
// the stable Service can select a ready proxy replica after a rollout.
type Config struct {
	TLS                    *peertls.ClientTLS
	Target                 string
	TokenFile              string
	Timeout                time.Duration
	EnvironmentUID         string
	ExpectedIncarnationUID string
}

// ExpandTarget fills the namespace placeholder in an Environment Runtime proxy target.
func ExpandTarget(template, namespace string) string {
	return strings.ReplaceAll(template, "{namespace}", namespace)
}

// WithClient supplies call with a per-call bearer.Dial connection, which never retries and reads the
// projected token again for each RPC, under a deadline of config.Timeout. The environment routing metadata
// is appended to the outgoing metadata already on ctx.
func WithClient(ctx context.Context, config Config, call func(context.Context, environmentruntimepb.EnvironmentRuntimeClient) error) error {
	if config.EnvironmentUID == "" {
		return errors.New("Environment Runtime proxy environment UID is required")
	}
	if call == nil {
		return errors.New("Environment Runtime proxy call is required")
	}
	conn, err := bearer.Dial(config.Target, config.TokenFile, config.Timeout, config.TLS)
	if err != nil {
		return err
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(ctx, config.Timeout)
	defer cancel()
	metadataPairs := []string{EnvironmentUIDMetadataKey, config.EnvironmentUID}
	if config.ExpectedIncarnationUID != "" {
		metadataPairs = append(metadataPairs, IncarnationUIDMetadataKey, config.ExpectedIncarnationUID)
	}
	ctx = metadata.AppendToOutgoingContext(ctx, metadataPairs...)
	return call(ctx, environmentruntimepb.NewEnvironmentRuntimeClient(conn))
}
