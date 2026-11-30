import EsmSplit.Approaches.Operations.Move

namespace EsmSplit.Approaches.Operations

open CoreJS
open CoreJS.LinkedBehavior

private def source : Program :=
  { entry := "entry.mjs"
    modules :=
      [{ name := "entry.mjs"
         imports := []
         body :=
           [(0, .decl .const "helper" (.num 7)),
            (1, .decl .const "result" (.var "helper"))]
         exports := [("result", "result")] }] }

private def move : MoveOperation :=
  { source := "entry.mjs"
    target := "elements.mjs"
    units := [0]
    importOrder := [] }

private def forwardRead : Program :=
  { entry := "entry.mjs"
    modules :=
      [{ name := "entry.mjs"
         imports := []
         body :=
           [(0, .decl .const "helper" (.var "result")),
            (1, .decl .const "result" (.num 7))]
         exports := [("result", "result")] }] }

private def checkOutput (output : Program) : IO Unit := do
  unless output.evalOrder == ["elements.mjs", "entry.mjs"] do
    throw (IO.userError "the operation changed the requested module evaluation order")
  let some elements := output.find "elements.mjs" | throw (IO.userError "missing target module")
  let some entry := output.find "entry.mjs" | throw (IO.userError "missing entry module")
  unless elements.body.map Prod.fst == [0] && entry.body.map Prod.fst == [1] do
    throw (IO.userError "the operation assigned the wrong source units")
  unless entry.imports.map (·.source) == ["elements.mjs"] do
    throw (IO.userError "the operation did not infer the boundary import")
  let some exports := exports World.probe output | throw (IO.userError "output exports failed")
  let some ("result", resultCell) := exports.find? fun pair => pair.1 == "result"
    | throw (IO.userError "the operation changed the public export")
  let .ok () state := runProgram World.probe 16 output
    | throw (IO.userError "the moved bundle did not complete normally")
  let .ok (.num value) _ := readCell resultCell state
    | throw (IO.userError "the moved bundle did not publish a number")
  unless value == 7 do
    throw (IO.userError "the moved bundle changed its result")

def test : IO Unit := do
  let state := initial source
  let next ← IO.ofExcept (applyChecked state move)
  checkOutput next.program
  let some before := exports World.probe source | throw (IO.userError "source exports failed")
  let some after := exports World.probe next.program | throw (IO.userError "output exports failed")
  unless decide (before = after) do
    throw (IO.userError "the operation changed the public live cell")
  match applyChecked state { move with importOrder := ["runtime"] } with
  | .error "this move currently requires an empty dependency import order" => pure ()
  | _ => throw (IO.userError "a nonempty dependency order was accepted")
  match apply forwardRead { move with units := [1] } with
  | .error _ => pure ()
  | .ok _ => throw (IO.userError "a move that changes a forward read was accepted")

end EsmSplit.Approaches.Operations

def main : IO Unit :=
  EsmSplit.Approaches.Operations.test
