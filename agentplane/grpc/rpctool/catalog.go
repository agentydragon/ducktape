package rpctool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/agentydragon/ducktape/agentplane/grpc/discovery"
	"github.com/agentydragon/ducktape/agentplane/proto/actionpb"
	"github.com/santhosh-tekuri/jsonschema/v6"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"
)

// Peer is a configured service, never an address supplied by a tool caller.
// Reflection uses the actor's own connection; the host provides per-call
// delegation when invoking a read.
type Peer struct {
	Group, CallerProfile string
	Service              protoreflect.FullName
	Conn                 grpc.ClientConnInterface
}

type Read struct {
	*Method
	Group, CallerProfile string
	peer                 *peer
	input                *jsonschema.Schema
}

// Matches checks a durable offer before combining its profile choices with
// the local route. An unavailable Actions catalog needs no matching offer.
func (r *Read) Matches(path, callerProfile string) bool {
	return path == r.Path && callerProfile == r.CallerProfile
}

type peer struct {
	Peer
	refresh sync.Mutex
	mu      sync.RWMutex
	files   *descriptorpb.FileDescriptorSet
	reads   map[string]*Read
}

type Catalog struct {
	peers map[string]*peer
}

// NewCatalog validates deployment settings before starting any goroutines.
func NewCatalog(peers []Peer) (*Catalog, error) {
	c := &Catalog{peers: make(map[string]*peer)}
	for _, p := range peers {
		if p.Group == "" || p.CallerProfile == "" || !p.Service.IsValid() || p.Conn == nil || c.peers[p.Group] != nil {
			return nil, fmt.Errorf("invalid or duplicate RPC peer %q", p.Group)
		}
		c.peers[p.Group] = &peer{Peer: p}
	}
	return c, nil
}

// Start refreshes independently, so a slow service can only delay its own tools.
func (c *Catalog) Start(ctx context.Context, report func(string, error)) {
	for _, p := range c.peers {
		go func() {
			ticker := time.NewTicker(30 * time.Second)
			defer ticker.Stop()
			for {
				call, cancel := context.WithTimeout(ctx, 5*time.Second)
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

// Refresh replaces one service snapshot or withdraws it on failure.
func (c *Catalog) Refresh(ctx context.Context, group string) error {
	p := c.peers[group]
	if p == nil {
		return fmt.Errorf("unknown read peer %q", group)
	}
	p.refresh.Lock()
	defer p.refresh.Unlock()
	files, err := discovery.Files(ctx, p.Conn, p.Service)
	if err == nil {
		err = p.install(files)
	}
	if err != nil {
		p.mu.Lock()
		p.files, p.reads = nil, nil
		p.mu.Unlock()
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
	if group := proto.GetExtension(svc.Options(), actionpb.E_ActionGroup).(string); group != p.Group {
		return fmt.Errorf("reflected group %q, configured %q", group, p.Group)
	}
	methods, err := Methods(svc)
	if err != nil {
		return err
	}
	reads := make(map[string]*Read)
	for _, m := range methods {
		if !m.Read {
			continue
		}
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
		reads[m.Name] = &Read{Method: m, Group: p.Group, CallerProfile: p.CallerProfile, peer: p, input: input}
	}
	p.mu.Lock()
	p.files, p.reads = files, reads
	p.mu.Unlock()
	return nil
}

// Reads returns immutable bindings. Hosts may retain them through tool dispatch.
func (c *Catalog) Reads() []*Read {
	var reads []*Read
	if c != nil {
		for _, p := range c.peers {
			p.mu.RLock()
			for _, r := range p.reads {
				reads = append(reads, r)
			}
			p.mu.RUnlock()
		}
	}
	return reads
}

func (r *Read) Call(ctx context.Context, raw json.RawMessage) (any, error) {
	var args any
	if json.Unmarshal(raw, &args) != nil || r.input.Validate(args) != nil {
		return nil, ErrInvalidArguments
	}
	if err := r.Validate(raw); err != nil {
		return nil, err
	}
	r.peer.mu.RLock()
	current := r.peer.reads[r.Name]
	r.peer.mu.RUnlock()
	if current != r {
		return nil, errors.New("RPC binding changed; refresh tools")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return r.Invoke(ctx, r.peer.Conn, raw)
}
