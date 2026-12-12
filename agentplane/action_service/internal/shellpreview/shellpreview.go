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
	// Program shows the shell invocation around Text, if the preview unwraps a script.
	// With positional arguments it marks where the script belongs with ‹script›.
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
	switch shape {
	case ShellText:
		var original string
		if json.Unmarshal(args.Command, &original) != nil {
			return Command{}, false
		}
		if argv := standaloneShellArgv(original); argv != nil {
			if command, ok := fromShellArgv(argv); ok {
				return command, true
			}
		}
		formatted, ok := redraw(original, syntax.LangBash)
		return Command{Text: formatted, Changed: ok && formatted != original}, ok
	case ShellArgv:
		var values []*string
		if json.Unmarshal(args.Command, &values) != nil {
			return Command{}, false
		}
		argv := make([]string, 0, len(values))
		for _, value := range values {
			if value == nil {
				return Command{}, false
			}
			argv = append(argv, *value)
		}
		return fromShellArgv(argv)
	default:
		return Command{}, false
	}
}

func fromShellArgv(argv []string) (Command, bool) {
	if len(argv) < 3 {
		return Command{}, false
	}
	var dialect syntax.LangVariant
	switch argv[0] {
	case "sh", "/bin/sh", "/usr/bin/sh":
		dialect = syntax.LangPOSIX
	case "bash", "/bin/bash", "/usr/bin/bash", "/usr/local/bin/bash", "/run/current-system/sw/bin/bash":
		dialect = syntax.LangBash
	default:
		return Command{}, false
	}
	i := 1
	commandString, shortOptions := false, false
	for ; i < len(argv); i++ {
		arg := argv[i]
		if arg == "--" {
			i++
			break
		}
		if strings.HasPrefix(arg, "+") && len(arg) > 1 {
			return Command{}, false
		}
		if arg == "-" || !strings.HasPrefix(arg, "-") {
			break
		}
		// Handle argument-free flags and common Bash startup switches. Unknown switches can
		// take an argument or change where the script comes from, so leave those as recorded.
		switch arg {
		case "--login", "--noprofile", "--norc":
			if dialect != syntax.LangBash || shortOptions {
				return Command{}, false
			}
			continue
		case "-o":
			// Recognize the common Bash pipeline setting as an option and its operand.
			if dialect != syntax.LangBash || i+1 >= len(argv) || argv[i+1] != "pipefail" {
				return Command{}, false
			}
			shortOptions = true
			i++
			continue
		}
		shortOptions = true
		for _, flag := range arg[1:] {
			if !strings.ContainsRune("cefluvx", flag) {
				return Command{}, false
			}
			commandString = commandString || flag == 'c'
		}
	}
	if !commandString || i == len(argv) {
		return Command{}, false
	}
	program := strings.Join(argv[:i], " ")
	script := argv[i]
	if i+1 < len(argv) {
		program += " ‹script›"
		for _, arg := range argv[i+1:] {
			quoted, err := syntax.Quote(arg, syntax.LangBash)
			if err != nil {
				return Command{}, false
			}
			program += " " + quoted
		}
	}
	formatted, ok := redraw(script, dialect)
	if !ok {
		return Command{}, false
	}
	return Command{Program: program, Text: formatted, Changed: formatted != script}, true
}

// Unwrap only a single literal invocation. Shell expansions and surrounding operations belong
// to the outer command and must remain visible.
func standaloneShellArgv(text string) []string {
	file, err := parse(text, syntax.LangBash)
	if err != nil || len(file.Stmts) != 1 || len(file.Last) != 0 {
		return nil
	}
	stmt := file.Stmts[0]
	call, ok := stmt.Cmd.(*syntax.CallExpr)
	if !ok || len(stmt.Comments) != 0 || len(stmt.Redirs) != 0 || len(call.Assigns) != 0 ||
		stmt.Negated || stmt.Background || stmt.Coprocess || stmt.Disown {
		return nil
	}
	argv := make([]string, 0, len(call.Args))
	for _, word := range call.Args {
		if len(word.Parts) != 1 {
			return nil
		}
		switch part := word.Parts[0].(type) {
		case *syntax.Lit:
			if strings.ContainsAny(part.Value, "\\*?[]{}~") {
				return nil
			}
			argv = append(argv, part.Value)
		case *syntax.SglQuoted:
			if part.Dollar {
				return nil
			}
			argv = append(argv, part.Value)
		case *syntax.DblQuoted:
			if part.Dollar {
				return nil
			}
			value := ""
			if len(part.Parts) > 0 {
				lit, ok := part.Parts[0].(*syntax.Lit)
				if len(part.Parts) != 1 || !ok || strings.ContainsRune(lit.Value, '\\') {
					return nil
				}
				value = lit.Value
			}
			argv = append(argv, value)
		default:
			return nil
		}
	}
	return argv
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
