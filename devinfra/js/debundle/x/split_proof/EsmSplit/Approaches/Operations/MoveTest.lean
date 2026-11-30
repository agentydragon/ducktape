import EsmSplit.Approaches.Operations.Move

namespace EsmSplit.Approaches.Operations

open CoreJS
open CoreJS.LinkedBehavior

private def source (body : List CoreJS.Stmt) : Program :=
  { entry := "entry.mjs"
    modules :=
      [{ name := "entry.mjs"
         imports := []
         body := (List.range body.length).zip body
         exports := [("result", "result")] }] }

private def extract (target : String) (units : List Nat) (importOrder : List String := []) :
    MoveOperation :=
  { source := "entry.mjs", target, units, importOrder }

private def checkModule (program : Program) (name : String) (units : List Nat)
    (imports : List Import) : IO Unit := do
  let some m := program.find name | throw (IO.userError s!"missing module {name}")
  unless m.body.map Prod.fst == units do
    throw (IO.userError s!"wrong source units in {name}")
  unless decide (m.imports = imports) do
    throw (IO.userError s!"wrong ordered binding imports in {name}")

private def checkResult (baseline output : Program) : IO Unit := do
  let some before := exports World.probe baseline | throw (IO.userError "source exports failed")
  let some after := exports World.probe output | throw (IO.userError "output exports failed")
  unless decide (before = after) do
    throw (IO.userError "the operation changed the public live cell")
  let some [("result", resultCell)] := some after
    | throw (IO.userError "the operation changed the public export")
  let .ok () state := runProgram World.probe 16 output
    | throw (IO.userError "the moved bundle did not complete normally")
  let .ok (.num value) _ := readCell resultCell state
    | throw (IO.userError "the moved bundle did not publish a number")
  unless value == 7 do
    throw (IO.userError "the moved bundle changed its result")

private def reject (state : ProvenCoreJS) (request : MoveOperation) (reason : String) : IO Unit := do
  match applyChecked state request with
  | .error actual =>
    unless actual.startsWith reason do
      throw (IO.userError s!"expected refusal starting with '{reason}', got '{actual}'")
  | .ok _ => throw (IO.userError s!"accepted invalid operation {repr request}")

private def testChain : IO Unit := do
  let baseline := source [.decl .const "a" (.num 7), .decl .const "b" (.var "a"),
    .decl .const "result" (.var "b")]
  let first := extract "a.mjs" [0]
  let second := extract "b.mjs" [1] ["a.mjs"]
  let movedA ← IO.ofExcept (applyChecked (initial baseline) first)
  checkModule movedA.program "a.mjs" [0] []
  checkModule movedA.program "entry.mjs" [1, 2] [⟨"a.mjs", [("a", "a")]⟩]
  checkResult baseline movedA.program
  let movedB ← IO.ofExcept (applyChecked movedA second)
  checkModule movedB.program "a.mjs" [0] []
  checkModule movedB.program "b.mjs" [1] [⟨"a.mjs", [("a", "a")]⟩]
  checkModule movedB.program "entry.mjs" [2] [⟨"b.mjs", [("b", "b")]⟩]
  unless movedB.program.evalOrder == ["a.mjs", "b.mjs", "entry.mjs"] do
    throw (IO.userError "wrong module evaluation order")
  checkResult baseline movedB.program
  reject movedA { first with target := "stale.mjs" } "source unit 0 belongs to `a.mjs`"
  reject movedA { second with source := "missing.mjs" } "the operation source `missing.mjs`"
  reject movedA { second with units := [1, 1] } "the operation selects a unit more than once"
  reject movedA { second with units := [] } "the operation must select at least one unit"
  reject movedA { second with units := [7] } "unknown source unit 7"
  reject movedA { second with target := "a.mjs" } "the operation target `a.mjs`"
  for order in [[], ["entry.mjs"], ["a.mjs", "a.mjs"], ["a.mjs", "unused.mjs"]] do
    reject movedA { second with importOrder := order } "dependency import order"

private def testRequestedOrder : IO Unit := do
  let baseline := source [.decl .const "a" (.num 7), .decl .const "x" (.num 8),
    .decl .const "b" (.var "a"), .decl .const "y" (.var "x"),
    .decl .const "result" (.var "b")]
  let movedA ← IO.ofExcept (applyChecked (initial baseline) (extract "a.mjs" [0]))
  let movedX ← IO.ofExcept (applyChecked movedA (extract "x.mjs" [1]))
  let movedPair ← IO.ofExcept (applyChecked movedX (extract "pair.mjs" [3, 2] ["x.mjs", "a.mjs"]))
  checkModule movedPair.program "pair.mjs" [2, 3] [⟨"x.mjs", [("x", "x")]⟩, ⟨"a.mjs", [("a", "a")]⟩]
  unless movedPair.program.evalOrder == ["x.mjs", "a.mjs", "pair.mjs", "entry.mjs"] do
    throw (IO.userError "the requested dependency order did not drive evaluation")
  checkResult baseline movedPair.program

def test : IO Unit := do
  testChain
  testRequestedOrder
  let forwardRead := source [.decl .const "a" (.var "b"), .decl .const "b" (.num 7),
    .decl .const "result" (.var "a")]
  reject (initial forwardRead) (extract "b.mjs" [1]) "plan failed the placement, linkage or scope checks"

end EsmSplit.Approaches.Operations

def main : IO Unit :=
  EsmSplit.Approaches.Operations.test
