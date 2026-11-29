package relay

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/testing/configtest"
)

func TestLoadConfigReadsNestedProxySettings(t *testing.T) {
	path := configtest.WriteSettings(t, `
proxy:
  address: egress.example:9001
  connect_handshake_timeout_seconds: 17
  max_connect_refusal_body_bytes: 4096
  transport: {mode: tls, ca_file: /ca, auth: {mode: spiffe, cert_file: /cert, key_file: /key}}
read_header_timeout_seconds: 7
idle_timeout_seconds: 42
platform_routes:
  listen_address: 127.0.0.1:3130
  routes:
    Control.Route:
      service_prefixes: [/agentplane.test.Service/]
      upstream: gateway:80
      transport: {mode: plaintext, token_file: /var/run/control/token}
listen_address: 127.0.0.1:0
`)
	config, err := loadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if config.Proxy.Address != "egress.example:9001" {
		t.Fatalf("proxy address = %q", config.Proxy.Address)
	}
	if err := config.validate(); err != nil {
		t.Fatal(err)
	}
	limits := config.Proxy.connectLimits()
	if limits.HandshakeTimeout != 17*time.Second || limits.MaxRefusalBodyBytes != 4096 {
		t.Fatalf("CONNECT limits = %+v", limits)
	}
	server := (&sidecar{config: config}).newProxyServer(nil)
	if server.ReadHeaderTimeout != 7*time.Second || server.IdleTimeout != 42*time.Second {
		t.Fatalf("workload proxy timeouts: header = %v, idle = %v", server.ReadHeaderTimeout, server.IdleTimeout)
	}
	if config.ListenAddress != "127.0.0.1:0" {
		t.Fatalf("listen_address = %q, want the file's value", config.ListenAddress)
	}
	if config.ReadinessListenAddress != "0.0.0.0:3129" {
		t.Fatalf("keys the file omits must keep their defaults: %+v", config)
	}
	route := config.PlatformRoutes.Routes["Control.Route"]
	routeTransport, routeOkay := route.Transport.(plaintextRouteTransportConfig)
	if config.PlatformRoutes.ListenAddress != "127.0.0.1:3130" || route.Upstream != "gateway:80" ||
		!routeOkay || routeTransport.TokenFile != "/var/run/control/token" ||
		len(route.ServicePrefixes) != 1 || route.ServicePrefixes[0] != "/agentplane.test.Service/" {
		t.Fatalf("platform route = %+v", route)
	}
}

func TestRouteEstablishmentAllowsConfiguredHandshakeAndRespectsCallerDeadline(t *testing.T) {
	s := &sidecar{config: config{Proxy: proxyConfig{ConnectHandshakeTimeoutSeconds: 17}}}
	before := time.Now()
	ctx, cancel := s.routeEstablishmentContext(context.Background())
	defer cancel()
	deadline, ok := ctx.Deadline()
	if !ok || deadline.Before(before.Add(17*time.Second)) || deadline.After(time.Now().Add(17*time.Second)) {
		t.Fatalf("route establishment deadline = %v, want 17s", deadline)
	}

	callerDeadline := before.Add(3 * time.Second)
	caller, cancelCaller := context.WithDeadline(context.Background(), callerDeadline)
	defer cancelCaller()
	bounded, cancelBounded := s.routeEstablishmentContext(caller)
	defer cancelBounded()
	if deadline, ok := bounded.Deadline(); !ok || !deadline.Equal(callerDeadline) {
		t.Fatalf("route establishment deadline = %v, want caller deadline %v", deadline, callerDeadline)
	}
}

func TestLoadConfigAcceptsAnEmptySharedRouteTable(t *testing.T) {
	content := `
proxy: {address: p.example:8888, connect_handshake_timeout_seconds: 10, max_connect_refusal_body_bytes: 65536, transport: {mode: tls, ca_file: /ca, auth: {mode: spiffe, cert_file: /cert, key_file: /key}}}
read_header_timeout_seconds: 30
idle_timeout_seconds: 120
platform_routes: {routes: {}}
`
	config, err := loadConfig(configtest.WriteSettings(t, content))
	if err != nil {
		t.Fatal(err)
	}
	if len(config.PlatformRoutes.Routes) != 0 || config.PlatformRoutes.ListenAddress != "" {
		t.Fatalf("empty platform route configuration = %+v", config.PlatformRoutes)
	}
}

