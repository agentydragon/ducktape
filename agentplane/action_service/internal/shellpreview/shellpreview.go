// Package shellpreview redraws the command an Action recorded so an operator can read it.
//
// The redraw is layout only: the statements it parses are unchanged, so the text an operator reads
// runs the same command. A payload that does not parse is reported as no preview rather than
// half-redrawn, which keeps the recorded command authoritative where a formatter cannot help - a
// truncated fragment, SQL handed to psql -c, or a quoted body holding zsh-only expansions.
package shellpreview

import (
	"bytes"
	"encoding/json"
	"path"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// MaxCommandText bounds the parse: a payload this size is a data dump rather than a command, and
// no one means to read a megabyte of shell inside an action card.
const MaxCommandText = 1 << 20

// shells are the interpreters whose -c argument is shell text and nothing else.
var shells = map[string]bool{
	"sh": true, "bash": true, "dash": true, "ksh": true, "mksh": true, "zsh": true,
}

// Command is a recorded command redrawn for reading.
type Command struct {
	// Program names the interpreter receiving Text as its -c argument, such as "bash -lc", and is
	// empty when the recorded command is shell in its own right, as an SSH exec records it.
	Program string
	// Text is the shell, one statement per line.
	Text string
	// Changed says the redraw moved bytes around, so a caller can say that in its own words.
	Changed bool
}

// FromArguments redraws the command argument of a recorded exec-shaped Action. The second result is
// false when the arguments hold no command, hold too much to parse, or do not parse as shell.
func FromArguments(arguments []byte) (Command, bool) {
	var args map[string]json.RawMessage
	if json.Unmarshal(arguments, &args) != nil {
		return Command{}, false
	}
	return FromCommand(args["command"])
}

// FromCommand redraws one recorded command value: the argv array a pod exec records, or the single
// string an SSH server hands to a login shell.
func FromCommand(raw json.RawMessage) (Command, bool) {
	if len(raw) == 0 {
		return Command{}, false
	}
	var argv []string
	if json.Unmarshal(raw, &argv) == nil {
		return fromArgv(argv)
	}
	var text string
	if json.Unmarshal(raw, &text) != nil {
		return Command{}, false
	}
	redrawn, ok := redraw(text)
	if !ok {
		return Command{}, false
	}
	return Command{Text: redrawn, Changed: redrawn != text}, true
}

// fromArgv redraws an argv array. An interpreter's -c argument is shell, so it is shown as shell
// under the program that runs it; any other argv is shown as one quoted command line, which is how
// a shell would receive it. Joining the elements with a bare space would corrupt the command, so
// each element keeps the quoting the shell needs.
func fromArgv(argv []string) (Command, bool) {
	if len(argv) == 0 {
		return Command{}, false
	}
	if len(argv) == 3 && runsShell(argv[0], argv[1]) {
		redrawn, ok := redraw(argv[2])
		if !ok {
			return Command{}, false
		}
		return Command{Program: argv[0] + " " + argv[1], Text: redrawn, Changed: redrawn != argv[2]}, true
	}
	quoted := make([]string, 0, len(argv))
	for _, arg := range argv {
		safe, err := syntax.Quote(arg, syntax.LangBash)
		if err != nil {
			return Command{}, false
		}
		quoted = append(quoted, safe)
	}
	line := strings.Join(quoted, " ")
	redrawn, ok := redraw(line)
	if !ok {
		return Command{}, false
	}
	return Command{Text: redrawn, Changed: redrawn != line}, true
}

// runsShell says whether program takes script as a -c argument. The recorder keeps the tag the
// caller used, so sh, /usr/bin/bash and a login shell each appear.
func runsShell(program, option string) bool {
	if !shells[path.Base(program)] {
		return false
	}
	return option == "-c" || option == "-lc" || option == "-xc"
}

// redraw re-lays out shell the way shfmt does with a two-space indent and a space after a
// redirection operator, which is also what the browser-side formatter of the same parser emits.
// A redraw is refused unless it parses, prints identically a second time, and holds the same
// statements as the text it came from.
func redraw(text string) (string, bool) {
	if text == "" || len(text) > MaxCommandText {
		return "", false
	}
	file, err := parse(text)
	if err != nil {
		return "", false
	}
	before, err := statements(file)
	if err != nil {
		return "", false
	}
	redrawn, err := render(file)
	if err != nil {
		return "", false
	}
	again, err := parse(redrawn)
	if err != nil {
		return "", false
	}
	if stable, err := render(again); err != nil || stable != redrawn {
		return "", false
	}
	after, err := statements(again)
	if err != nil || after != before {
		return "", false
	}
	return redrawn, true
}

func parse(text string) (*syntax.File, error) {
	parser := syntax.NewParser(syntax.KeepComments(true))
	return parser.Parse(strings.NewReader(text), "")
}

func render(file *syntax.File) (string, error) {
	var out bytes.Buffer
	err := syntax.NewPrinter(syntax.Indent(2), syntax.SpaceRedirects(true)).Print(&out, file)
	return out.String(), err
}
