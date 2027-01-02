package rpctool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/agentydragon/ducktape/agentplane/grpc/discovery"
	"github.com/santhosh-tekuri/jsonschema/v6"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"
)

// Peer is a configured service, never an address supplied by a tool caller.
// Reflection uses the actor's own connection; the host provides per-call
// delegation when invoking a tool.
type Peer struct {
	Group   string
	Service protoreflect.FullName
	Conn    grpc.ClientConnInterface
	// RefreshInterval spaces reflection reads; RefreshTimeout bounds one. RequestTimeout bounds one tool call.
	RefreshInterval, RefreshTimeout, RequestTimeout time.Duration
}

type Tool struct {
	*Method
	Group string
	peer  *peer
	input *jsonschema.Schema
}

type peer struct {
	Peer
	refresh      sync.Mutex
	discovered   chan struct{}
	discoverOnce sync.Once
	mu           sync.RWMutex
	files        *descriptorpb.FileDescriptorSet
	tools        map[string]*Tool
}

type Catalog struct {
	peers map[string]*peer
}

// NewCatalog validates deployment settings before starting any goroutines.
func NewCatalog(peers []Peer) (*Catalog, error) {
	c := &Catalog{peers: make(map[string]*peer)}
	for _, p := range peers {
		if p.Group == "" || !p.Service.IsValid() || p.Conn == nil || c.peers[p.Group] != nil ||
			p.RefreshInterval <= 0 || p.RefreshTimeout <= 0 || p.RequestTimeout <= 0 {
			return nil, fmt.Errorf("invalid or duplicate RPC peer %q", p.Group)
		}
		c.peers[p.Group] = &peer{Peer: p, discovered: make(chan struct{})}
	}
	return c, nil
}

// Start refreshes independently, so a slow service can only delay its own tools.
func (c *Catalog) Start(ctx context.Context, report func(string, error)) {
	for _, p := range c.peers {
		go func() {
			ticker := time.NewTicker(p.RefreshInterval)
			defer ticker.Stop()
			for {
				call, cancel := context.WithTimeout(ctx, p.RefreshTimeout)
				err := c.Refresh(call, p.Group)
				cancel()
				if err != nil && ctx.Err() == nil {
					report(p.Group, err)
				}
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
				}
			}
		}()
	}
}

// WaitForDiscovery waits for the group's first successfully installed snapshot.
// An unconfigured group has no discovery to wait for.
func (c *Catalog) WaitForDiscovery(ctx context.Context, group string) error {
	p := c.peers[group]
	if p == nil {
		return nil
	}
	select {
	case <-p.discovered:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Refresh replaces one service snapshot or withdraws it on failure.
func (c *Catalog) Refresh(ctx context.Context, group string) error {
	p := c.peers[group]
	if p == nil {
		return fmt.Errorf("unknown tool peer %q", group)
	}
	p.refresh.Lock()
	defer p.refresh.Unlock()
	files, err := discovery.Files(ctx, p.Conn, p.Service)
	if err == nil {
		err = p.install(files)
	}
	if err != nil {
		p.mu.Lock()
		p.files, p.tools = nil, nil
		p.mu.Unlock()
	} else {
		p.discoverOnce.Do(func() { close(p.discovered) })
	}
	return err
}

func (p *peer) install(files *descriptorpb.FileDescriptorSet) error {
	// Single writer per peer. Reuse the validators and bound method pointers
	// across unchanged snapshots, including in-flight SDK tool definitions.
	if proto.Equal(files, p.files) && files != nil {
		return nil
	}
	svc, err := discovery.Resolve(files, p.Service)
	if err != nil {
		return err
	}
	methods, err := Methods(svc)
	if err != nil {
		return err
	}
	tools := make(map[string]*Tool)
	for _, m := range methods {
		// ProtoJSON accepts omitted tool fields and alternate field spellings.
		// Enforce the projected tool schema before decoding the wire message.
		var doc any
		if err := json.Unmarshal(m.Schema, &doc); err != nil {
			return err
		}
		compiler := jsonschema.NewCompiler()
		const uri = "urn:agentplane:rpc-input"
		if err := compiler.AddResource(uri, doc); err != nil {
			return err
		}
		input, err := compiler.Compile(uri)
		if err != nil {
			return err
		}
		tools[m.Name] = &Tool{Method: m, Group: p.Group, peer: p, input: input}
	}
	p.mu.Lock()
	p.files, p.tools = files, tools
	p.mu.Unlock()
	return nil
}

// Tools returns immutable bindings. Hosts may retain them through tool dispatch.
func (c *Catalog) Tools() []*Tool {
	var tools []*Tool
	if c != nil {
		for _, p := range c.peers {
			p.mu.RLock()
			for _, r := range p.tools {
				tools = append(tools, r)
			}
			p.mu.RUnlock()
		}
	}
	return tools
}

func (r *Tool) Call(ctx context.Context, raw json.RawMessage) (any, error) {
	var args any
	if err := json.Unmarshal(raw, &args); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidArguments, err)
	}
	if err := r.input.Validate(args); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidArguments, err)
	}
	if err := r.Validate(raw); err != nil {
		return nil, err
	}
	r.peer.mu.RLock()
	current := r.peer.tools[r.Name]
	r.peer.mu.RUnlock()
	if current != r {
		return nil, errors.New("RPC binding changed; refresh tools")
	}
	ctx, cancel := context.WithTimeout(ctx, r.peer.RequestTimeout)
	defer cancel()
	return r.Invoke(ctx, r.peer.Conn, raw)
}