func TestLoadConfigReadsSpiffeAuthAndTransport(t *testing.T) {
	path := configtest.WriteSettings(t, `
proxy:
  address: egress.example:8888
  connect_handshake_timeout_seconds: 10
  max_connect_refusal_body_bytes: 65536
  transport:
    mode: tls
    ca_file: /run/runner/ca.crt
    auth:
      mode: spiffe
      cert_file: /run/runner/tls.crt
      key_file: /run/runner/tls.key
read_header_timeout_seconds: 30
idle_timeout_seconds: 120
platform_routes:
  listen_address: 127.0.0.1:3130
  routes:
    egress-rules:
      service_prefixes: [/agentplane.egress.v1.RulesService/]
      upstream: egress-admin.agentplane.svc.cluster.local:8081
      transport: {mode: tls_connect, server_uri: spiffe://agentplane/egress-proxy}
workload_routes:
  'notifications.agentplane.svc.cluster.local:8080':
    upstream: notifications.agentplane.svc.cluster.local:8443
    server_uri: spiffe://agentplane/notifications
`)
	config, err := loadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	svid := config.Proxy.SVID
	if svid.CAFile != "/run/runner/ca.crt" || svid.CertFile != "/run/runner/tls.crt" || svid.KeyFile != "/run/runner/tls.key" {
		t.Fatalf("proxy transport = %#v, want TLS with the CA and SPIFFE files", svid)
	}
	route := config.PlatformRoutes.Routes["egress-rules"]
	if config.PlatformRoutes.ListenAddress != "127.0.0.1:3130" ||
		route.Upstream != "egress-admin.agentplane.svc.cluster.local:8081" ||
		len(route.ServicePrefixes) != 1 || route.ServicePrefixes[0] != "/agentplane.egress.v1.RulesService/" {
		t.Fatalf("Rules route = %+v", route)
	}
	routeTransport, okay := route.Transport.(tlsConnectRouteTransportConfig)
	if !okay || routeTransport.ServerURI != peertls.EgressProxyURI {
		t.Fatalf("Rules route transport = %#v, want TLS CONNECT pinned to %q", route.Transport, peertls.EgressProxyURI)
	}
	workloadRoute := config.WorkloadRoutes["notifications.agentplane.svc.cluster.local:8080"]
	if workloadRoute.Upstream != "notifications.agentplane.svc.cluster.local:8443" || workloadRoute.ServerURI != "spiffe://agentplane/notifications" {
		t.Fatalf("notification workload route = %+v", workloadRoute)
	}
}

const requiredSidecarSettings = `proxy: {address: p.example:8888, connect_handshake_timeout_seconds: 10, max_connect_refusal_body_bytes: 65536, transport: {mode: tls, ca_file: /ca, auth: {mode: spiffe, cert_file: /cert, key_file: /key}}}
read_header_timeout_seconds: 30
idle_timeout_seconds: 120
`

