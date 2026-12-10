package configfile

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestDecodeFileUnknownFieldsAndDocumentBoundaries(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.yaml")
	write := func(value string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(value), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	type settings struct {
		Name string `yaml:"name"`
	}
	write("name: current\nfuture: value\n")
	var tolerant settings
	if err := DecodeFile(path, &tolerant); err != nil || tolerant.Name != "current" {
		t.Fatalf("tolerant decode = %+v, %v", tolerant, err)
	}
	var strict settings
	if err := DecodeKnownFieldsFile(path, &strict); err == nil {
		t.Fatal("strict decoder accepted an unknown field")
	}
	write("name: current\n---\nname: another\n")
	for _, decode := range []func(string, any) error{DecodeFile, DecodeKnownFieldsFile} {
		if err := decode(path, &settings{}); !errors.Is(err, ErrMultipleDocuments) {
			t.Fatalf("decoder accepted multiple documents: %v", err)
		}
	}
}
