module

import Operations.Test.Fixtures.LiveThrowFixture
import Operations.Graph.Realization
import Operations.Startup.Transfer
import Operations.LinkedExchange
import Operations.ConstantCallPlacement
import EsmSplit.CoreJS.Modules.LinkWorld
import EsmSplit.CoreJS.Machine.Machine
import EsmSplit.CoreJS.Equivalence.SyntaxMatch
import EsmSplit.ESTree.Map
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
      let .behavioral plan := final.layout.proof |
        throw (IO.userError "expected an all-outcomes exchange")
      unless plan.strength == .allOutcomes do throw (IO.userError "exchange had only an observation")
      let ⟨tree, checked⟩ ← IO.ofExcept (← stage root name input initial final final)
      have _installed := (checked.down.strict start accepted).installed
      let decoded ← IO.ofExcept (decode input final tree)
      let installed ← IO.ofExcept (CoreJS.LinkedInput.installTemplates decoded final.templates)
      let links ← IO.ofExcept (CoreJS.LinkedBehavior.checkProbePair initial.installed installed)
      let before := (CoreJS.unitsOf links.before.linked).filter fun u => !u.stmt.inert
      let after := (CoreJS.unitsOf links.after.linked).filter fun u => !u.stmt.inert
      let some plan := CoreJS.ExchangeScript.scriptFor before after | throw (IO.userError "missing array script")
      unless plan.length == 2 do throw (IO.userError s!"expected two array exchanges, got {plan.length}")
      let .ok _ := MachineExchange.checkStepsFor (LinkedExchange.step? links.before.ready) before after (some plan)
        | throw (IO.userError "machine refused the staged array exchanges")

open CoreJS

/-- Inspect real allocations. Both expressions have identical anonymous syntax
after lowering; only their lexical sites can distinguish them. -/
private def checkClosures (program : Program) (parts : Nat × Nat := (2, 3)) : IO Unit := do
  let .ok () state := Machine.runProgram World.probe [] 100 program |
    throw (IO.userError "expected the factory to run")
  let functions := state.heap.toList.flatMap fun region =>
    region.toList.filterMap fun obj => do
      let some (.closure f _ _) := obj.code | none
      guard f.sourceSite.isSome
      return f
  let [factory, left, right] := functions |
    throw (IO.userError "missing allocated callable sites")
  unless factory.sourceSite == some (1, 1) && left.sourceSite == some (1, parts.1) &&
      right.sourceSite == some (1, parts.2) do
    throw (IO.userError s!"wrong closure sites: {functions.map Func.sourceSite}")
  let .mk name kind self params body _ := left | throw (IO.userError "expected ordinary function")
  let moved := Func.mk name kind self params body right.sourceSite
  unless (SyntaxMatch.funcEq left right).isNone && (SyntaxMatch.funcEq moved right).isSome do
    throw (IO.userError "expected only the lexical part to distinguish the two expressions")

/-- Swap just the two anonymous ranges in the reparsed file. The stale
tree still lowers and runs; exact physical readback must reject it. -/
private def staleSites (input : GraphInput) (initial final : GraphState) (tree : Readback) : IO Unit := do
  let some file := tree.files.get? pair | throw (IO.userError "missing moved file")
  let collect : ESTree.Map.Hooks (StateM (List (Option ESTree.Span))) := {
    function := fun f => do
      if f.id.isNone then modify (f.span :: ·)
      return f
    taggedQuasi := pure }
  let [some b, some a] := ((file.body.mapM fun top =>
    ESTree.Map.moduleItem collect top.item).run []).2 | throw (IO.userError "expected two anonymous functions")
  let swap : ESTree.Map.Hooks Id := {
    function := fun f => { f with span := if f.span == some a then some b else if f.span == some b then some a else f.span }
    taggedQuasi := pure }
  let altered := { file with body := file.body.map fun top =>
    { top with item := ESTree.Map.moduleItem swap top.item } }
  let stale := { tree with files := tree.files.insert pair altered }
  checkClosures (← IO.ofExcept (decode input final stale)) (3, 2)
  if (check input initial final stale).isOk then
    throw (IO.userError "accepted stale lexical parts on equal-body closures")

