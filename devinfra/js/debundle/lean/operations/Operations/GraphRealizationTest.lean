module

import Operations.GraphRealization
import EsmSplit.CoreJS.ExactProjectedSwap
import EsmSplit.CoreJS.LinkWorld
import EsmSplit.ESTreeEmit
import EsmSplit.ModuleFiles
import NativeJs.Input

namespace EsmSplit.Approaches.Operations.GraphRealization

open ModuleFiles

private def add (input : GraphInput) (name text : String) : Except String GraphInput := do
  let parsed ← NativeJs.resolveSource text
  input.push (← GraphModule.fromAST name parsed.program)

private def entry := "entry.mjs"
private def library := "library.mjs"
private def pair := "pair.mjs"
private def last := "last.mjs"

private def inputGraph : Except String GraphInput := do
  let input ← add {} entry "import { answer } from './library.mjs'; export const result = answer;"
  add input library
    "const a = 7; const b = 7; const c = 7; function tag(strings) { return 1; } export const answer = a + b + c + tag`x`;"

private def first : Operation := .move ⟨library, pair, [0, 2], .exact []⟩
private def renameScalar : Operation := .rename ⟨pair, "c", "forwarded"⟩
private def forward (ordinal : Nat) : Operation := .move ⟨pair, last, [ordinal], .exact []⟩

/-- Print modules and run the checker inside the staging callback, before
promotion. A mismatched tree is itself checked against its own author first. -/
private def stage (root : System.FilePath) (name : String) (input : GraphInput)
    (initial author expected : GraphState) :
    IO (Except String (Σ tree : Readback, PLift (Checked input initial expected tree))) := do
  let parts ← author.checked.parts.mapM fun part => do
    let programs ← IO.ofExcept (ESTreeEmit.corePrograms ⟨part.file.name, part.modules⟩
      author.nodes part.file.source (some part.file.name) part.renames.display)
    pure ({ programs, source := part.file.source, sourceNodes := part.file.nodes,
            renames := part.renames } : OutputPart)
  certifyOutput parts (root / name) (root / "work") fun tree => do
    let _ ← IO.ofExcept (check input initial author tree)
    pure <| do
      let evidence ← check input initial expected tree
      return ⟨tree, evidence⟩

/-- Count exchanges on the linked readback of the accepted move. Neither
ordered links nor a weaker pivot proof would establish this check. -/
private def scalarPair (root : System.FilePath) (name source : String) (units : List Nat) : IO Unit := do
  let input ← IO.ofExcept (add {} entry (source ++ " export const total = values[0] * scale + values[1] * offset;"))
  let ops := [Operation.move ⟨entry, "moved.mjs", units, .exact []⟩]
  match start : GraphState.init [] entry input with
  | .error why => throw (IO.userError why)
  | .ok initial =>
    match accepted : applyAll (fun s op => GraphState.apply s op []) initial ops with
    | .error why => throw (IO.userError (toString why))
    | .ok final =>
      let .behavioral .allOutcomes _ := final.layout.proof |
        throw (IO.userError "expected an all-outcomes exchange")
      let ⟨tree, checked⟩ ← IO.ofExcept (← stage root name input initial final final)
      have _installed := (checked.down.strict start accepted).installed
      let decoded ← IO.ofExcept (decode input final tree)
      let installed ← IO.ofExcept (CoreJS.LinkedInput.installTemplates decoded final.templates)
      let links ← IO.ofExcept (CoreJS.LinkedBehavior.checkProbePair initial.installed installed)
      let before := (CoreJS.unitsOf links.before.linked).filter fun u => !u.stmt.inert
      let after := (CoreJS.unitsOf links.after.linked).filter fun u => !u.stmt.inert
      match CoreJS.ExactProjectedSwap.checkScheduleSteps links.before.ready before after with
      | .error why => throw (IO.userError why.reason)
      | .ok (steps, _) =>
        unless steps == 2 do throw (IO.userError s!"expected two array exchanges, got {steps}")

