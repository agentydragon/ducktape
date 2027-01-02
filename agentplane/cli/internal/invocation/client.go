package invocation

import (
	"context"
	"crypto/tls"
	"fmt"
	"maps"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"buf.build/go/protovalidate"
	"github.com/agentydragon/ducktape/agentplane/cli/cliconfig"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/grpc/rpcdeadline"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// parseServiceURL validates a configured service endpoint without including its credential in errors.
func parseServiceURL(base, variable string) (*url.URL, error) {
	parsed, err := url.Parse(base)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" ||
		parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, UsageFailure("%s must be an http(s) base URL without credentials, query or fragment", variable)
	}
	return parsed, nil
}

// grpcTarget preserves the configured HTTP(S) origin's default port. grpc.NewClient's passthrough
// resolver otherwise treats a bare host as port 443 even when the URL says http.
func grpcTarget(parsed *url.URL, variable string) (string, error) {
	if strings.HasSuffix(parsed.Host, ":") {
		return "", UsageFailure("%s must not have an empty port", variable)
	}
	host := parsed.Hostname()
	if host == "" {
		return "", UsageFailure("%s must include a host", variable)
	}
	port := parsed.Port()
	if port == "" {
		if parsed.Scheme == "http" {
			port = "80"
		} else {
			port = "443"
		}
	} else {
		portNumber, err := strconv.Atoi(port)
		if err != nil || portNumber < 1 || portNumber > 65535 {
			return "", UsageFailure("%s has invalid port %q", variable, port)
		}
		port = strconv.Itoa(portNumber)
	}
	return net.JoinHostPort(host, port), nil
}

type bearerCredential string

func (c bearerCredential) GetRequestMetadata(context.Context, ...string) (map[string]string, error) {
	return map[string]string{"authorization": "Bearer " + string(c)}, nil
}

func (bearerCredential) RequireTransportSecurity() bool { return false }

// RPCServicesVariable holds the services the CLI calls: an agentplane.cli.config.RpcServices in ProtoJSON.
const RPCServicesVariable = "AGENTPLANE_RPC_SERVICES"

// RPCTroubleshootingGuide is the published guide for RPC routing and authentication.
const RPCTroubleshootingGuide = "/platform/rpc_troubleshooting.md"

func (a *Invocation) bearerFor(name string) string {
	return a.getenv("AGENTPLANE_" + strings.ToUpper(name) + "_CREDENTIAL")
}

func (a *Invocation) redactBearers(message string, services map[string]*cliconfig.RpcService) string {
	var credentials []string
	for name := range services {
		if credential := a.bearerFor(name); credential != "" {
			credentials = append(credentials, credential)
		}
	}
	// A service can echo a bearer in its refusal. Redact longer values first if they overlap.
	slices.SortFunc(credentials, func(left, right string) int { return len(right) - len(left) })
	if len(credentials) != 0 {
		replacements := make([]string, 0, 2*len(credentials))
		for _, credential := range credentials {
			replacements = append(replacements, credential, "[redacted]")
		}
		message = strings.NewReplacer(replacements...).Replace(message)
	}
	return message
}

func (a *Invocation) routeDiagnostic(message string, services map[string]*cliconfig.RpcService) string {
	message = a.redactBearers(message, services)
	configured := strings.Join(slices.Sorted(maps.Keys(services)), ", ")
	if configured == "" {
		configured = "(none)"
	}
	return fmt.Sprintf("%s; configured service names: %s. See %s.", message, configured, RPCTroubleshootingGuide)
}

// rpcServices reads the configured list. It ignores fields a newer deployment adds.
func (a *Invocation) rpcServices() (map[string]*cliconfig.RpcService, error) {
	raw := a.getenv(RPCServicesVariable)
	if raw == "" {
		return nil, UsageFailure("%s", a.routeDiagnostic(RPCServicesVariable+" not set", nil))
	}
	var services cliconfig.RpcServices
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal([]byte(raw), &services); err != nil {
		return nil, UsageFailure("%s is not RpcServices ProtoJSON: %v", RPCServicesVariable, err)
	}
	if err := protovalidate.Validate(&services); err != nil {
		return nil, UsageFailure("%s: %v", RPCServicesVariable, err)
	}
	listed := make(map[string]*cliconfig.RpcService, len(services.GetServices()))
	for _, entry := range services.GetServices() {
		listed[entry.GetName()] = entry
	}
	return listed, nil
}