private def callableSites (root : System.FilePath) : IO Unit := do
  let input ← IO.ofExcept (add {} entry
    "export {}; function factory(){return [function(){/*a*/return 1}, function(){/*b*/return 1}]} export const result = factory();")
  let initial ← IO.ofExcept (GraphState.init [] entry input)
  let final ← IO.ofExcept ((initial.apply (.move ⟨entry, pair, [1], .exact []⟩) []).mapError (·.reason))
  let ⟨tree, _⟩ ← IO.ofExcept (← stage root "sites" input initial final final)
  let decoded ← IO.ofExcept (decode input final tree)
  checkClosures initial.checked.program
  checkClosures decoded
  staleSites input initial final tree
  -- The moved declaration is now the first unit in pair.mjs. Only change
  -- its CoreJS site; everything else, including its body, stays identical.
  let some owner := decoded.find pair | throw (IO.userError "factory did not move")
  let [(id, .funDecl (.mk n k self ps body _))] := owner.body |
    throw (IO.userError "expected a concrete declaration in pair.mjs")
  for wrong in [none, some (0, 1), some (1, 2)] do
    let altered := { owner with body := [(id, .funDecl (.mk n k self ps body wrong))] }
    let modules := decoded.modules.map fun m => if m.name == pair then altered else m
    if (ConstructedOutput.checkDecodedOutput (.ok { decoded with modules }) final.checked.program).isOk then
      throw (IO.userError "accepted an absent or tampered declaration site")
  -- Compact trees without spans use traversal ordinals for deferred code.
  -- These must never become ordinary callable source sites.
  let some file := tree.files.get? pair | throw (IO.userError "missing moved file")
  let strip : ESTree.Map.Hooks Id := { span := fun _ => none, function := pure, taggedQuasi := pure }
  let compact := { file with body := file.body.map fun top =>
    { top with item := ESTree.Map.moduleItem strip top.item } }
  let missing := { tree with files := tree.files.insert pair compact }
  let _ ← IO.ofExcept (decode input final missing)
  if (check input initial final missing).isOk then
    throw (IO.userError "range-free fallback matched a lexical source site")

/-- The call proof must work for a real lexical site as well as for a
synthetic declaration built with the default site. -/
private def constantCallSites : IO Unit := do
  let input ← IO.ofExcept (add {} entry
    "function make() { return 1; } const retained = make(); const moved = 'marker'; export { retained, moved };")
  let state ← IO.ofExcept (GraphState.init [] entry input)
  let some owner := state.installed.find entry | throw (IO.userError "missing entry")
  let (id, .funDecl (.mk name kind self params body (some _))) :: rest := owner.body |
    throw (IO.userError "expected a ranged function declaration")
  let synthetic := { owner with body := (id, .funDecl (.mk name kind self params body)) :: rest }
  for module in [owner, synthetic] do
    let program := { state.installed with modules := state.installed.modules.map fun m =>
      if m.name == entry then module else m }
    let link ← IO.ofExcept (LinkedBehavior.checkLink program)
    let [call, marker] := (unitsOf link.linked).filter fun u => !u.stmt.inert |
      throw (IO.userError "expected the call and marker")
    unless (ConstantCallPlacement.exchanged? link.ready [call, marker] [marker, call]).isSome do
      throw (IO.userError "expected one exact call exchange")

private def test (root : System.FilePath) : IO Unit := do
  constantCallSites
  let scalars := "const scale = 3; const offset = 5;"
  let array := "const values = [2, 4];"
  scalarPair root "array-first" (scalars ++ array) [2]
  scalarPair root "array-last" (array ++ scalars) [1, 2]
  callableSites root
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

/-- Neither closure runs at startup. A write via the exported alias
distinguishes two bindings that both start at one. -/
private def observeReader (p : Program) (expected : Float) : IO Unit := do
  let some cells := LinkedBehavior.exports World.probe p | throw (IO.userError "missing exports")
  let some reader := cells.lookup "read" | throw (IO.userError "missing reader")
  let some writer := cells.lookup "write" | throw (IO.userError "missing writer")
  let .ok () s := Machine.runProgram World.probe [] 100 p | throw (IO.userError "startup failed")
  let probe : M World.probe (Val × Val) := do
    let read ← readCell reader
    let before ← Machine.call 50 read .undef []
    discard <| Machine.call 50 (← readCell writer) .undef []
    return (before, ← Machine.call 50 read .undef [])
  let .ok (.num 1, .num after) _ := probe s | throw (IO.userError "unexpected initial read or call failure")
  unless after == expected do throw (IO.userError "wrong value after aliased write")

private def retainedReader (root : System.FilePath) : IO Unit := do
  let input ← IO.ofExcept (add {} entry
    "import {live as current, change as write} from './library.mjs'; export {write}; export const read = () => current;")
  let input ← IO.ofExcept (add input library
    "export let live = 1; export let twin = 1; export function change() { live = 2; }")
  let initial ← IO.ofExcept (GraphState.init [] entry input)
  let final ← IO.ofExcept ((initial.apply (.move ⟨library, pair, [0, 1, 2], .exact []⟩) []).mapError (·.reason))
  let ⟨tree, _⟩ ← IO.ofExcept (← stage root "reader" input initial final final)
  observeReader (← IO.ofExcept (decode input final tree)) 2
  -- Keep the reader's code and local spelling. Only change the provider cell.
  let text ← IO.FS.readFile (root / "reader" / entry)
  let changed := text.replace "live as current" "twin as current"
  if changed == text then throw (IO.userError s!"missing reader import in {text}")
  let parsed ← IO.ofExcept (NativeJs.resolveSource changed)
  let wrong := { tree with files := tree.files.insert entry parsed.program }
  observeReader (← IO.ofExcept (decode input final wrong)) 1
  let .error "reread output differs from the constructed CoreJS program" := check input initial final wrong |
    throw (IO.userError "expected an identity mismatch for the redirected reader")

