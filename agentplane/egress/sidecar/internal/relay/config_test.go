package relay

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/egress/sidecar/sidecarconfig"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/protosettings/settingstest"
	"github.com/agentydragon/ducktape/agentplane/testing/configtest"
	"google.golang.org/protobuf/proto"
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
postgres_listen_address: 127.0.0.1:15432
`)
	config, err := loadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if config.GetProxy().GetAddress() != "egress.example:9001" {
		t.Fatalf("proxy address = %q", config.GetProxy().GetAddress())
	}
	if err := validate(config); err != nil {
		t.Fatal(err)
	}
	limits := connectLimits(config.GetProxy())
	if limits.HandshakeTimeout != 17*time.Second || limits.MaxRefusalBodyBytes != 4096 {
		t.Fatalf("CONNECT limits = %+v", limits)
	}
	server := (&sidecar{config: config}).newProxyServer(nil)
	if server.ReadHeaderTimeout != 7*time.Second || server.IdleTimeout != 42*time.Second {
		t.Fatalf("workload proxy timeouts: header = %v, idle = %v", server.ReadHeaderTimeout, server.IdleTimeout)
	}
	if config.GetListenAddress() != "127.0.0.1:0" {
		t.Fatalf("listen_address = %q, want the file's value", config.GetListenAddress())
	}
	if config.GetPostgresListenAddress() != "127.0.0.1:15432" {
		t.Fatalf("postgres_listen_address = %q", config.GetPostgresListenAddress())
	}
	if config.GetReadinessListenAddress() != "0.0.0.0:3129" {
		t.Fatalf("keys the file omits must keep their defaults: %v", config)
	}
	route := config.GetPlatformRoutes().GetRoutes()["Control.Route"]
	if config.GetPlatformRoutes().GetListenAddress() != "127.0.0.1:3130" || route.GetUpstream() != "gateway:80" ||
		route.GetTransport().GetMode() != platformRoutePlaintext || route.GetTransport().GetTokenFile() != "/var/run/control/token" ||
		len(route.GetServicePrefixes()) != 1 || route.GetServicePrefixes()[0] != "/agentplane.test.Service/" {
		t.Fatalf("platform route = %v", route)
	}
}

// durationSettings is a valid file whose three timeouts are given as the caller's YAML lines.
func durationSettings(t *testing.T, proxyTimeout, timeouts string) string {
	t.Helper()
	return configtest.WriteSettings(t, `
proxy:
  address: egress.example:9001
  max_connect_refusal_body_bytes: 4096
  transport: {mode: tls, ca_file: /ca, auth: {mode: spiffe, cert_file: /cert, key_file: /key}}
