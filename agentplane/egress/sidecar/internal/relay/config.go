package relay

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"net"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/agentydragon/ducktape/agentplane/configfile"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener"
	"github.com/agentydragon/ducktape/agentplane/net/httpconnect"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/spiffe/go-spiffe/v2/spiffeid"
	"gopkg.in/yaml.v3"
)

const configFileEnv = "AGENTPLANE_EGRESS_SIDECAR_CONFIG_FILE"

type platformRouteMode string

const (
	platformRoutePlaintext  platformRouteMode = "plaintext"
	platformRouteTLSConnect platformRouteMode = "tls_connect"
)

type platformRouteTransportConfig interface {
	mode() platformRouteMode
}

type plaintextRouteTransportConfig struct{ TokenFile string }

func (plaintextRouteTransportConfig) mode() platformRouteMode { return platformRoutePlaintext }

type tlsConnectRouteTransportConfig struct{ ServerURI string }

func (tlsConnectRouteTransportConfig) mode() platformRouteMode { return platformRouteTLSConnect }

type platformRouteConfig struct {
	ServicePrefixes []string                     `yaml:"service_prefixes"`
	Upstream        string                       `yaml:"upstream"`
	Transport       platformRouteTransportConfig `yaml:"transport"`
}

type platformRoutesConfig struct {
	ListenAddress string                         `yaml:"listen_address"`
	Routes        map[string]platformRouteConfig `yaml:"routes"`
}

// UnmarshalYAML keeps route transport and its permitted fields as a sealed variant.
func (c *platformRouteConfig) UnmarshalYAML(node *yaml.Node) error {
	var raw struct {
		ServicePrefixes []string  `yaml:"service_prefixes"`
		Upstream        string    `yaml:"upstream"`
		Transport       yaml.Node `yaml:"transport"`
	}
	if err := decodeKnownFields(node, &raw); err != nil {
		return err
	}
	if raw.Transport.Kind == 0 {
		return errors.New("transport is required")
	}
	transport, err := decodePlatformRouteTransport(&raw.Transport)
	if err != nil {
		return fmt.Errorf("transport: %w", err)
	}
	*c = platformRouteConfig{ServicePrefixes: raw.ServicePrefixes, Upstream: raw.Upstream, Transport: transport}
	return nil
}

func decodePlatformRouteTransport(node *yaml.Node) (platformRouteTransportConfig, error) {
	var transport struct {
		Mode      platformRouteMode `yaml:"mode"`
		TokenFile yaml.Node         `yaml:"token_file"`
		ServerURI yaml.Node         `yaml:"server_uri"`
	}
	if err := decodeKnownFields(node, &transport); err != nil {
		return nil, err
	}
	switch transport.Mode {
	case platformRoutePlaintext:
		if transport.ServerURI.Kind != 0 {
			return nil, errors.New("plaintext route cannot set server_uri")
		}
		var tokenFile string
		if transport.TokenFile.Kind != 0 {
			var err error
			tokenFile, err = requiredYAMLString(&transport.TokenFile, "token_file")
			if err != nil {
				return nil, err
			}
		}
		return plaintextRouteTransportConfig{TokenFile: tokenFile}, nil
	case platformRouteTLSConnect:
		if transport.TokenFile.Kind != 0 {
			return nil, errors.New("TLS CONNECT route cannot set token_file")
		}
		serverURI, err := requiredYAMLString(&transport.ServerURI, "server_uri")
		if err != nil {
			return nil, err
		}
		return tlsConnectRouteTransportConfig{ServerURI: serverURI}, nil
	default:
		return nil, fmt.Errorf("unsupported platform route mode %q", transport.Mode)
	}
}

type proxyConfig struct {
	Address                        string
	SVID                           peertls.Config
	ConnectHandshakeTimeoutSeconds yamlInteger
	MaxConnectRefusalBodyBytes     yamlInteger
}