/-- Moving the whole lexical block before an inert declaration preserves normal
startup. Entering that block allocates a local, so the full-head purity check
alone cannot certify one tick. Successful scope entry supplies that bound. -/
private def orderedFirstTick (root : System.FilePath) (name block : String) : IO Unit := do
  let input ← IO.ofExcept (add {} entry ("export var idle; " ++ block))
  let target := "block.mjs"
  let ops := [Operation.batch [⟨entry, target, [1], .declared []⟩] [(entry, [target])] .checked]
  match start : GraphState.init [] entry input with
  | .error why => throw (IO.userError why)
  | .ok initial =>
    match accepted : applyAll (fun s op => GraphState.apply s op []) initial ops with
    | .error why => throw (IO.userError (toString why))
    | .ok final =>
      let source ← IO.ofExcept final.originalLink
      let links : LinkedBehavior.CheckedProbePair final.installed final.layout.installed :=
        ⟨source.link, ← IO.ofExcept final.layout.link⟩
      let layout : CheckedSchedule final.promises final.installed final.layout.installed :=
        ⟨links, final.layout.proof⟩
      let display := final.startupDisplay
      let base := referenceWorld final.promises
      let run := ReferenceRun.of links.before final.promises base display
      let ⟨normal, exactLevel⟩ ← IO.ofExcept (run.strictSource layout.proof.strength)
      if OrderedMachine.sameStart (unitsOf links.before.linked) (unitsOf links.after.linked) then
        throw (IO.userError "expected different first actions")
      let decision := layout.prepareStartup normal exactLevel
      let ⟨startup, result⟩ ← IO.ofExcept (show Except String { hit // decision.atReference = .ok hit } from
        match decision.atReference with
        | .ok hit => .ok ⟨hit, rfl⟩
        | .error why => .error why)
      let ⟨family⟩ ← IO.ofExcept (decision.publicationFamily (by rw [result]; rfl))
      let ⟨tree, checked⟩ ← IO.ofExcept (← stage root name input initial final final)
      let realized := checked.down.strict start accepted
      let output ← IO.ofExcept realized.output
      let files := final.readback (placementOnly := false) checked.down.decoded realized.installed
        (fun _ => ⟨_, _, startup.down⟩)
      let published := files.publishStartup family
      have _normalOnDisk := published.startup rfl output.val output.property.1
      match final.layout.proof with
      | .ordered _ =>
        have onDisk := published.family output.val output.property.1
        have _exports := onDisk.sameExports
        have _allOnDisk (w : World) (hw : HostPromise.Worlds final.promises w) (d : Display) (n : Nat) :
            Machine.runProgram w d n final.installed = Machine.runProgram w d n output.val :=
          MachineCheckpoint.transfer (onDisk.before w hw d n)
        pure ()
      | .initial _ | .certified _ | .behavioral .. => throw (IO.userError "expected an ordered placement")
      let world := (ReferenceRun.select links.before final.promises base).1
      for p in [final.installed, output.val] do
        let .fuel := Machine.runProgram world display 1 p |
          throw (IO.userError "expected both first ticks to exhaust fuel")
        let .ok () state := Machine.runProgram world display referenceFuel p |
          throw (IO.userError "reference startup did not complete")
        unless state.jobs.isEmpty do throw (IO.userError "reference startup left pending jobs")

private def suite (root : System.FilePath) : IO Unit := do
  orderedFirstTick root "first-tick" "{ let local = 1; }"
  orderedFirstTick root "two-let" "{ let a = 1; let b = 2; }"
  orderedFirstTick root "mixed" "{ let a = 1; 0; }"
  test root
  retainedReader root
  nested root "nested" ""
  -- Same spelling, but the nested function now captures a parameter.
  nested root "shadow" "seed"

end EsmSplit.Approaches.Operations.GraphRealization

public def main (args : List String) : IO Unit := do
  match args with
  | [] => IO.FS.withTempDir EsmSplit.Approaches.Operations.GraphRealization.suite
  | ["live-throw", source, out, work] =>
    let result ← EsmSplit.Approaches.Operations.LiveThrowFixture.stage source out work
      EsmSplit.Approaches.Operations.LiveThrowFixture.observe
    IO.ofExcept result
  | _ => throw (IO.userError "expected no arguments or live-throw SOURCE OUT WORK")