`+proxyTimeout+timeouts)
}

func TestLoadConfigReadsDurationOrLegacySeconds(t *testing.T) {
	for _, tc := range []struct {
		name, proxyTimeout, timeouts string
	}{
		{"legacy seconds", "  connect_handshake_timeout_seconds: 17\n", "read_header_timeout_seconds: 7\nidle_timeout_seconds: 42\n"},
		{"Duration", "  connect_handshake_timeout: 17s\n", "read_header_timeout: \"7s\"\nidle_timeout: 42.0s\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config, err := loadConfig(durationSettings(t, tc.proxyTimeout, tc.timeouts))
			if err != nil {
				t.Fatal(err)
			}
			if err := validate(config); err != nil {
				t.Fatal(err)
			}
			server := (&sidecar{config: config}).newProxyServer(nil)
			if got := connectLimits(config.GetProxy()).HandshakeTimeout; got != 17*time.Second || server.ReadHeaderTimeout != 7*time.Second || server.IdleTimeout != 42*time.Second {
				t.Fatalf("handshake %v, header %v, idle %v", got, server.ReadHeaderTimeout, server.IdleTimeout)
			}
		})
	}
}

func TestValidateRejectsInvalidDurationSettings(t *testing.T) {
	for _, tc := range []struct {
		name, proxyTimeout, timeouts, rule string
	}{
		{"both forms", "  connect_handshake_timeout: 17s\n  connect_handshake_timeout_seconds: 17\n", "read_header_timeout: 7s\nidle_timeout: 42s\n", "proxy.connect_handshake_timeout_required"},
		{"neither form", "  connect_handshake_timeout: 17s\n", "idle_timeout: 42s\n", "settings.read_header_timeout_required"},
		{"zero", "  connect_handshake_timeout: 17s\n", "read_header_timeout: 7s\nidle_timeout: 0s\n", "duration.gt"},
		{"negative", "  connect_handshake_timeout: -1s\n", "read_header_timeout: 7s\nidle_timeout: 42s\n", "duration.gt"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config, err := loadConfig(durationSettings(t, tc.proxyTimeout, tc.timeouts))
			if err != nil {
				t.Fatal(err)
			}
			if rules := settingstest.RuleIDs(t, validate(config)); !slices.Contains(rules, tc.rule) {
				t.Fatalf("rule IDs %v, want %s", rules, tc.rule)
			}
		})
	}
}

func TestRouteEstablishmentAllowsConfiguredHandshakeAndRespectsCallerDeadline(t *testing.T) {
	s := &sidecar{config: &sidecarconfig.Settings{Proxy: &sidecarconfig.Proxy{ConnectHandshakeTimeoutSeconds: proto.Int32(17)}}}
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
	if err := validate(config); err != nil {
		t.Fatal(err)
	}
	if len(config.GetPlatformRoutes().GetRoutes()) != 0 || config.GetPlatformRoutes().GetListenAddress() != "" {
		t.Fatalf("empty platform route configuration = %v", config.GetPlatformRoutes())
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
	svid := proxySVID(config.GetProxy())
	if svid.CAFile != "/run/runner/ca.crt" || svid.CertFile != "/run/runner/tls.crt" || svid.KeyFile != "/run/runner/tls.key" {
		t.Fatalf("proxy transport = %#v, want TLS with the CA and SPIFFE files", svid)
	}
	route := config.GetPlatformRoutes().GetRoutes()["egress-rules"]
	if config.GetPlatformRoutes().GetListenAddress() != "127.0.0.1:3130" ||
		route.GetUpstream() != "egress-admin.agentplane.svc.cluster.local:8081" ||
		len(route.GetServicePrefixes()) != 1 || route.GetServicePrefixes()[0] != "/agentplane.egress.v1.RulesService/" {
		t.Fatalf("Rules route = %v", route)
	}
	if transport := route.GetTransport(); transport.GetMode() != platformRouteTLSConnect || transport.GetServerUri() != peertls.EgressProxyURI {
		t.Fatalf("Rules route transport = %v, want TLS CONNECT pinned to %q", transport, peertls.EgressProxyURI)
	}
	workloadRoute := config.GetWorkloadRoutes()["notifications.agentplane.svc.cluster.local:8080"]
	if workloadRoute.GetUpstream() != "notifications.agentplane.svc.cluster.local:8443" || workloadRoute.GetServerUri() != "spiffe://agentplane/notifications" {
		t.Fatalf("notification workload route = %v", workloadRoute)
	}
}

const requiredSidecarSettings = `proxy: {address: p.example:8888, connect_handshake_timeout_seconds: 10, max_connect_refusal_body_bytes: 65536, transport: {mode: tls, ca_file: /ca, auth: {mode: spiffe, cert_file: /cert, key_file: /key}}}
read_header_timeout_seconds: 30
idle_timeout_seconds: 120
`

// CLEANUP(added 2026-12-17): drop the mode keys from the fixtures once ProxyTransport.mode and ProxyAuth.mode are
// reserved.
func TestProxyTransportAndAuthModesAreOptional(t *testing.T) {
	withoutModes := strings.NewReplacer("mode: tls, ", "", "mode: spiffe, ", "").Replace(requiredSidecarSettings)
	config, err := loadConfig(configtest.WriteSettings(t, withoutModes))
	if err != nil {
		t.Fatal(err)
	}
	if err := validate(config); err != nil {
		t.Fatal(err)
	}
	if svid := proxySVID(config.GetProxy()); svid.CAFile != "/ca" || svid.CertFile != "/cert" || svid.KeyFile != "/key" {
		t.Fatalf("proxy SVID without modes = %#v", svid)
	}
}

// CLEANUP(added 2026-12-17): drop the legacy forms once RouteTransport.mode is reserved.
func TestRouteTransportReadsEitherFormButNotBoth(t *testing.T) {
	route := func(transport string) string {
		return requiredSidecarSettings + "platform_routes: {listen_address: 127.0.0.1:3130, routes: {rules: {service_prefixes: [/rules.Service/], upstream: 'rules.test:8081', transport: " + transport + "}}}\n"
	}
	load := func(t *testing.T, transport string) (*sidecarconfig.RouteTransport, error) {
		t.Helper()
		config, err := loadConfig(configtest.WriteSettings(t, route(transport)))
		if err == nil {
			err = validate(config)
		}
		return routeTransport(config.GetPlatformRoutes().GetRoutes()["rules"].GetTransport()), err
	}
	for _, forms := range [][2]string{
		{"{mode: plaintext}", "{plaintext: {}}"},
		{"{mode: plaintext, token_file: /token}", "{plaintext: {token_file: /token}}"},
		{"{mode: tls_connect, server_uri: " + peertls.EgressProxyURI + "}", "{tls_connect: {server_uri: " + peertls.EgressProxyURI + "}}"},
	} {
		legacy, err := load(t, forms[0])
		if err != nil {
			t.Fatalf("%s: %v", forms[0], err)
		}
		current, err := load(t, forms[1])
		if err != nil {
			t.Fatalf("%s: %v", forms[1], err)
		}
		if !proto.Equal(legacy, current) {
			t.Errorf("%s read as %v, %s as %v", forms[0], legacy, forms[1], current)
		}
	}
	for transport, rule := range map[string]string{
		"{}":                                  "route_transport.one_form",
		"{mode: plaintext, plaintext: {}}":    "route_transport.one_form",
		"{plaintext: {}, token_file: /token}": "route_transport.one_form",
		"{tls_connect: {}, server_uri: " + peertls.EgressProxyURI + "}": "route_transport.one_form",
		"{tls_connect: {}}":                "required",
		"{plaintext: {token_file: token}}": "string.prefix",
	} {
		_, err := load(t, transport)
		if got := settingstest.RuleIDs(t, err); !slices.Contains(got, rule) {
			t.Errorf("%s violated rules %v, want %s", transport, got, rule)
		}
	}
	if _, err := load(t, "{tls_connect: {server_uri: 'https://rules.test'}}"); err == nil {
		t.Error("accepted a TLS CONNECT route whose server_uri is not a SPIFFE ID")
	}
}

func TestSidecarIgnoresUnknownSettingsAtEveryLevel(t *testing.T) {
	content := `