// UnmarshalYAML checks the deployed mode tags and decodes the single TLS/SPIFFE hop.
func (c *proxyConfig) UnmarshalYAML(node *yaml.Node) error {
	var raw struct {
		Address                        string       `yaml:"address"`
		ConnectHandshakeTimeoutSeconds *yamlInteger `yaml:"connect_handshake_timeout_seconds"`
		MaxConnectRefusalBodyBytes     *yamlInteger `yaml:"max_connect_refusal_body_bytes"`
		Transport                      *struct {
			Mode   string    `yaml:"mode"`
			CAFile yaml.Node `yaml:"ca_file"`
			Auth   *struct {
				Mode     string    `yaml:"mode"`
				CertFile yaml.Node `yaml:"cert_file"`
				KeyFile  yaml.Node `yaml:"key_file"`
			} `yaml:"auth"`
		} `yaml:"transport"`
	}
	// Existing sidecar settings files can omit these fields during the image rollout.
	// A null supplied by the file clears the pointer and fails validation.
	handshakeTimeout, refusalBodyLimit := yamlInteger(10), yamlInteger(64*1024)
	raw.ConnectHandshakeTimeoutSeconds = &handshakeTimeout
	raw.MaxConnectRefusalBodyBytes = &refusalBodyLimit
	if err := decodeKnownFields(node, &raw); err != nil {
		return err
	}
	if raw.Address == "" {
		return errors.New("proxy.address is required")
	}
	transport := raw.Transport
	if transport == nil {
		return errors.New("proxy.transport is required")
	}
	if transport.Mode != "tls" {
		return fmt.Errorf("proxy.transport.mode must be %q: %q", "tls", transport.Mode)
	}
	caFile, err := requiredYAMLString(&transport.CAFile, "proxy.transport.ca_file")
	if err != nil {
		return err
	}
	auth := transport.Auth
	if auth == nil {
		return errors.New("proxy.transport.auth is required")
	}
	if auth.Mode != listener.SPIFFE {
		return fmt.Errorf("proxy.transport.auth.mode must be %q: %q", listener.SPIFFE, auth.Mode)
	}
	certFile, err := requiredYAMLString(&auth.CertFile, "proxy.transport.auth.cert_file")
	if err != nil {
		return err
	}
	keyFile, err := requiredYAMLString(&auth.KeyFile, "proxy.transport.auth.key_file")
	if err != nil {
		return err
	}
	*c = proxyConfig{
		Address:                        raw.Address,
		SVID:                           peertls.Config{CAFile: caFile, CertFile: certFile, KeyFile: keyFile},
		ConnectHandshakeTimeoutSeconds: yamlIntegerValue(raw.ConnectHandshakeTimeoutSeconds),
		MaxConnectRefusalBodyBytes:     yamlIntegerValue(raw.MaxConnectRefusalBodyBytes),
	}
	return nil
}

func decodeKnownFields(node *yaml.Node, result any) error {
	var contents bytes.Buffer
	if err := yaml.NewEncoder(&contents).Encode(node); err != nil {
		return err
	}
	decoder := yaml.NewDecoder(&contents)
	decoder.KnownFields(true)
	return decoder.Decode(result)
}

func requiredYAMLString(node *yaml.Node, name string) (string, error) {
	if node.Kind == 0 {
		return "", fmt.Errorf("%s is required", name)
	}
	var value string
	if err := node.Decode(&value); err != nil {
		return "", fmt.Errorf("%s must be a string: %w", name, err)
	}
	if value == "" {
		return "", fmt.Errorf("%s must not be empty", name)
	}
	return value, nil
}

type config struct {
	Proxy                    proxyConfig                    `yaml:"proxy"`
	WorkloadRoutes           map[string]workloadRouteConfig `yaml:"workload_routes"`
	PlatformRoutes           *platformRoutesConfig          `yaml:"platform_routes"`
	ListenAddress            string                         `yaml:"listen_address"`
	ReadinessListenAddress   string                         `yaml:"readiness_listen_address"`
	ReadHeaderTimeoutSeconds yamlInteger                    `yaml:"-"`
	IdleTimeoutSeconds       yamlInteger                    `yaml:"-"`
}

// yamlInteger rejects fractional values that yaml.v3 would otherwise truncate.
type yamlInteger int64

func (value *yamlInteger) UnmarshalYAML(node *yaml.Node) error {
	if node.ShortTag() != "!!int" {
		return fmt.Errorf("line %d: expected a YAML integer", node.Line)
	}
	var number int64
	if err := node.Decode(&number); err != nil {
		return err
	}
	*value = yamlInteger(number)
	return nil
}

func yamlIntegerValue(value *yamlInteger) yamlInteger {
	if value == nil {
		return 0
	}
	return *value
}

func validateTimeoutSeconds(name string, seconds yamlInteger) error {
	const maxTimeoutSeconds = math.MaxInt64 / int64(time.Second)
	if seconds <= 0 || int64(seconds) > maxTimeoutSeconds {
		return fmt.Errorf("%s is required and must be in 1..%d", name, maxTimeoutSeconds)
	}
	return nil
}

// loadConfig reads the only settings source used by the process.
func loadConfig(path string) (config, error) {
	if path == "" {
		return config{}, fmt.Errorf("%s must name the YAML settings file", configFileEnv)
	}
	readHeaderTimeout, idleTimeout := yamlInteger(30), yamlInteger(120)
	raw := struct {
		config                   `yaml:",inline"`
		ReadHeaderTimeoutSeconds *yamlInteger `yaml:"read_header_timeout_seconds"`
		IdleTimeoutSeconds       *yamlInteger `yaml:"idle_timeout_seconds"`
	}{
		config: config{
			WorkloadRoutes:         map[string]workloadRouteConfig{},
			PlatformRoutes:         &platformRoutesConfig{Routes: map[string]platformRouteConfig{}},
			ListenAddress:          "127.0.0.1:3128",
			ReadinessListenAddress: "0.0.0.0:3129",
		},
		ReadHeaderTimeoutSeconds: &readHeaderTimeout,
		IdleTimeoutSeconds:       &idleTimeout,
	}
	if err := configfile.DecodeKnownFieldsFile(path, &raw); err != nil {
		return config{}, fmt.Errorf("%s: %w", path, err)
	}
	raw.config.ReadHeaderTimeoutSeconds = yamlIntegerValue(raw.ReadHeaderTimeoutSeconds)
	raw.config.IdleTimeoutSeconds = yamlIntegerValue(raw.IdleTimeoutSeconds)
	return raw.config, nil
}