func (a *Invocation) rpcServiceByAlias(name string) (*cliconfig.RpcService, protoreflect.FullName, error) {
	services, err := a.rpcServices()
	if err != nil {
		return nil, "", err
	}
	entry, ok := services[name]
	if !ok {
		return nil, "", UsageFailure("%s", a.routeDiagnostic(fmt.Sprintf("%s lists no %q", RPCServicesVariable, name), services))
	}
	service := protoreflect.FullName(entry.GetService())
	if !service.IsValid() {
		return nil, "", UsageFailure("%s %q names an invalid service %q", RPCServicesVariable, name, entry.GetService())
	}
	return entry, service, nil
}

// ConnectGRPC connects to the one listed entry serving `service`, a full proto service name.
func (a *Invocation) ConnectGRPC(service string) (*grpc.ClientConn, error) {
	name, entry, err := a.rpcServiceByProtoName(service)
	if err != nil {
		return nil, err
	}
	return a.connect(name, entry)
}

func (a *Invocation) rpcServiceByProtoName(service string) (string, *cliconfig.RpcService, error) {
	services, err := a.rpcServices()
	if err != nil {
		return "", nil, err
	}
	var names []string
	for name, entry := range services {
		if entry.GetService() == service {
			names = append(names, name)
		}
	}
	switch len(names) {
	case 0:
		return "", nil, UsageFailure("%s", a.routeDiagnostic(fmt.Sprintf("%s lists no %s", RPCServicesVariable, service), services))
	case 1:
		return names[0], services[names[0]], nil
	default:
		slices.Sort(names)
		return "", nil, UsageFailure("%s lists %s under several names: %s", RPCServicesVariable, service, strings.Join(names, ", "))
	}
}

// connect opens a connection to one entry. The caller closes it. Managed endpoints go through the
// credential-holding sidecar. With HTTPS_PROXY, grpc-go can use CONNECT for an HTTP origin.
func (a *Invocation) connect(name string, entry *cliconfig.RpcService) (*grpc.ClientConn, error) {
	urlSetting := fmt.Sprintf("%s %q url", RPCServicesVariable, name)
	credential := a.bearerFor(name)
	parsed, err := parseServiceURL(entry.GetUrl(), urlSetting)
	if err != nil {
		return nil, err
	}
	if parsed.Path != "" && parsed.Path != "/" {
		return nil, UsageFailure("%s must not include a path", urlSetting)
	}
	target, err := grpcTarget(parsed, urlSetting)
	if err != nil {
		return nil, err
	}
	transportCredentials := credentials.TransportCredentials(insecure.NewCredentials())
	if parsed.Scheme == "https" {
		transportCredentials = credentials.NewTLS(&tls.Config{MinVersion: tls.VersionTLS12, ServerName: parsed.Hostname()})
	}
	if entry.GetService() == environmentpb.EnvironmentService_ServiceDesc.ServiceName {
		config := peertls.ClientTLS{
			ServerURI: peertls.EnvironmentControllerURI,
			CAFile:    a.getenv("AGENTPLANE_ENVIRONMENTS_CA_FILE"),
			CertFile:  a.getenv("AGENTPLANE_ENVIRONMENTS_CERT_FILE"),
			KeyFile:   a.getenv("AGENTPLANE_ENVIRONMENTS_KEY_FILE"),
			ClientURI: a.getenv("AGENTPLANE_ENVIRONMENTS_CLIENT_URI"),
		}
		if config.UsesSVID() || config.CAFile != "" {
			if parsed.Scheme != "https" || credential != "" || !config.UsesSVID() {
				return nil, UsageFailure("Environment manager TLS requires https, a service SVID and no bearer credential")
			}
			transportCredentials, err = config.Credentials()
			if err != nil {
				return nil, UsageFailure("Environment manager TLS: %v", err)
			}
		}
	}
	options := []grpc.DialOption{
		grpc.WithTransportCredentials(transportCredentials),
		grpc.WithDisableRetry(),
	}
	options = append(options, rpcdeadline.LabelOptions()...)
	if credential != "" {
		options = append(options, grpc.WithPerRPCCredentials(bearerCredential(credential)))
	}
	connection, err := grpc.NewClient(target, options...)
	if err != nil {
		return nil, UsageFailure("%s is not a valid gRPC endpoint", urlSetting)
	}
	return connection, nil
}