future_listener: {address: 127.0.0.1:15432}
proxy:
  address: p.example:8888
  connect_handshake_timeout_seconds: 10
  max_connect_refusal_body_bytes: 65536
  future_proxy: true
  transport:
    mode: tls
    ca_file: /ca
    future_transport: true
    auth: {mode: spiffe, cert_file: /cert, key_file: /key, future_auth: true}
read_header_timeout_seconds: 30
idle_timeout_seconds: 120
platform_routes:
  listen_address: 127.0.0.1:3130
  future_routes_setting: true
  routes:
    rules:
      service_prefixes: [/rules.Service/]
      upstream: rules.test:8081
      future_route: true
      transport: {mode: plaintext, future_transport: true}
workload_routes:
  'rules.test:443': {upstream: 'rules.test:8443', server_uri: 'spiffe://agentplane/egress-proxy', future_workload: true}
`
	config, err := loadConfig(configtest.WriteSettings(t, content))
	if err != nil {
		t.Fatal(err)
	}
	if err := validate(config); err != nil {
		t.Fatal(err)
	}
	if config.GetProxy().GetAddress() != "p.example:8888" || config.GetProxy().GetTransport().GetAuth().GetCertFile() != "/cert" ||
		config.GetPlatformRoutes().GetRoutes()["rules"].GetUpstream() != "rules.test:8081" ||
		config.GetWorkloadRoutes()["rules.test:443"].GetUpstream() != "rules.test:8443" {
		t.Fatalf("known settings changed while ignoring unknown keys: %v", config)
	}
}

func TestSidecarRefusesMalformedOrContradictorySettings(t *testing.T) {
	required := requiredSidecarSettings
	validRoute := "platform_routes: {listen_address: 127.0.0.1:3130, routes: {rules: {service_prefixes: [/rules.Service/], upstream: 'rules.test:8081', transport: {mode: plaintext}}}}\n"
	tlsRoute := "platform_routes: {listen_address: 127.0.0.1:3130, routes: {rules: {service_prefixes: [/rules.Service/], upstream: 'rules.test:8081', transport: {mode: tls_connect, server_uri: " + peertls.EgressProxyURI + "}}}}\n"
	for name, content := range map[string]string{
		"extra YAML document":                      required + "---\n{}\n",
		"malformed trailing YAML":                  required + "---\n[\n",
		"legacy proxy field":                       "proxy_host: p.example\ntoken_file: /token\n",
		"unknown transport mode":                   strings.Replace(required, "mode: tls", "mode: http", 1),
		"unknown auth mode":                        strings.Replace(required, "mode: spiffe", "mode: token", 1),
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
		"not an object":                            "- proxy\n",
		"empty":                                    "",
		"routes not an object":                     required + "platform_routes: {routes: [rules]}\n",
		"route missing transport":                  required + strings.Replace(validRoute, ", transport: {mode: plaintext}", "", 1),
		"unknown route mode":                       required + strings.Replace(validRoute, "mode: plaintext", "mode: http", 1),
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
				err = validate(config)
			}
			if err == nil {
				t.Fatal("sidecar accepted malformed or contradictory settings")
			}
		})
	}
}

func TestSidecarRequiresValidProxyLimits(t *testing.T) {
	for _, field := range []struct {
		name    string
		setting string
		tooHigh string
	}{
		{"read_header_timeout_seconds", "read_header_timeout_seconds: 30\n", "2147483648"},
		{"idle_timeout_seconds", "idle_timeout_seconds: 120\n", "2147483648"},
		{"connect_handshake_timeout_seconds", "connect_handshake_timeout_seconds: 10, ", "2147483648"},
		{"max_connect_refusal_body_bytes", "max_connect_refusal_body_bytes: 65536, ", "2147483648"},
	} {
		for _, value := range []string{"", "null", "0", "-1", "1.5", field.tooHigh} {
			t.Run(field.name+"/"+value, func(t *testing.T) {
				content := strings.Replace(requiredSidecarSettings, field.setting, "", 1)
				if value != "" {
					suffix := "\n"
					if strings.HasSuffix(field.setting, ", ") {
						suffix = ", "
					}
					content = strings.Replace(requiredSidecarSettings, field.setting, field.name+": "+value+suffix, 1)
				}
				c, err := loadConfig(configtest.WriteSettings(t, content))
				if err == nil {
					err = validate(c)
				}
				if err == nil {
					t.Fatalf("accepted %q for %s", value, field.name)
				}
			})
		}
	}
}

func TestLoadConfigRefusesAMissingSettingsFile(t *testing.T) {
	absent := filepath.Join(t.TempDir(), "absent.yaml")
	if _, err := loadConfig(absent); err == nil {
		t.Fatal("a settings file that is not there must be an error, not defaults")
	}
}