func TestSidecarRefusesMalformedOrContradictorySettings(t *testing.T) {
	required := requiredSidecarSettings
	validRoute := "platform_routes: {listen_address: 127.0.0.1:3130, routes: {rules: {service_prefixes: [/rules.Service/], upstream: 'rules.test:8081', transport: {mode: plaintext}}}}\n"
	tlsRoute := "platform_routes: {listen_address: 127.0.0.1:3130, routes: {rules: {service_prefixes: [/rules.Service/], upstream: 'rules.test:8081', transport: {mode: tls_connect, server_uri: " + peertls.EgressProxyURI + "}}}}\n"
	for name, content := range map[string]string{
		"unknown key":                              required + "proxy_hots: typo\n",
		"extra YAML document":                      required + "---\n{}\n",
		"malformed trailing YAML":                  required + "---\n[\n",
		"legacy proxy field":                       "proxy_host: p.example\ntoken_file: /token\n",
		"proxy unknown key":                        strings.Replace(required, "transport:", "extra: true, transport:", 1),
		"transport unknown key":                    strings.Replace(required, "auth:", "extra: true, auth:", 1),
		"auth unknown key":                         strings.Replace(required, "key_file: /key", "key_file: /key, extra: true", 1),
		"unknown transport mode":                   strings.Replace(required, "mode: tls", "mode: http", 1),
		"unknown auth mode":                        strings.Replace(required, "mode: spiffe", "mode: token", 1),
		"missing transport mode":                   strings.Replace(required, "mode: tls, ", "", 1),
		"missing auth mode":                        strings.Replace(required, "mode: spiffe, ", "", 1),
		"missing proxy":                            "platform_routes: {routes: {}}\n",
		"missing address":                          strings.Replace(required, "address: p.example:8888, ", "", 1),
		"malformed address":                        strings.Replace(required, "p.example:8888", "p.example/path:8888", 1),
		"invalid port":                             strings.Replace(required, "8888", "70000", 1),
		"missing transport":                        "proxy: {address: p.example:8888}\n",
		"null transport":                           "proxy: {address: p.example:8888, transport: null}\n",
		"null auth":                                strings.Replace(required, "{mode: spiffe, cert_file: /cert, key_file: /key}", "null", 1),
		"wrong case auth key":                      strings.Replace(required, "cert_file:", "Cert_File:", 1),
		"non-scalar SPIFFE key":                    strings.Replace(required, "key_file: /key", "key_file: [/key]", 1),
		"missing auth":                             strings.Replace(required, ", auth: {mode: spiffe, cert_file: /cert, key_file: /key}", "", 1),
		"TLS missing CA":                           strings.Replace(required, "ca_file: /ca, ", "", 1),
		"TLS CA relative":                          strings.Replace(required, "/ca", "ca", 1),
		"SPIFFE missing key":                       strings.Replace(required, ", key_file: /key", "", 1),
		"SPIFFE cert relative":                     strings.Replace(required, "/cert", "cert", 1),
		"top-level auth is unknown":                required + "auth: {mode: spiffe}\n",
		"not an object":                            "- proxy\n",
		"empty":                                    "",
		"null platform routes":                     required + "platform_routes: null\n",
		"routes not an object":                     required + "platform_routes: {routes: [rules]}\n",
		"removed Rules HTTP setting":               required + "rules_api: rules.test:80\n",
		"legacy per-route listener":                required + "platform_routes: {rules: {listen_address: 127.0.0.1:3130}}\n",
		"route unknown field":                      required + strings.Replace(validRoute, "upstream: 'rules.test:8081'", "upstream: 'rules.test:8081', extra: true", 1),
		"route missing transport":                  required + strings.Replace(validRoute, ", transport: {mode: plaintext}", "", 1),
		"unknown route mode":                       required + strings.Replace(validRoute, "mode: plaintext", "mode: http", 1),
		"unknown route transport key":              required + strings.Replace(validRoute, "mode: plaintext", "mode: plaintext, extra: true", 1),
		"plaintext route token relative":           required + strings.Replace(validRoute, "mode: plaintext", "mode: plaintext, token_file: token", 1),
		"plaintext route rejects server URI":       required + strings.Replace(validRoute, "mode: plaintext", "mode: plaintext, server_uri: spiffe://agentplane/egress-proxy", 1),
		"TLS route rejects token":                  required + strings.Replace(tlsRoute, "server_uri: spiffe://agentplane/egress-proxy", "server_uri: spiffe://agentplane/egress-proxy, token_file: /token", 1),
		"TLS route requires server URI":            required + strings.Replace(tlsRoute, ", server_uri: spiffe://agentplane/egress-proxy", "", 1),
		"TLS route server URI is SPIFFE":           required + strings.Replace(tlsRoute, "spiffe://agentplane/egress-proxy", "https://rules.test", 1),
		"route missing upstream":                   required + strings.Replace(validRoute, "upstream: 'rules.test:8081', ", "", 1),
		"route missing service prefix":             required + strings.Replace(validRoute, "service_prefixes: [/rules.Service/], ", "", 1),
		"route invalid service prefix":             required + strings.Replace(validRoute, "/rules.Service/", "rules.Service", 1),
		"duplicate service prefix":                 required + "platform_routes: {listen_address: 127.0.0.1:3130, routes: {a: {service_prefixes: [/same.Service/], upstream: 'a:1', transport: {mode: plaintext}}, b: {service_prefixes: [/same.Service/], upstream: 'b:2', transport: {mode: plaintext}}}}\n",
		"routes missing listener":                  required + strings.Replace(validRoute, "listen_address: 127.0.0.1:3130, ", "", 1),
		"workload routes not an object":            required + "workload_routes: [rules]\n",
		"workload route requires server URI":       required + "workload_routes: {'rules.test:443': {upstream: 'rules.test:8443'}}\n",
		"workload route server URI is SPIFFE":      required + "workload_routes: {'rules.test:443': {upstream: 'rules.test:8443', server_uri: 'https://rules.test'}}\n",
		"workload route requires valid SPIFFE URI": required + "workload_routes: {'rules.test:443': {upstream: 'rules.test:8443', server_uri: 'spiffe:///rules'}}\n",
	} {
		t.Run(name, func(t *testing.T) {
			config, err := loadConfig(configtest.WriteSettings(t, content))
			if err == nil {
				err = config.validate()
			}
			if err == nil {
				t.Fatal("sidecar accepted malformed or contradictory settings")
			}
		})
	}
}

