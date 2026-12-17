package protosettings

import (
	"bytes"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/protosettings/settingstest"
	"github.com/agentydragon/ducktape/agentplane/protosettings/testdata/fixture"
)

func write(t *testing.T, contents string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "settings.yaml")
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadWarnsAboutUnknownFieldsAndKeepsKnownOnes(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	var settings fixture.Fixture
	path := write(t, "name: current\nfuture: 1\nchild: {port: 2, later: x}\nchildren:\n  - {port: 3}\n  - {port: 4, later: y}\n")
	if err := Load(path, &settings); err != nil {
		t.Fatal(err)
	}
	if settings.GetName() != "current" || settings.GetChild().GetPort() != 2 || len(settings.GetChildren()) != 2 {
		t.Fatalf("decoded %v", &settings)
	}
	for _, field := range []string{"field=future", "field=child.later", "field=children.1.later"} {
		if !strings.Contains(logs.String(), field) {
			t.Errorf("no warning for %s in %q", field, logs.String())
		}
	}
	if strings.Count(logs.String(), "ignoring unknown settings field") != 3 {
		t.Errorf("unexpected warnings: %q", logs.String())
	}
}

func TestNullStringsAreRefusedRatherThanReadAsText(t *testing.T) {
	for _, contents := range []string{
		"name: null\n",
		"name: ~\n",
		"name: x\nchild: {port: 1, note: null}\n",
		"name: x\nchildren:\n  - {port: 1, note: null}\n",
		"name: x\nlabels: {a: null}\n",
		"name: x\nnamed: {a: {port: 1, note: null}}\n",
		"name: x\ntags: [a, null]\n",
	} {
		if err := Load(write(t, contents), &fixture.Fixture{}); !errors.Is(err, ErrInvalidSettings) {
			t.Errorf("Load(%q) = %v; want ErrInvalidSettings", contents, err)
		}
	}
	// The text "null", quoted, is a string.
	var settings fixture.Fixture
	if err := Load(write(t, "name: 'null'\nfuture: null\n"), &settings); err != nil || settings.GetName() != "null" {
		t.Fatalf("Load() = %v, %v", &settings, err)
	}
}

func TestLoadReportsViolationPosition(t *testing.T) {
	err := Load(write(t, "name: current\nchild:\n  port: 0\n"), &fixture.Fixture{})
	if !errors.Is(err, ErrInvalidSettings) || !strings.Contains(err.Error(), "settings.yaml:3:9") {
		t.Fatalf("Load() = %v", err)
	}
	if rules := settingstest.RuleIDs(t, err); !slices.Equal(rules, []string{"int32.gte"}) {
		t.Fatalf("rule IDs %v, want [int32.gte]", rules)
	}
}

func TestDecodeLeavesRulesToValidate(t *testing.T) {
	var settings fixture.Fixture
	if err := Decode(write(t, "name: ''\n"), &settings); err != nil {
		t.Fatal(err)
	}
	if err := Validate(&settings); !errors.Is(err, ErrInvalidSettings) {
		t.Fatalf("Validate() = %v", err)
	}
}

func TestLoadRejectsMultipleDocuments(t *testing.T) {
	err := Load(write(t, "name: a\n---\nname: b\n"), &fixture.Fixture{})
	if !errors.Is(err, ErrMultipleDocuments) {
		t.Fatalf("Load() = %v", err)
	}
}

func TestRedactKeepsTheStageOnly(t *testing.T) {
	for _, test := range []struct {
		contents string
		want     string
	}{
		{contents: "name: [", want: "could not decode fixture settings file"},
		{contents: "name: a\n---\nname: b\n", want: "fixture settings file must contain one YAML document"},
		{contents: "name: secret-value\nchild: {port: 0}\n", want: "invalid fixture settings"},
	} {
		if got := Redact("fixture", Load(write(t, test.contents), &fixture.Fixture{})).Error(); got != test.want {
			t.Errorf("Redact() = %q, want %q", got, test.want)
		}
	}
	if got := Redact("fixture", Load(filepath.Join(t.TempDir(), "missing"), &fixture.Fixture{})).Error(); got != "could not read fixture settings file" {
		t.Errorf("Redact() = %q", got)
	}
}
