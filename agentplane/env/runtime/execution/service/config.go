// Package service owns Runtime's embedded execution adapter and supervised backend.
package service

import (
	"errors"
	"fmt"
	"path/filepath"

	"github.com/agentydragon/ducktape/agentplane/env/runtime/execution/backend"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/supervision"
)

// Config is immutable for a service lifetime. The environment owner supplies it;
// a different incarnation requires stopping and fencing this service first.
type Config struct {
	Transport                        backend.Transport
	CommandTimeouts                  supervision.CommandTimeouts
	MaxOpenConnections               int
	MaxOutstandingCallsPerConnection int

	Shell             *backend.Shell
	LegacyNamespace   string // Only used to reject conflicting legacy execution scopes.
	EnvironmentName   string
	EnvironmentUID    string
	IncarnationUID    string
	WorkingDirectory  string
	StateDir          string
	Binary            string
	CodexBinary       string
	ContainerSocket   string
	ExecutorURL       string
	Implementation    string
	Placement         string
	CommandSupervisor *supervision.Supervisor
	LimitsJSON        string
	Environment       map[string]string
	Owner             backend.Owner
	Readiness         backend.Readiness
	// ProcessHost binds native systemd work to Runtime's process finalizers.
	ProcessHost       *supervision.Host
	Supervisor        *supervision.Supervisor
	ProcessGeneration uint64
}

// Resolve supplies the executor's compatible default readiness windows and validates the
// complete configuration before it is handed to the service runtime.
func (c Config) Resolve() (Config, error) {
	readiness, err := c.Readiness.Resolve()
	if err != nil {
		return Config{}, err
	}
	c.Readiness = readiness
	c.Implementation, err = backend.ResolveImplementation(c.Implementation)
	if err != nil {
		return Config{}, err
	}
	if err := c.validate(); err != nil {
		return Config{}, err
	}
	return c, nil
}

func (c Config) validate() error {
	if c.Placement != backend.PlacementDirect && c.Placement != backend.PlacementSystemd {
		return errors.New("unknown command placement")
	}
	if c.Placement == backend.PlacementSystemd {
		if c.Owner != backend.OwnerSystemd || c.Implementation != backend.ImplementationNative || c.CommandSupervisor == nil {
			return errors.New("systemd command placement requires a native executor with a systemd owner and command supervisor")
		}
	} else if c.CommandSupervisor != nil {
		return errors.New("command supervisor requires systemd command placement")
	}
	if c.EnvironmentName == "" || c.EnvironmentUID == "" || c.IncarnationUID == "" {
		return errors.New("execution configuration requires Sandbox name, UID and incarnation UID")
	}
	if !filepath.IsAbs(c.StateDir) {
		return errors.New("execution state directory must be absolute")
	}
	if c.Implementation == backend.ImplementationCodex && c.LimitsJSON != "" {
		return errors.New("execution limits are configurable only for the native implementation")
	}
	if err := backend.ValidateURL(c.ExecutorURL); err != nil {
		return err
	}
	switch c.Owner {
	case backend.OwnerCompanion:
		if !filepath.IsAbs(c.ContainerSocket) || c.Supervisor != nil || c.Binary != "" || c.CodexBinary != "" || c.WorkingDirectory != "" {
			return errors.New("companion execution requires an absolute ownership socket; its process configuration belongs to the companion")
		}
	case backend.OwnerSystemd:
		if !filepath.IsAbs(c.binary()) || !filepath.IsAbs(c.WorkingDirectory) || c.ContainerSocket != "" {
			return errors.New("systemd executor requires an absolute binary and working directory and no companion socket")
		}
		if c.Supervisor == nil || c.ProcessHost == nil {
			return errors.New("systemd execution requires Runtime's reconciled scope and process host")
		}
	default:
		return fmt.Errorf("unknown executor owner %q", c.Owner)
	}
	return nil
}

func (c Config) binary() string {
	if c.Implementation == backend.ImplementationCodex {
		return c.CodexBinary
	}
	return c.Binary
}