func TestSidecarRefusesInvalidSuppliedProxyLimits(t *testing.T) {
	for _, field := range []struct {
		name    string
		setting string
		tooHigh string
	}{
		{"read_header_timeout_seconds", "read_header_timeout_seconds: 30\n", "9223372037"},
		{"idle_timeout_seconds", "idle_timeout_seconds: 120\n", "9223372037"},
		{"connect_handshake_timeout_seconds", "connect_handshake_timeout_seconds: 10, ", "9223372037"},
		{"max_connect_refusal_body_bytes", "max_connect_refusal_body_bytes: 65536, ", "9223372036854775807"},
	} {
		for _, value := range []string{"null", "0", "-1", "1.5", "'2'", field.tooHigh} {
			t.Run(field.name+"/"+value, func(t *testing.T) {
				suffix := "\n"
				if strings.HasSuffix(field.setting, ", ") {
					suffix = ", "
				}
				content := strings.Replace(requiredSidecarSettings, field.setting, field.name+": "+value+suffix, 1)
				c, err := loadConfig(configtest.WriteSettings(t, content))
				if err == nil {
					err = c.validate()
				}
				if err == nil {
					t.Fatalf("accepted %q for %s", value, field.name)
				}
			})
		}
	}
}

func TestLoadConfigPreservesFormerLimitsWhenSettingsAreOmitted(t *testing.T) {
	content := `proxy: {address: p.example:8888, transport: {mode: tls, ca_file: /ca, auth: {mode: spiffe, cert_file: /cert, key_file: /key}}}`
	c, err := loadConfig(configtest.WriteSettings(t, content))
	if err != nil {
		t.Fatal(err)
	}
	if err := c.validate(); err != nil {
		t.Fatal(err)
	}
	limits := c.Proxy.connectLimits()
	if limits.HandshakeTimeout != 10*time.Second || limits.MaxRefusalBodyBytes != 64*1024 {
		t.Fatalf("legacy CONNECT limits = %+v", limits)
	}
	server := (&sidecar{config: c}).newProxyServer(nil)
	if server.ReadHeaderTimeout != 30*time.Second || server.IdleTimeout != 2*time.Minute {
		t.Fatalf("legacy workload proxy timeouts: header = %v, idle = %v", server.ReadHeaderTimeout, server.IdleTimeout)
	}
}

func TestLoadConfigRefusesAMissingSettingsFile(t *testing.T) {
	absent := filepath.Join(t.TempDir(), "absent.yaml")
	if _, err := loadConfig(absent); err == nil {
		t.Fatal("a settings file that is not there must be an error, not defaults")
	}
}
