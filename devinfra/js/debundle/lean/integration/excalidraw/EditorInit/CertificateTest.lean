import EditorInit.Certificate

open CoreJS EsmSplit.Approaches.Operations EditorInit

private def inspect (state : GraphState) := startupCertificate (world := World.probe) state []
  (by intro p hp; simp at hp)

private def refused (state : GraphState) (reason : String) : IO Unit := do
  match inspect state with
  | .error message => unless message == reason do throw (IO.userError message)
  | .ok _ => throw (IO.userError s!"expected refusal: {reason}")

def main : IO Unit := do
  let name := "main.js"
  let file ← IO.ofExcept (GraphModule.fromAST name { body := #[], sourceType := .module, sourceText := some "" })
  let input ← IO.ofExcept (({} : GraphInput).push file)
  let state ← IO.ofExcept (GraphState.init [] name input)
  let certificate ← IO.ofExcept (inspect state)
  unless (SyntaxMatch.programEq certificate.candidate state.installed).isSome do
    throw (IO.userError "wrong candidate for identity placement")
  refused { state with parts := state.parts.map fun p => {p with standIn := true} }
    "certificate startup requires a fully lowered graph"
  refused { state with parts := state.parts.map fun p => {p with modules := []} }
    "published layout differs from the checked installed program"
  let other ← IO.ofExcept (GraphState.init [.standardGlobals] name input)
  refused other "certificate startup requires the exact page host promises"
