package shellpreview

import (
	"encoding/json"
	"reflect"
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
	if !ok || !reflect.DeepEqual(got, Command{Text: want, Changed: true}) {
		t.Fatalf("redraw = %+v, %v; want %q", got, ok, want)
	}
	twice, ok := FromArguments(arguments(t, got.Text), ShellText)
	if !ok || !reflect.DeepEqual(twice, Command{Text: want}) {
		t.Errorf("second redraw = %+v, %v; want unchanged %q", twice, ok, want)
	}
}

func TestFromArgumentsShowsWrappedShellUnderItsProgram(t *testing.T) {
	args := arguments(t, []string{"/bin/sh", "-c", "echo one; echo two"})
	want := Command{Program: "/bin/sh -c", Text: "echo one\necho two\n", Changed: true}
	got, ok := FromArguments(args, ShellArgv)
	if !ok || !reflect.DeepEqual(got, want) {
		t.Errorf("redraw = %+v, %v; want %+v", got, ok, want)
	}
}

func TestBashInvocations(t *testing.T) {
	for _, tt := range []struct {
		name    string
		shape   CommandShape
		value   any
		program string
	}{
		{"combined flags", ShellArgv, []string{"bash", "-euc", "echo one; echo two"}, "bash -euc"},
		{"separate flags", ShellArgv, []string{"/usr/local/bin/bash", "--noprofile", "-e", "-c", "echo one; echo two"}, "/usr/local/bin/bash --noprofile -e -c"},
		{"pipefail", ShellArgv, []string{"bash", "-o", "pipefail", "-c", "echo one; echo two"}, "bash -o pipefail -c"},
		{"SSH wrapper", ShellText, "bash -lc 'echo one; echo two'", "bash -lc"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			want := Command{Program: tt.program, Text: "echo one\necho two\n", Changed: true}
			got, ok := FromArguments(arguments(t, tt.value), tt.shape)
			if !ok || !reflect.DeepEqual(got, want) {
				t.Errorf("redraw = %+v, %v; want %+v", got, ok, want)
			}
		})
	}
}

func TestWrappedShellKeepsPositionalArgumentsSeparate(t *testing.T) {
	const script = `printf '%s' "$1"; echo done`
	want := Command{
		Program:             "sh -c",
		PositionalArguments: []string{"", "first line\nsecond 'line'\n"},
		Text:                "printf '%s' \"$1\"\necho done\n",
		Changed:             true,
	}
	got, ok := FromArguments(arguments(t, []string{"sh", "-c", script, "", want.PositionalArguments[1]}), ShellArgv)
	if !ok || !reflect.DeepEqual(got, want) {
		t.Errorf("redraw = %+v, %v; want %+v", got, ok, want)
	}
}

func TestSSHLeavesOuterShellOperationsVisible(t *testing.T) {
	for _, text := range []string{
		"bash -c 'echo one; echo two' > output",
		"bash -c 'echo one; echo two' && echo done",
		"bash -c \"$script\"",
		"STAGE=test bash -c 'echo one; echo two'",
	} {
		got, ok := FromArguments(arguments(t, text), ShellText)
		if !ok || got.Program != "" || !strings.Contains(got.Text, text) {
			t.Errorf("redraw of %q = %+v, %v; want the outer command visible", text, got, ok)
		}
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
		{"unknown switch", ShellArgv, []string{"bash", "-O", "extglob", "-c", "echo one"}},
		{"no command string switch", ShellArgv, []string{"bash", "-e", "example.sh"}},
		{"nonstandard executable", ShellArgv, []string{"/opt/wrapper/bash", "-c", "echo one"}},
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
