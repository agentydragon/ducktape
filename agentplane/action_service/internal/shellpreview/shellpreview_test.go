package shellpreview

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestFromCommandRedrawsOneStatementPerLine(t *testing.T) {
	recorded := "set -e; trap 'die' ERR; ( cd /tmp && ls ) | grep -c ."
	arg, err := json.Marshal(recorded)
	if err != nil {
		t.Fatal(err)
	}
	command, ok := FromCommand(arg)
	if !ok {
		t.Fatalf("recorded shell reported unformattable: %q", recorded)
	}
	want := "set -e\ntrap 'die' ERR\n(cd /tmp && ls) | grep -c .\n"
	if command.Text != want || !command.Changed || command.Program != "" {
		t.Errorf("redraw = %q changed=%v program=%q; want %q", command.Text, command.Changed, command.Program, want)
	}
}

func TestFromArgumentsShowsWrappedShellUnderItsProgram(t *testing.T) {
	arguments := "{" + "\"name\":\"postgres-1\",\"command\":[\"sh\",\"-c\",\"echo one; echo two\"]}"
	command, ok := FromArguments([]byte(arguments))
	if !ok {
		t.Fatalf("pod exec payload reported unformattable: %s", arguments)
	}
	if command.Program != "sh -c" || command.Text != "echo one\necho two\n" {
		t.Errorf("redraw = %+v; want program %q over two statements", command, "sh -c")
	}
}

func TestFromArgumentsQuotesEveryElementOfOtherArgv(t *testing.T) {
	arguments := "{" + "\"name\":\"api-1\",\"command\":[\"kubectl\",\"-n\",\"prod\",\"get\",\"pods\",\"-o\"," + "\"jsonpath={.items[*].metadata.name}\"]}"
	command, ok := FromArguments([]byte(arguments))
	if !ok {
		t.Fatalf("argv payload reported unformattable: %s", arguments)
	}
	if command.Program != "" {
		t.Errorf("program = %q; want none for a bare argv", command.Program)
	}
	if !strings.Contains(command.Text, "kubectl") || !strings.Contains(command.Text, "jsonpath={.") {
		t.Errorf("redraw = %q; want the argv elements", command.Text)
	}
	if strings.Count(strings.TrimRight(command.Text, "\n"), "\n") != 0 {
		t.Errorf("redraw = %q; want one command line", command.Text)
	}
}

func TestRedrawKeepsTheStatements(t *testing.T) {
	records := []string{
		"echo 'Y2QgL3RtcCB8fCBmYWxzZQ==' | base64 -d | bash",
		"for f in $(ls); do if [ -s \"$f\" ]; then wc -l < \"$f\"; fi; done | sort -rn",
		"wget -qO- 'http://mimir/prometheus/api/v1/query?query=max%20by%20(pod)(up)' ; echo",
		"d=$(date -u +%FT%TZ); printf 'captured=%s\n' \"$d\" > results/probe.txt",
	}
	for _, recorded := range records {
		arg, err := json.Marshal(recorded)
		if err != nil {
			t.Fatal(err)
		}
		command, ok := FromCommand(arg)
		if !ok {
			t.Errorf("record reported unformattable: %q", recorded)
			continue
		}
		again, err := json.Marshal(command.Text)
		if err != nil {
			t.Fatal(err)
		}
		twice, ok := FromCommand(again)
		if !ok {
			t.Errorf("redraw of %q will not re-parse", recorded)
			continue
		}
		if twice.Text != command.Text || twice.Changed {
			t.Errorf("redraw is not a fixed point: %q then %q", command.Text, twice.Text)
		}
	}
}

func TestUnformattableCommandsGetNoPreview(t *testing.T) {
	oversized, err := json.Marshal("echo " + strings.Repeat("x", MaxCommandText))
	if err != nil {
		t.Fatal(err)
	}
	records := []struct{ name, arg string }{
		{"missing command key", "{" + "\"name\":\"api-1\"}"},
		{"empty argv", "{" + "\"command\":[]}"},
		{"command of another type", "{" + "\"command\":{\"not\":\"a command\"}}"},
		{"no text", "{" + "\"command\":\"\"}"},
		{"truncated if", "{" + "\"command\":\"if [ -e \\\\\"$csv\\\\\" ]; then\\\\n  echo gone\"}"},
		{"sql not shell", "{" + "\"command\":\"psql -c \\'WITH p AS (SELECT id FROM t) SELECT * FROM p\\'\"}"},
		{"over the size bound", string(oversized)},
	}
	for _, record := range records {
		if _, ok := FromArguments([]byte(record.arg)); ok {
			t.Errorf("%s got a preview: %s", record.name, record.arg)
		}
	}
}
