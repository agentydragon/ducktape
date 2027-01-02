package dispatcher

import (
	"errors"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestUnexpectedStoreErrorCarriesItsCause(t *testing.T) {
	err := apiError(t.Context(), errors.New("test store failure"))
	if status.Code(err) != codes.Unavailable || !strings.Contains(status.Convert(err).Message(), "test store failure") {
		t.Fatalf("apiError = %v", err)
	}
}
