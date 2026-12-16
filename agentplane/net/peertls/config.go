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

// SecurityFromConfig is the runtime form of a `Security` settings block.
func SecurityFromConfig(settings *peertlsconfig.Security) Security {
	security := Security{Mode: SecurityMode(settings.GetMode())}
	if tls := settings.GetTls(); tls != nil {
		security.TLS = &Config{
			CertFile: tls.GetCertFile(), KeyFile: tls.GetKeyFile(), CAFile: tls.GetCaFile(),
			ClientCAFile: tls.GetClientCaFile(), WorkloadAPISocket: tls.GetWorkloadApiSocket(),
		}
	}
	return security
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