private def test (root : System.FilePath) : IO Unit := do
  let scalars := "const scale = 3; const offset = 5;"
  let array := "const values = [2, 4];"
  scalarPair root "array-first" (scalars ++ array) [2]
  scalarPair root "array-last" (array ++ scalars) [1, 2]
  let input ← IO.ofExcept inputGraph
  match start : GraphState.init [] entry input with
  | .error why => throw (IO.userError why)
  | .ok initial =>
    let ops := [first, renameScalar, forward 2]
    match accepted : applyAll (fun s op => GraphState.apply s op []) initial ops with
    | .error why => throw (IO.userError (toString why))
    | .ok final =>
      let ⟨tree, checked⟩ ← IO.ofExcept (← stage root "strict" input initial final final)
      have result : Realized input initial final ops tree := checked.down.strict start accepted
      have _installed := result.installed
      let decoded ← IO.ofExcept (decode input final tree)
      let installed ← IO.ofExcept (CoreJS.LinkedInput.installTemplates decoded final.templates)
      unless installed.modules.length == decoded.modules.length + 1 do
        throw (IO.userError "reinstallation did not add the live template provider")
      let text ← IO.FS.readFile (root / "strict" / last)
      unless text.contains "forwarded" do throw (IO.userError "missing private rename in last.mjs")
      let some file := tree.files.get? last | throw (IO.userError "missing output file last.mjs")
      let physical ← IO.ofExcept (ESTreeUnits.nodes file)
      let logical ← IO.ofExcept (ESTreeUnits.nodes (restore final last file))
      -- The entry consumes two IDs. Library ordinal 2 is graph ID 4,
      -- executable rank 0 and physical slot 0 in last.mjs.
      let site ← IO.ofExcept (locate initial final last physical logical
        (CoreJS.LinkedInput.executableSlots physical) 4 0)
      unless site.val.source == library && site.val.ordinal.toNat == 2 && site.val.slot == 0 do
        throw (IO.userError "wrong original or physical coordinate")
      let retained := [first, forward 1, renameScalar, forward 2]
      let step := leveled (fun s : GraphState => s.layout.strength) (·.apply · [])
      match run : applyKeepGoing step (initial, #[]) retained with
      | ((kept, _levels), refused) =>
        unless refused.map (·.operation) == [2] do throw (IO.userError "wrong retained log")
        let ⟨_, evidence⟩ ← IO.ofExcept (← stage root "kept" input initial kept kept)
        have _realized := evidence.down.keepGoing (existing := []) start run
      -- Same filenames and equal-valued declarations, but the other
      -- declaration is forwarded. This is valid under its own accepted log.
      let other ← IO.ofExcept ((applyAll (·.apply · []) initial
        [first, renameScalar, forward 0]).mapError toString)
      let rejected ← stage root "wrong-owner" input initial other final
      if rejected.isOk || (← (root / "wrong-owner").pathExists) then
        throw (IO.userError "published an equal-valued declaration under the wrong owner")
      -- Same IDs, owners and restored CoreJS, but the accepted rename was
      -- silently dropped. Require failure at the physical spelling check.
      let unrenamed ← IO.ofExcept ((applyAll (·.apply · []) initial [first, forward 2]).mapError toString)
      let .error why ← stage root "stale-spelling" input initial unrenamed final |
        throw (IO.userError "published an unrenamed tree for a renamed log")
      unless why.contains "requested display" && !(← (root / "stale-spelling").pathExists) do
        throw (IO.userError s!"expected a display refusal before promotion, got {why}")

private def nested (root : System.FilePath) (label params : String) : IO Unit := do
  let target := "sub/factory.mjs"
  let input ← IO.ofExcept (add {} entry
    ("const seed = 7; function make(" ++ params ++ ") { return function () { return seed; }; } export const read = make();"))
  let move : Operation := .move ⟨entry, target, [0, 1], .exact []⟩
  let ops := [move, .rename ⟨target, "seed", "initial"⟩]
  match start : GraphState.init [] entry input with
  | .error why => throw (IO.userError why)
  | .ok initial =>
    match accepted : applyAll (fun s op => GraphState.apply s op []) initial ops with
    | .error why => throw (IO.userError (toString why))
    | .ok final =>
      let ⟨tree, checked⟩ ← IO.ofExcept (← stage root label input initial final final)
      have _realized : Realized input initial final ops tree := checked.down.strict start accepted
      if !params.isEmpty then return
      -- At the factory slot alone, even the unrenamed syntax restores
      -- to the right identity. It must still fail the forward check.
      let moved ← IO.ofExcept ((initial.apply move []).mapError (·.reason))
      let ⟨stale, _⟩ ← IO.ofExcept (← stage root "before-rename" input initial moved moved)
      let some file := stale.files.get? target | throw (IO.userError "missing moved factory")
      let physical ← IO.ofExcept (ESTreeUnits.nodes file)
      let logical ← IO.ofExcept (ESTreeUnits.nodes (restore final target file))
      let .error why := locate initial final target physical logical
          (CoreJS.LinkedInput.executableSlots physical) 1 1 |
        throw (IO.userError "accepted stale nested capture")
      unless why.contains "requested display" do throw (IO.userError why)

private def suite (root : System.FilePath) : IO Unit := do
  test root
  nested root "nested" ""
  -- Same spelling, but the nested function now captures a parameter.
  nested root "shadow" "seed"

end EsmSplit.Approaches.Operations.GraphRealization

public def main : IO Unit :=
  IO.FS.withTempDir EsmSplit.Approaches.Operations.GraphRealization.suite
