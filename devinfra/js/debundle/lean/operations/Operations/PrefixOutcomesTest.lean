module

import Operations.GraphRealization
import Operations.PrefixOutcomes
import Operations.RetainedAlias
import NativeJs.Input

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink EsmSplit.Approaches.Operations

private def source (denial : String) :=
  "export const marker = true; let live = false; " ++
  "function receive(value) { live = value; return live; } " ++
  "const question = ask; const saved = register; const allowed = question(marker); " ++
  "if (!allowed) { " ++ denial ++ " } export const result = saved(receive); " ++
  "export const seen = live; export { live as current };"

-- The corresponding Node fixture supplies these two functions by import.
private abbrev protocol (allow : Bool) : World where
  σ := List String
  init := []
  step := fun _ _ _ s => (.unknown "unexpected primitive", s)
  hostRef := fun
    | .binding "ask", s => some (.identity "ask", s)
    | .binding "register", s => some (.identity "register", s)
    | _, _ => none
  talk := fun
    | .host "ask" (.prim .undef) [.prim (.bool true)] false, [] =>
      (.done (.prim (.bool allow)), ["ask"])
    | .host "register" (.prim .undef) [.handle 0] false, ["ask"] =>
      (.call (.handle 0) (.prim .undef) [.prim (.bool true)], ["ask", "register"])
    | .value (.prim (.bool true)), ["ask", "register"] =>
      (.done (.prim (.bool true)), ["ask", "register", "reply"])
    | _, s => (.unknown "unexpected interaction", s)

private def delivery (p : Program) (d : Display) : IO Unit := do
  let w := protocol true
  let some cells := exports w p | throw (IO.userError "missing exports")
  let some live := cells.lookup "current" | throw (IO.userError "missing alias")
  let some seen := cells.lookup "seen" | throw (IO.userError "missing snapshot")
  match RetainedAlias.observe (w := w) p d 100 0 live 100 [.bool false] with
  | some (.ok (.bool true, .ok (.bool false), .bool false) t) =>
    unless t.cellAt seen == some ⟨some (.bool true), false⟩ &&
        t.world.state == ["ask", "register", "reply"] do
      throw (IO.userError "wrong registered callback or snapshot")
  | _ => throw (IO.userError "second delivery failed")

private def checkFiles (state : GraphState) {actual : Except String Program}
    (files : state.Readback false actual) (mutated : Bool) : IO Unit := do
  let pair ← IO.ofExcept (checkProbePair state.installed state.layout.installed)
  let cut ← IO.ofExcept (ExchangeCut.check pair 2)
  let d := state.startupDisplay
  let _ ← IO.ofExcept (PrefixOutcomes.checkBranch cut (protocol true) d 96 4 true)
  let evidence := PrefixOutcomes.check cut protocol d 96 4
  for p in [state.installed, state.layout.installed] do
    delivery p d
    match runProgram (protocol false) d 100 p with
    | .throw (.str "denied") t =>
      unless !mutated && t.world.state == ["ask"] do throw (IO.userError "unexpected denial")
    | .unknown reason t =>
      unless mutated && t.world.state == ["ask"] && (toString reason).contains "unanswered" do
        throw (IO.userError s!"unexpected stop: {reason}")
    | _ => throw (IO.userError "expected denial or unanswered branch")
  if mutated then
    unless evidence matches .error "denial did not throw before registration" do
      throw (IO.userError "accepted matching stops or refused the wrong branch")
  else
    let ⟨both⟩ ← IO.ofExcept evidence
    let _installed := PrefixOutcomes.installed (world := protocol) files files.installed both
    let _reverse ← IO.ofExcept (PrefixOutcomes.check (PrefixOutcomes.reverse cut) protocol d 96 4)
    if (PrefixOutcomes.check cut protocol d 0 4).isOk then
      throw (IO.userError "accepted exhaustion")

private def exercise (mutated : Bool) : IO Unit := do
  let denial := if mutated then "unanswered();" else "throw 'denied';"
  let parsed ← IO.ofExcept (NativeJs.resolveSource (source denial))
  let entry := "entry.mjs"
  let file ← IO.ofExcept (GraphModule.fromAST entry parsed.program (some parsed.writtenImports.toList))
  let input ← IO.ofExcept (({} : GraphInput).push file)
  let graph ← IO.ofExcept (GraphState.init [] entry input)
  let ops := [Operation.move ⟨entry, "callback.mjs", [1, 2], .exact []⟩,
    .rename ⟨"callback.mjs", "receive", "deliver"⟩]
  let state ← IO.ofExcept ((applyAll (·.apply · []) graph ops).mapError toString)
  unless state.startupDisplay.any (fun (_, name) => name == "deliver") do
    throw (IO.userError "missing accepted rename")
  let .isTrue strength := (inferInstance : Decidable (state.layout.strength = .allOutcomes))
    | throw (IO.userError "lost exact placement")
  let .isTrue empty := (inferInstance : Decidable (state.promises = []))
    | throw (IO.userError "unexpected promises")
  let checked := state.checked
  let mut outputParts : List EsmSplit.ModuleFiles.OutputPart := []
  for part in checked.parts do
    let programs ← IO.ofExcept (EsmSplit.ESTreeEmit.corePrograms ⟨part.file.name, part.modules⟩
      checked.nodes part.file.source (some part.file.name) part.renames.display)
    outputParts := outputParts ++ [{
      programs
      source := part.file.source
      sourceNodes := part.file.nodes
      constructorOffsets := part.file.constructorOffsets
      writtenImports := part.file.writtenImports
      standIn := part.standIn
      renames := part.renames
    }]
  IO.FS.withTempDir fun root => do
    let result ← EsmSplit.ModuleFiles.certifyOutput (α := Unit)
        outputParts (root / "out") (root / "work") fun printed => do
      IO.ofExcept (ConstructedOutput.checkNoWrittenImports printed.writtenImports)

      unless printed.files.size == 2 && (printed.files.get? "callback.mjs").isSome do
        throw (IO.userError "incorrect retained output")
      let actual := GraphRealization.decode input state printed
      let ⟨decoded⟩ ← IO.ofExcept (ConstructedOutput.checkDecodedOutput actual checked.program)
      let ⟨installed⟩ ← IO.ofExcept (state.checkInstallation actual)
      match normal : runProgram (protocol true) state.startupDisplay 100 state.installed with
      | .ok () final =>
        have allowed : HostPromise.Worlds state.promises (protocol true) := by
          rw [empty]
          simp [HostPromise.Worlds]
        have holds : Strength.Holds .allOutcomes (HostPromise.Worlds state.promises)
            state.installed state.layout.installed := strength ▸ state.layout.holds
        have startup : MatchedStartup state.promises state.installed state.layout.installed state.startupDisplay :=
          ⟨_, _, final, allowed, certifiedStartup holds allowed normal⟩
        have files := state.readback (placementOnly := false) decoded installed (fun _ => startup)
        checkFiles state files mutated
        pure (.ok ())
      | _ => throw (IO.userError "grant did not complete")
    IO.ofExcept result

public def main : IO Unit := do
  exercise false
  exercise true
