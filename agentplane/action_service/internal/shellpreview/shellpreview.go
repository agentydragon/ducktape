// Package shellpreview formats recorded shell for display. The original arguments remain
// authoritative; preserving parsed structure does not preserve line-sensitive behavior.
package shellpreview

import (
	"bytes"
	"encoding/json"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// MaxCommandText bounds the parser and the structural comparison.
const MaxCommandText = 64 << 10

type CommandShape int

const (
	ShellText CommandShape = iota + 1
	ShellArgv
)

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

// FromArguments formats the command field using the shape declared by its recorded contract.
func FromArguments(arguments []byte, shape CommandShape) (Command, bool) {
	var args struct {
		Command json.RawMessage
	}
	if json.Unmarshal(arguments, &args) != nil || len(args.Command) > MaxCommandText {
		return Command{}, false
	}
	var original, program string
	dialect := syntax.LangBash
	switch shape {
	case ShellText:
		if json.Unmarshal(args.Command, &original) != nil {
			return Command{}, false
		}
	case ShellArgv:
		var argv []*string
		if json.Unmarshal(args.Command, &argv) != nil || len(argv) != 3 ||
			argv[0] == nil || argv[1] == nil || argv[2] == nil {
			return Command{}, false
		}
		switch *argv[0] {
		case "sh", "/bin/sh", "/usr/bin/sh":
			dialect = syntax.LangPOSIX
		case "bash", "/bin/bash", "/usr/bin/bash":
		default:
			return Command{}, false
		}
		switch *argv[1] {
		case "-c", "-lc", "-xc":
		default:
			return Command{}, false
		}
		program, original = *argv[0]+" "+*argv[1], *argv[2]
	default:
		return Command{}, false
	}
	formatted, ok := redraw(original, dialect)
	if !ok {
		return Command{}, false
	}
	return Command{Program: program, Text: formatted, Changed: formatted != original}, true
}

// redraw re-lays out shell the way shfmt does with a two-space indent and a space after a
// redirection operator, which is also what the browser-side formatter of the same parser emits.
// A redraw is refused unless it parses, prints identically a second time, and holds the same
// statements as the text it came from.
func redraw(text string, dialect syntax.LangVariant) (string, bool) {
	if text == "" || len(text) > MaxCommandText {
		return "", false
	}
	file, err := parse(text, dialect)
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
	again, err := parse(redrawn, dialect)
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

func parse(text string, dialect syntax.LangVariant) (*syntax.File, error) {
	parser := syntax.NewParser(syntax.KeepComments(true), syntax.Variant(dialect))
	return parser.Parse(strings.NewReader(text), "")
}

func render(file *syntax.File) (string, error) {
	var out bytes.Buffer
	err := syntax.NewPrinter(syntax.Indent(2), syntax.SpaceRedirects(true)).Print(&out, file)
	return out.String(), err
}
