// Package sqlconly keeps application queries in the sqlc inputs of migrated services.
package sqlconly

import (
	"go/ast"
	"slices"
	"strings"

	"golang.org/x/tools/go/analysis"
)

// services are the directories, relative to agentplane/, of the services whose queries sqlc generates.
var services = []string{
	"action_service", "app", "controlplane/environments", "controlplane/session_dispatcher", "egress",
	"github_observer", "history_service", "mcp_edge", "policy_controller", "sampler", "thread_service",
}

var Analyzer = &analysis.Analyzer{
	Name: "sqlconly",
	Doc:  "require generated queries for services using sqlc",
	Run:  run,
}

func run(pass *analysis.Pass) (any, error) {
	const root = "github.com/agentydragon/ducktape/agentplane/"
	path, ok := strings.CutPrefix(pass.Pkg.Path(), root)
	if !ok {
		return nil, nil
	}
	if !slices.ContainsFunc(services, func(service string) bool { return strings.HasPrefix(path+"/", service+"/") }) {
		return nil, nil
	}
	// Versioned migrations and test fixtures operate on schemas older than the generated queries.
	if strings.HasSuffix(path, "/migrations") || strings.Contains(path+"/", "/testing/") {
		return nil, nil
	}
	for _, file := range pass.Files {
		if ast.IsGenerated(file) || strings.HasSuffix(pass.Fset.PositionFor(file.Pos(), false).Filename, "_test.go") {
			continue
		}
		for node := range ast.Preorder(file) {
			sel, ok := node.(*ast.SelectorExpr)
			if !ok {
				continue
			}
			switch sel.Sel.Name {
			case "Exec", "ExecContext", "Query", "QueryContext", "QueryRow", "QueryRowContext", "Prepare", "PrepareContext":
				obj := pass.TypesInfo.ObjectOf(sel.Sel)
				if obj != nil && obj.Pkg() != nil && obj.Pkg().Path() == "database/sql" {
					pass.Reportf(sel.Sel.Pos(), "move this query into a named sqlc query and call the generated method")
				}
			}
		}
	}
	return nil, nil
}
