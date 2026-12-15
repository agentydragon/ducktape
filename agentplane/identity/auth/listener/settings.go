package listener

import "github.com/agentydragon/ducktape/agentplane/identity/auth/listener/listenerconfig"

// FromConfig is the runtime form of a listener settings block.
func FromConfig(settings *listenerconfig.Listener) Config {
	c := Config{ListenAddress: settings.GetListenAddress()}
	if tls := settings.GetTls(); tls != nil {
		c.TLS = &TLS{CertFile: tls.GetCertFile(), KeyFile: tls.GetKeyFile()}
	}
	for _, method := range settings.GetAuth() {
		c.Auth = append(c.Auth, &SPIFFEAuth{CAFile: method.GetCaFile()})
	}
	return c
}
