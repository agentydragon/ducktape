module

import Operations.EnumCrossing
import Operations.Graph
import Operations.HostStopCrossing
import Operations.Reference
import EsmSplit.CoreJS.DenseArraySpread
import NativeJs.Input

open CoreJS EsmSplit.Approaches.Operations

private def parseMove (text : String) (move : MoveOperation) (ps : List HostPromise) : IO (Program × Program) := do
  let parsed ← IO.ofExcept (NativeJs.resolveSource text)
  let file ← IO.ofExcept (GraphModule.fromAST move.source parsed.program (some parsed.writtenImports.toList))
  let input ← IO.ofExcept (({} : GraphInput).push file)
  let graph ← IO.ofExcept (GraphState.init ps move.source input)
  let moved ← IO.ofExcept ((graph.apply (.move move) []).mapError (·.reason))
  return (graph.installed, moved.layout.installed)

private def checkSpread {w : World} (hw : HostPromise.Worlds [.nativeArrayIteration] w)
    (a b : Program) : IO Unit := do
  for p in [a, b] do
    let linked ← IO.ofExcept (LinkedBehavior.checkLink p)
    let some ⟨_native⟩ := nativeArrayIteration? (linked.forWorld w []).ready
      | throw (IO.userError "missing native iterator or next descriptor")
  let some ⟨_proof⟩ := HostStopCrossing.refute? hw .tdz "hook" a b "prefixes" 128
    | throw (IO.userError "expected TDZ versus the spread object at hook")

public def main (args : List String) : IO Unit := do
  let kind :: entry :: log :: keys := args | throw (IO.userError "expected kind, entry and operations")
  let json ← IO.ofExcept (Lean.Json.parse (← IO.FS.readFile log))
  let [move] := (← IO.ofExcept json.getArr?).toList | throw (IO.userError "expected one move")
  let source ← IO.ofExcept (move.getObjValAs? String "source")
  let target ← IO.ofExcept (move.getObjValAs? String "target")
  let units ← IO.ofExcept (move.getObjValAs? (List Nat) "units")
  let programs := parseMove (← IO.FS.readFile entry) {source, target, units}
  match kind, keys with
  | "enum", _ =>
    let (a, b) ← programs (EnumCrossing.promises keys)
    let some ⟨_proof⟩ := HostStopCrossing.refute? (EnumCrossing.admitted keys) .undefined "hook" a b "Kind" 128
      | throw (IO.userError "expected undefined versus the enum object at hook")
  | "spread", [] =>
    let (a, b) ← programs [.nativeArrayIteration]
    checkSpread (nativeIteration_sealed ECMAScriptStartup.world) a b
  | _, _ => throw (IO.userError "expected enum with absent keys or spread")
