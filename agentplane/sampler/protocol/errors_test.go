package protocol

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestKnownFailureWithoutMessageDoesNotPrintEvidence(t *testing.T) {
	err := &KnownFailureError{Evidence: map[string]any{"events": []string{"private-sentinel"}}}
	if strings.Contains(err.Error(), "private-sentinel") {
		t.Fatalf("failure reason %q leaked evidence", err.Error())
	}
}

func TestProviderErrorsPreserveTheirCauses(t *testing.T) {
	cause := errors.New("provider operation failed")
	errorsWithCause := []error{
		&ProviderTransientError{Cause: cause},
		&ProviderFailure{Kind: ProviderFailureTransport, Message: "fixture", Cause: cause},
		&ProviderPhaseTimeoutError{Phase: ProviderTimeoutSemanticIdle, Timeout: time.Second, Cause: cause},
		&ProviderEvidencePersistenceError{Cause: cause},
	}
	for _, err := range errorsWithCause {
		if !errors.Is(err, cause) {
			t.Errorf("%T does not preserve its cause: %v", err, err)
		}
	}
}
