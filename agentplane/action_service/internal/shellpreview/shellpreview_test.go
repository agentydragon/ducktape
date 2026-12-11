package shellpreview

import (
	"encoding/json"
	"strings"
	"testing"
)

func arguments(t *testing.T, command any) []byte {
	t.Helper()
	data, err := json.Marshal(map[string]any{"command": command})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestFromArgumentsRedrawsShell(t *testing.T) {
	recorded := "set -e; trap 'die' ERR; ( cd /tmp && ls ) | grep -c ."
	want := "set -e\ntrap 'die' ERR\n(cd /tmp && ls) | grep -c .\n"
	got, ok := FromArguments(arguments(t, recorded), ShellText)
	if !ok || got != (Command{Text: want, Changed: true}) {
		t.Fatalf("redraw = %+v, %v; want %q", got, ok, want)
	}
	twice, ok := FromArguments(arguments(t, got.Text), ShellText)
	if !ok || twice != (Command{Text: want}) {
		t.Errorf("second redraw = %+v, %v; want unchanged %q", twice, ok, want)
	}
}

func TestFromArgumentsShowsWrappedShellUnderItsProgram(t *testing.T) {
	args := arguments(t, []string{"/bin/sh", "-c", "echo one; echo two"})
	want := Command{Program: "/bin/sh -c", Text: "echo one\necho two\n", Changed: true}
	got, ok := FromArguments(args, ShellArgv)
	if !ok || got != want {
		t.Errorf("redraw = %+v, %v; want %+v", got, ok, want)
	}
}

func TestUnsupportedCommandsGetNoPreview(t *testing.T) {
	for _, tt := range []struct {
		name  string
		shape CommandShape
		value any
	}{
		{"empty argv", ShellArgv, []string{}},
		{"null script", ShellArgv, []any{"sh", "-c", nil}},
		{"not an interpreter", ShellArgv, []string{"psql", "-c", "SELECT id FROM t"}},
		{"nonstandard executable", ShellArgv, []string{"/opt/wrapper/bash", "-c", "echo one"}},
		{"wrapper with additional arguments", ShellArgv, []string{"sh", "-c", "echo one", "unused"}},
		{"POSIX shell with Bash syntax", ShellArgv, []string{"sh", "-c", "names=(hello world)"}},
		{"truncated if", ShellText, "if [ -e \"$file\" ]; then\n  echo present"},
		{"empty text", ShellText, ""},
		{"object instead of command", ShellText, map[string]string{"nested": "echo one"}},
		{"oversized shell", ShellText, "echo " + strings.Repeat("x", MaxCommandText)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got, ok := FromArguments(arguments(t, tt.value), tt.shape); ok {
				t.Errorf("unexpected preview: %q", got.Text[:min(100, len(got.Text))])
			}
		})
	}
}
