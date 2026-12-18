package testsupport

import "github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"

// BearerAuth is bearer auth with an inline credential.
func BearerAuth(credential string) *samplerconfig.Auth {
	return &samplerconfig.Auth{Method: &samplerconfig.Auth_Bearer{Bearer: &samplerconfig.BearerAuth{
		Source: &samplerconfig.BearerAuth_Credential{Credential: credential},
	}}}
}

// BearerAuthFile is bearer auth reading its credential from file.
func BearerAuthFile(file string) *samplerconfig.Auth {
	return &samplerconfig.Auth{Method: &samplerconfig.Auth_Bearer{Bearer: &samplerconfig.BearerAuth{
		Source: &samplerconfig.BearerAuth_CredentialFile{CredentialFile: file},
	}}}
}

// AnthropicAPIKeyAuth is anthropic_api_key auth with an inline key.
func AnthropicAPIKeyAuth(key string) *samplerconfig.Auth {
	return &samplerconfig.Auth{Method: &samplerconfig.Auth_AnthropicApiKey{AnthropicApiKey: &samplerconfig.AnthropicApiKeyAuth{
		Source: &samplerconfig.AnthropicApiKeyAuth_Credential{Credential: key},
	}}}
}

// AgentplaneIngressAuth is agentplane_ingress auth over the connection's service SVID.
func AgentplaneIngressAuth() *samplerconfig.Auth {
	return &samplerconfig.Auth{Method: &samplerconfig.Auth_AgentplaneIngress{AgentplaneIngress: &samplerconfig.AgentplaneIngressAuth{}}}
}

// AgentplaneIngressAuthFile is agentplane_ingress auth with a workload token read from file.
func AgentplaneIngressAuthFile(file string) *samplerconfig.Auth {
	return &samplerconfig.Auth{Method: &samplerconfig.Auth_AgentplaneIngress{AgentplaneIngress: &samplerconfig.AgentplaneIngressAuth{
		Source: &samplerconfig.AgentplaneIngressAuth_CredentialFile{CredentialFile: file},
	}}}
}
