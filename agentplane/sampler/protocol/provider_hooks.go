package protocol

// ProviderHooks connects durable provider evidence to runtime progress policy.
type ProviderHooks struct {
	// ExtraHeaders are the validated public headers pinned to this provider request.
	ExtraHeaders    map[string]string
	BatchEvents     int
	ReadBufferBytes int
	// ResponseHeadRecorded starts the semantic-idle phase after HTTP response evidence is durable.
	ResponseHeadRecorded func()
	// ResponseComplete fences steering before publishing a complete response.
	ResponseComplete func()
	// InterruptedUsage receives usage reports observed during a WebSocket interrupt drain.
	InterruptedUsage func([]byte)
	// Progress observes a valid semantic event once it is durably recorded and starts a fresh
	// semantic-idle window. Keep this separate from the response head.
	Progress func() error
	// Recording stops the semantic-idle clock while evidence is written and returns the function
	// that restarts it, so store latency never counts as provider silence.
	Recording func() (done func())
}

func (h ProviderHooks) BatchLimits() (events, bufferBytes int) {
	events, bufferBytes = h.BatchEvents, h.ReadBufferBytes
	if events == 0 {
		events = 128
	}
	if bufferBytes == 0 {
		bufferBytes = 32 << 10
	}
	return events, bufferBytes
}
