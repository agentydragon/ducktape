package peertls

import "github.com/agentydragon/ducktape/agentplane/net/peertls/peertlsconfig"

// ClientTLSFromConfig is the runtime form of a settings block; absent stays nil, meaning plaintext or bearer.
func ClientTLSFromConfig(settings *peertlsconfig.ClientTLS) *ClientTLS {
	if settings == nil {
		return nil
	}
	return &ClientTLS{
		CAFile: settings.GetCaFile(), ServerURI: settings.GetServerUri(),
		CertFile: settings.GetCertFile(), KeyFile: settings.GetKeyFile(), ClientURI: settings.GetClientUri(),
	}
}

// SecurityFromConfig is the runtime form of a `Security` settings block. It reads mtls or insecure, else the
// deprecated mode and tls; the schema refuses mixing the forms.
func SecurityFromConfig(settings *peertlsconfig.Security) Security {
	switch {
	case settings.GetMtls() != nil:
		return Security{Mode: MutualTLS, TLS: tlsFromConfig(settings.GetMtls())}
	case settings.GetInsecure() != nil:
		return Security{Mode: Insecure}
	}
	// CLEANUP(added 2026-12-17): drop the legacy form once Security.mode and tls are reserved.
	security := Security{Mode: SecurityMode(settings.GetMode())}
	if tls := settings.GetTls(); tls != nil {
		security.TLS = tlsFromConfig(tls)
	}
	return security
}

func tlsFromConfig(tls *peertlsconfig.TLS) *Config {
	return &Config{
		CertFile: tls.GetCertFile(), KeyFile: tls.GetKeyFile(), CAFile: tls.GetCaFile(),
		ClientCAFile: tls.GetClientCaFile(), WorkloadAPISocket: tls.GetWorkloadApiSocket(),
	}
}

// ServerTLSListenerFromConfig is the runtime form of a settings block; absent stays nil.
func ServerTLSListenerFromConfig(settings *peertlsconfig.ServerTLSListener) *ServerTLSListener {
	if settings == nil {
		return nil
	}
	return &ServerTLSListener{
		Listen: settings.GetListen(), CertFile: settings.GetCertFile(), KeyFile: settings.GetKeyFile(),
		ClientCAFile: settings.GetClientCaFile(),
	}
}
