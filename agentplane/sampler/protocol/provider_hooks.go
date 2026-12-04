package protocol

// ProviderHooks connects durable provider evidence to runtime progress policy.
type ProviderHooks struct {
	// ResponseHeadRecorded starts the semantic-idle phase after HTTP response evidence is durable.
	ResponseHeadRecorded func()
	// Progress observes a valid semantic event once it is durably recorded and starts a fresh
	// semantic-idle window. Keep this separate from the response head.
	Progress func() error
	// Recording stops the semantic-idle clock while evidence is written and returns the function
	// that restarts it, so store latency never counts as provider silence.
	Recording func() (done func())
}