func (c config) validate() error {
	if err := c.Proxy.validate(); err != nil {
		return err
	}
	if err := validateTimeoutSeconds("read_header_timeout_seconds", c.ReadHeaderTimeoutSeconds); err != nil {
		return err
	}
	if err := validateTimeoutSeconds("idle_timeout_seconds", c.IdleTimeoutSeconds); err != nil {
		return err
	}
	if c.ListenAddress == "" || c.ReadinessListenAddress == "" {
		return errors.New("listen_address and readiness_listen_address are required")
	}
	if c.PlatformRoutes == nil || c.PlatformRoutes.Routes == nil {
		return errors.New("platform_routes.routes must be an object")
	}
	if len(c.PlatformRoutes.Routes) > 0 && c.PlatformRoutes.ListenAddress == "" {
		return errors.New("platform_routes.listen_address is required when routes are configured")
	}
	seenPrefixes := map[string]string{}
	for name, route := range c.PlatformRoutes.Routes {
		if route.Upstream == "" || route.Transport == nil {
			return fmt.Errorf("platform route %q requires upstream and transport", name)
		}
		if len(route.ServicePrefixes) == 0 {
			return fmt.Errorf("platform route %q requires service_prefixes", name)
		}
		for _, prefix := range route.ServicePrefixes {
			if !validPlatformServicePrefix(prefix) {
				return fmt.Errorf("platform route %q has invalid service prefix %q", name, prefix)
			}
			if previous, exists := seenPrefixes[prefix]; exists {
				return fmt.Errorf("platform service prefix %q is claimed by routes %q and %q", prefix, previous, name)
			}
			seenPrefixes[prefix] = name
		}
		if err := validateAuthority(route.Upstream); err != nil {
			return fmt.Errorf("platform route %q upstream: %w", name, err)
		}
		switch routeTransport := route.Transport.(type) {
		case tlsConnectRouteTransportConfig:
			serverID, err := spiffeid.FromString(routeTransport.ServerURI)
			if err != nil || serverID.String() != routeTransport.ServerURI {
				return fmt.Errorf("platform route %q server_uri must be an exact SPIFFE ID: %q", name, routeTransport.ServerURI)
			}
		case plaintextRouteTransportConfig:
			if routeTransport.TokenFile != "" && !filepath.IsAbs(routeTransport.TokenFile) {
				return fmt.Errorf("platform route %q plaintext token_file must be an absolute path", name)
			}
		default:
			return fmt.Errorf("platform route %q has unsupported transport %T", name, route.Transport)
		}
	}
	if c.WorkloadRoutes == nil {
		return errors.New("workload_routes must be an object")
	}
	for authority, route := range c.WorkloadRoutes {
		if err := validateWorkloadRoute(authority, route); err != nil {
			return fmt.Errorf("workload route %q: %w", authority, err)
		}
		serverID, err := spiffeid.FromString(route.ServerURI)
		if err != nil || serverID.String() != route.ServerURI {
			return fmt.Errorf("workload route %q server_uri must be an exact SPIFFE ID: %q", authority, route.ServerURI)
		}
	}
	return nil
}

func validateAuthority(address string) error {
	if strings.ContainsAny(address, "/\\?#@ \t\r\n") {
		return fmt.Errorf("expected an exact host:port: %q", address)
	}
	host, port, err := net.SplitHostPort(address)
	if err != nil || host == "" {
		return fmt.Errorf("expected an exact host:port: %q", address)
	}
	number, err := strconv.Atoi(port)
	if err != nil || number < 1 || number > 65535 {
		return fmt.Errorf("port must be in 1..65535: %q", address)
	}
	return nil
}

func (p proxyConfig) validate() error {
	if err := validateAuthority(p.Address); err != nil {
		return fmt.Errorf("proxy.address: %w", err)
	}
	if err := validateTimeoutSeconds("proxy.connect_handshake_timeout_seconds", p.ConnectHandshakeTimeoutSeconds); err != nil {
		return err
	}
	if p.MaxConnectRefusalBodyBytes <= 0 || p.MaxConnectRefusalBodyBytes == math.MaxInt64 {
		return fmt.Errorf("proxy.max_connect_refusal_body_bytes is required and must be in 1..%d", math.MaxInt64-1)
	}
	for name, path := range map[string]string{
		"ca_file": p.SVID.CAFile, "cert_file": p.SVID.CertFile, "key_file": p.SVID.KeyFile,
	} {
		if path == "" || !filepath.IsAbs(path) {
			return fmt.Errorf("TLS proxy transport requires an absolute %s", name)
		}
	}
	return nil
}

func (p proxyConfig) connectLimits() httpconnect.Limits {
	return httpconnect.Limits{
		HandshakeTimeout:    time.Duration(p.ConnectHandshakeTimeoutSeconds) * time.Second,
		MaxRefusalBodyBytes: int64(p.MaxConnectRefusalBodyBytes),
	}
}
