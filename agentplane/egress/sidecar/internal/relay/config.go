package relay

import (
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/agentydragon/ducktape/agentplane/egress/sidecar/sidecarconfig"
	"github.com/agentydragon/ducktape/agentplane/net/httpconnect"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/protosettings"
	"github.com/spiffe/go-spiffe/v2/spiffeid"
	"google.golang.org/protobuf/proto"
)

const (
	configFileEnv = "AGENTPLANE_EGRESS_SIDECAR_CONFIG_FILE"

	platformRoutePlaintext  = "plaintext"
	platformRouteTLSConnect = "tls_connect"
)

// loadConfig reads the only settings source used by the process and fills the listener defaults; validate checks
// the result.
func loadConfig(path string) (*sidecarconfig.Settings, error) {
	if path == "" {
		return nil, fmt.Errorf("%s must name the YAML settings file", configFileEnv)
	}
	settings := &sidecarconfig.Settings{}
	if err := protosettings.Decode(path, settings); err != nil {
		return nil, err
	}
	if settings.ListenAddress == nil {
		settings.ListenAddress = proto.String("127.0.0.1:3128")
	}
	if settings.ReadinessListenAddress == nil {
		settings.ReadinessListenAddress = proto.String("0.0.0.0:3129")
	}
	return settings, nil
}

// validate checks the schema's rules, then the address and SPIFFE ID shapes only Go's parsers define.
func validate(settings *sidecarconfig.Settings) error {
	if err := protosettings.Validate(settings); err != nil {
		return err
	}
	if err := validateAuthority(settings.GetProxy().GetAddress()); err != nil {
		return fmt.Errorf("proxy.address: %w", err)
	}
	if settings.PostgresListenAddress != nil {
		if err := validateListenAddress("postgres_listen_address", settings.GetPostgresListenAddress()); err != nil {
			return err
		}
	}
	for name, route := range settings.GetPlatformRoutes().GetRoutes() {
		if err := validateAuthority(route.GetUpstream()); err != nil {
			return fmt.Errorf("platform route %q upstream: %w", name, err)
		}
		if tlsConnect := routeTransport(route.GetTransport()).GetTlsConnect(); tlsConnect != nil {
			if err := validateSPIFFEID(tlsConnect.GetServerUri()); err != nil {
				return fmt.Errorf("platform route %q: %w", name, err)
			}
		}
	}
	for authority, route := range settings.GetWorkloadRoutes() {
		for _, address := range []string{authority, route.GetUpstream()} {
			if err := validateAuthority(address); err != nil {
				return fmt.Errorf("workload route %q address: %w", authority, err)
			}
		}
		if err := validateSPIFFEID(route.GetServerUri()); err != nil {
			return fmt.Errorf("workload route %q: %w", authority, err)
		}
	}
	return nil
}

// routeTransport is transport in its oneof form, converting the deprecated mode form; the schema refuses mixing them.
// CLEANUP(added 2026-12-17): return transport as is once RouteTransport.mode is reserved.
func routeTransport(transport *sidecarconfig.RouteTransport) *sidecarconfig.RouteTransport {
	switch transport.GetMode() {
	case platformRoutePlaintext:
		return &sidecarconfig.RouteTransport{Kind: &sidecarconfig.RouteTransport_Plaintext_{
			Plaintext: &sidecarconfig.RouteTransport_Plaintext{TokenFile: transport.TokenFile},
		}}
	case platformRouteTLSConnect:
		return &sidecarconfig.RouteTransport{Kind: &sidecarconfig.RouteTransport_TlsConnect_{
			TlsConnect: &sidecarconfig.RouteTransport_TlsConnect{ServerUri: transport.ServerUri},
		}}
	}
	return transport
}

func validateSPIFFEID(uri string) error {
	id, err := spiffeid.FromString(uri)
	if err != nil || id.String() != uri {
		return fmt.Errorf("server_uri must be an exact SPIFFE ID: %q", uri)
	}
	return nil
}

func validateListenAddress(name, address string) error {
	if fdText, inherited := strings.CutPrefix(address, "fd:"); inherited {
		fd, err := strconv.Atoi(fdText)
		if err == nil && fd >= 3 {
			return nil
		}
		return fmt.Errorf("%s must be a TCP host:port or inherited fd:N: %q", name, address)
	}
	host, port, err := net.SplitHostPort(address)
	if err != nil || host == "" {
		return fmt.Errorf("%s must be a TCP host:port: %q", name, address)
	}
	number, err := strconv.Atoi(port)
	if err != nil || number < 0 || number > 65535 {
		return fmt.Errorf("%s port must be in 0..65535: %q", name, address)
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

// proxySVID is the workload credential and proxy roots the hop's transport names.
func proxySVID(proxy *sidecarconfig.Proxy) peertls.Config {
	transport := proxy.GetTransport()
	return peertls.Config{
		CAFile: transport.GetCaFile(), CertFile: transport.GetAuth().GetCertFile(), KeyFile: transport.GetAuth().GetKeyFile(),
	}
}

func connectLimits(proxy *sidecarconfig.Proxy) httpconnect.Limits {
	return httpconnect.Limits{
		HandshakeTimeout:    protosettings.Duration(proxy.GetConnectHandshakeTimeout(), proxy.GetConnectHandshakeTimeoutSeconds(), time.Second),
		MaxRefusalBodyBytes: int64(proxy.GetMaxConnectRefusalBodyBytes()),
	}
}
