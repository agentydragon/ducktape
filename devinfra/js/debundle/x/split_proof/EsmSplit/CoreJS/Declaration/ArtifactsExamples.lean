import EsmSplit.CoreJS.Declaration.Artifacts

namespace CoreJS.DeclarationArtifactsExamples

open ESTree

private def binding (name : String) : Expr :=
  .identifier { name, binding := some .module }

private def stringLiteral (value : String) : Literal :=
  { value := some (.string value) }

private def program (body : Array ModuleItem) : Program :=
  { body := body.map ({ span := none, item := · }), sourceType := .module }

private def declaration (kind : VariableKind) (name : String) (init : Option Expr) : VariableDeclaration :=
  { kind, declarations := #[{ span := none, id := .identifier { name, binding := some .module }, init }] }

private def exportDecl (decl : Option Declaration) (specs : Array ExportSpecifier) : ModuleItem :=
  .exportNamed { declaration := decl, specifiers := specs, source := none, attributes := #[] }

private def exampleCheck (request : String) : Bool :=
  let sourceX := ModuleItem.statement (.declaration (.variable (declaration .var "x" none)))
  let exportY := exportDecl (some (.variable (declaration .const "y" (some (binding "x"))))) #[]
  let source := program #[sourceX, exportY]
  let req := ModuleItem.import_
    { specifiers := #[.named (.string (stringLiteral "shared name")) { name := "x" }],
      source := stringLiteral request, attributes := #[] }
  let exp := exportDecl none #[{ local_ := .identifier { name := "x" }, exported := .string (stringLiteral "shared name") }]
  let files : Files :=
    Std.TreeMap.ofList [("main/entry.mjs", program #[req, exportY]), ("lib/side.mjs", program #[sourceX, exp])]
  let B : EsmSplit.Bundle :=
    [{ src := "var x;", defs := ["x"] },
      { src := "export const y = x;", defs := ["y"], eager := ["x"], exports := [("y", some "y")] }]
  let P : EsmSplit.Plan :=
    { entry := "main/entry.mjs",
      mods :=
        [⟨"main/entry.mjs", [1], [("lib/side.mjs", ["x"])], []⟩,
          ⟨"lib/side.mjs", [0], [], [("shared name", "x")]⟩] }
  (DeclarationArtifacts.check source files [.varDecl "x", .decl .const "y" (.var "x")] B P).isOk

-- A nested request imports the live cell under its glue alias. Resolving from the root
-- instead would silently name the wrong module for the second request.
#guard exampleCheck "../lib/side.mjs"

#guard !exampleCheck "./lib/side.mjs"

#guard !exampleCheck "../../lib/side.mjs"

end CoreJS.DeclarationArtifactsExamples
