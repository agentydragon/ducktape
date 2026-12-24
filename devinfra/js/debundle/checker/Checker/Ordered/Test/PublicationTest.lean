module

import Checker.Test.Fixtures.SavedStartup
import Checker.Machine.Client
import Checker.Scalar.Tree
import Checker.Startup.Transfer
import Checker.Machine.Publication
import Checker.Machine.Sites
import Checker.Machine.Outer.Publication
import EsmSplit.CoreJS.Machine.Machine
import NativeJs.Input

public section

open Debundle.Request

open CoreJS CoreJS.LinkedBehavior Debundle.Checker

/-- Hold the callback across a throw. The next call must return the very
object thrown by the first call. Read the mutable binding by its alias. -/
private def twice (lookup : Name → Option Addr) : M World.probe (List Val) := do
  let bump ← MachineClient.read lookup "bump"
  let token ← MachineClient.catchUser (do
    let _ ← Machine.call 64 bump .undef [.bool true]
    unknown "expected bump to throw") pure
  let first ← MachineClient.read lookup "now"
  let again ← Machine.call 64 bump .undef [.bool false]
  unless token == again && (token matches .obj _) do unknown "lost token identity"
  return [first, ← MachineClient.read lookup "now"]

/-- Run the same client on independently decoded and reinstalled split files. -/
private def reinstalledCalls (input : GraphInput) (initial state : GraphState)
    (owner : CoreJS.Module) (member : owner ∈ state.before.modules) : IO Unit := do
  let pair ← IO.ofExcept (checkProbePair state.installed state.layout.installed)
  let src := pair.before.forWorld World.probe state.startupDisplay
  let .isTrue empty := decEq state.promises [] | throw (IO.userError "unexpected host promises")
  have admitted : HostPromise.Worlds state.promises World.probe := by rw [empty]; simp [HostPromise.Worlds]
  let .isTrue full := decEq state.layout.strength .allOutcomes | throw (IO.userError "weak move")
  let ⟨completed⟩ ← IO.ofExcept (checkLinkedStartup admitted src)
  let ⟨startup⟩ ← IO.ofExcept (checkStartupAt completed ⟨pair, state.layout.proof⟩ full)
  let parts ← IO.ofExcept (ScalarTree.outputParts input state)
  IO.FS.withTempDir fun root => do
    let verdict ← EsmSplit.ModuleFiles.certifyOutput (α := Unit) parts (root / "out") (root / "work") fun tree => do
      unless (tree.files.get? "token.mjs").isSome do throw (IO.userError "missing extracted module")
      let ⟨physical⟩ ← IO.ofExcept (GraphRealization.check input initial state tree)
      let actual := GraphRealization.decode input state tree
      let ⟨installed⟩ ← IO.ofExcept (state.checkInstallation actual)
      have files := state.readback (placementOnly := false) physical.decoded installed
        (fun _ => ⟨World.probe, referenceFuel, startup⟩)
      match rebuilt : reinstall actual state.templates with
      | .error why => throw (IO.userError why)
      | .ok output =>
        have strict : state.CertifiedOutput actual output := ⟨files, rebuilt⟩
        have normal : StartupAt state.promises state.installed output state.startupDisplay World.probe referenceFuel :=
          strict.target.symm ▸ startup
        let dst := (← IO.ofExcept (checkLink output)).forWorld World.probe state.startupDisplay
        match resolved : EntryExports.resolve owner.name src.linked with
        | .error why => throw (IO.userError why)
        | .ok rows =>
          let .isTrue unique := (inferInstance : Decidable (rows.map Prod.fst).Nodup)
            | throw (IO.userError "duplicate original name")
          have _same := MachineClient.installed strict normal src dst member resolved unique twice
          for result in [MachineClient.run src owner.name referenceFuel twice,
                         MachineClient.run dst owner.name referenceFuel twice] do
            let .ok [.num 1, .num 2] _ := result | throw (IO.userError "lost caught write or token identity")
          -- A finite sequence built with the existing state monad: each
          -- observation sees its predecessor's heap, even across the catch.
          let steps : List ((Name → Option Addr) → M World.probe Val) := [
            (fun ns => MachineClient.read ns "now"),
            (fun ns => do
              let _ ← MachineClient.invoke ns "bump" 64 .undef [.bool false]
              MachineClient.read ns "now"),
            (fun ns => MachineClient.catchUser (MachineClient.invoke ns "bump" 64 .undef [.bool true])
              (fun _ => MachineClient.read ns "now")),
            (fun ns => MachineClient.read ns "stable")]
          let sequence : (Name → Option Addr) → M World.probe (List Val) := fun ns => steps.mapM (fun action => action ns)
          have _trace := MachineClient.installed strict normal src dst member resolved unique sequence
          let .ok [.num 0, .num 1, .num 2, .num 0] _ := MachineClient.run dst owner.name referenceFuel sequence
            | throw (IO.userError "catch handler did not see the write or snapshot changed")
          let protect := fun (action : M World.probe Val) => MachineClient.catchUser action (fun _ => pure .null)
          let run := fun action => MachineClient.run dst owner.name referenceFuel (fun _ => protect action)
          let .unknown (.world _) _ := run (Machine.call 64 (.host "unresolved") .undef [])
            | throw (IO.userError "host stop reached user handler")
          let .unknown (.model _) _ := run (unknown "unsupported client operation")
            | throw (IO.userError "model stop reached user handler")
          let .throw (.error ..) _ := run (throwErr .reference "uninitialized")
            | throw (IO.userError "engine diagnostic reached user handler")
          let .fuel := run (Machine.call 0 .undef .undef [])
            | throw (IO.userError "exhausted call reached user handler")
          return .ok ()
    IO.ofExcept verdict

private def repeatedCalls : IO Unit := do
  let entry := "entry.mjs"
  let provider := "counter.mjs"
  let parse := fun (input : GraphInput) name source => do
    let parsed ← NativeJs.resolveSource source
    input.push (← GraphModule.fromAST name parsed.program (some parsed.writtenImports.toList))
  let input ← IO.ofExcept (parse {} entry
    "import { bump, live, stable } from './counter.mjs'; export { bump, live as now, stable };")
  let input ← IO.ofExcept (parse input provider
    ("const token = {}; export let live = 0; export const stable = 0; " ++
     "export function bump(fail) { live += 1; if (fail) throw token; return token; }"))
  let initial ← IO.ofExcept (GraphState.init [] entry input)
  let move := Operation.move ⟨provider, "token.mjs", [0], .exact []⟩
  let state ← IO.ofExcept ((initial.apply move []).mapError (·.reason))
  let .isTrue ordered := (inferInstance : Decidable ((state.layout.proof matches .ordered _) = true))
    | throw (IO.userError "expected an ordered client graph")
  let before ← IO.ofExcept (checkLink state.installed)
  match found : state.before.modules.find? (·.name == entry) with
  | none => throw (IO.userError "missing public entry")
  | some m =>
    reinstalledCalls input initial state m (List.mem_of_find?_eq_some found)
    match resolved : EntryExports.resolve m.name before.linked with
    | .error why => throw (IO.userError why)
    | .ok names =>
      let .isTrue unique := (inferInstance : Decidable (names.map Prod.fst).Nodup)
        | throw (IO.userError "ambiguous public names")
      let pair ← IO.ofExcept (checkProbePair state.installed state.layout.installed)
      let ⟨ready⟩ ← IO.ofExcept (MachineOuter.check (state.orderedLinks ordered) pair)
      have _same := MachineOuter.client_eq (state := state) ready (before := before) pair.after
        (List.mem_of_find?_eq_some found) resolved unique Machine.call 64 twice
      let .ok (.ok [.num 1, .num 2]) _ := MachineOuter.client before m.name Machine.call 64 twice
        | throw (IO.userError "machine client lost a live binding or object identity")
      let .ok (.ok [.num 1, .num 2]) _ := MachineOuter.client pair.after m.name Machine.call 64 twice
        | throw (IO.userError "client lost a live binding or object identity")
      -- Both copies of the malformed namespace have the same rows. Which
      -- cell answers to "now" depends on whether the duplicate comes first.
      let ambiguous := fun (first : Bool) => { state.layout.installed with modules := state.layout.installed.modules.map fun mod =>
        if mod.name != entry then mod else
          let extra := [("now", "stable")]
          { mod with exports := if first then extra ++ mod.exports else mod.exports ++ extra } }
      let some a := exports World.probe (ambiguous true) | throw (IO.userError "missing first table")
      let some b := exports World.probe (ambiguous false) | throw (IO.userError "missing second table")
      unless decide (a.Perm b) && !decide (a.map Prod.fst).Nodup do throw (IO.userError "wrong control")
      let stale ← IO.ofExcept (checkLink (ambiguous true))
      let live ← IO.ofExcept (checkLink (ambiguous false))
      let .ok (.ok [.num 0, .num 0]) _ := MachineOuter.client stale m.name Machine.call 64 twice
        | throw (IO.userError "expected stale reads")
      let .ok (.ok [.num 1, .num 2]) _ := MachineOuter.client live m.name Machine.call 64 twice
        | throw (IO.userError "expected live reads")

open MachinePublication (dispatch)

private def checkCells {w : World} (names : EntryExports.Bindings) (p : Program)
    (s : State w) (raises : Bool) : IO Unit := do
  let some cells := exports w p | throw (IO.userError "missing exports")
  for (name, expected) in [("live", some (.num 4 : Val)),
      ("result", if raises then none else some (.num 4)),
      ("done", if raises then none else some (.num 1))] do
    let some addr := names.lookup name | throw (IO.userError s!"missing source export {name}")
    unless cells.lookup name == some addr do throw (IO.userError s!"changed export address for {name}")
    let some cell := s.cellAt addr | throw (IO.userError s!"missing cell {name}")
    unless cell.value == expected do throw (IO.userError s!"wrong initialization or value of {name}")

private instance : DecidableEq World.probe.σ := inferInstanceAs (DecidableEq Unit)

private def checkChain (p q : Program) (names : EntryExports.Bindings) : IO Unit := do
  let pair ← IO.ofExcept (checkProbePair p q)
  let some count := (unitsOf pair.before.linked).findIdx? (fun u =>
      u.stmt matches .decl .const _ (.call _ [.var _]))
    | throw (IO.userError "missing save call")
  let first ← IO.ofExcept (MachineSites.first pair.before 49 count .lexical)
  let second ← IO.ofExcept (first.next 0 .lexical)
  let movedFirst ← IO.ofExcept (MachineSites.first pair.after 49 count .lexical)
  let moved ← IO.ofExcept (movedFirst.next 0 .lexical)
  let call := second.cut
  unless call.argument == first.cut.argument && names.lookup "result" == some call.result do
    throw (IO.userError "the second call lost the saved callback or result")
  match call.production with
  | .ok (.num 4) written =>
    unless moved.cut.production matches .ok (.num 4) _ do throw (IO.userError "the split callback changed its reply")
    for (program, site) in [(p, call), (q, moved.cut)] do
      let .fuel := site.resume (Machine.call 0 site.callee .undef [site.argument] site.atCall)
        | throw (IO.userError "an exhausted callback reached the suffix")
      let .ok () returned := site.resume (.ok (.num 4) written)
        | throw (IO.userError "the returned reply did not reach the suffix")
      let .throw (.num 4) stopped := site.resume (.throw (.num 4) written)
        | throw (IO.userError "the suffix ran after the callback threw")
      checkCells names program returned false
      checkCells names program stopped true
  | _ => throw (IO.userError "the nested callback did not return its write")

private def checkPublication (chain : Bool) : IO Unit := do
  let entry := "entry.mjs"
  let invoke := if chain then
      "function save(fn) { return fn; } function invoke(fn) { return fn(); } " ++
      "const saved = save(start); export const result = invoke(saved); "
    else "export const result = start(); "
  let parsed ← IO.ofExcept (NativeJs.resolveSource
    ("const seed = 3; export let live = seed; function start() { live += 1; return live; } " ++
     invoke ++ "export const done = 1;"))
  let file ← IO.ofExcept (GraphModule.fromAST entry parsed.program (some parsed.writtenImports.toList))
  let input ← IO.ofExcept (({} : GraphInput).push file)
  let initial ← IO.ofExcept (GraphState.init [] entry input)
  let op := Operation.move ⟨entry, "worker.mjs", [0], .exact []⟩
  let state ← IO.ofExcept ((initial.apply op []).mapError (·.reason))
  let .isTrue ordered := (inferInstance : Decidable ((state.layout.proof matches .ordered _) = true))
    | throw (IO.userError "expected an ordered layout")
  let deployment : WindowDeployment := { window := {}, startup := {}, checkStartup := true, json := .null }
  match accepted : state.checkDeploymentStartup deployment with
  | .error why => throw (IO.userError why)
  | .ok startup =>
    let before ← IO.ofExcept (checkLink state.installed)
    match found : state.before.modules.find? (·.name == entry) with
    | none => throw (IO.userError "missing entry")
    | some original =>
      match resolved : EntryExports.resolve original.name before.linked with
      | .error why => throw (IO.userError why)
      | .ok names =>
        -- Exercise eligibility with the checked raw program as the decode.
        have verified := startup.readback (actual := .ok state.checked.program) rfl
        let pair ← IO.ofExcept (checkProbePair state.installed state.layout.installed)
        let ⟨ready⟩ ← IO.ofExcept (MachineOuter.check (state.orderedLinks ordered) pair)
        have machine := (MachineOuter.publication accepted verified ordered ready).2.2 before original
          (List.mem_of_find?_eq_some found) names resolved
        -- Normal startup leaves both cells holding 4. A later throw distinguishes them.
        if names.lookup "live" == names.lookup "result" then throw (IO.userError "aliased live and result")
        let world := (HostPromise.premisesFor state.promises).startupWorld deployment.world
        for p in [state.installed, startup.candidate] do
          let .ok () final := Machine.runProgram world state.startupDisplay referenceFuel p
            | throw (IO.userError "machine startup did not complete")
          checkCells names p final false
        if chain then checkChain state.installed startup.candidate names
        let other ← IO.ofExcept (checkLink startup.candidate)
        let cert ← IO.ofExcept (MachinePublication.check before other 62 chain (.num 4))
        if (MachinePublication.check before other 62 chain (.num 5)).isOk then
          throw (IO.userError "accepted the wrong write")
        if (MachinePublication.check before other 62 (!chain) (.num 4)).isOk then
          throw (IO.userError "accepted the wrong callback route")
        let log := if chain then #["saved", "called"] else #["called"]
        for raises in [false, true] do
          let expected := fun (exit : Except Val Unit) =>
            if raises then exit matches .error (.num 4) else exit matches .ok ()
          match ran : attempt (MachineOuter.run (dispatch raises) 64 (unitsOf before.linked)) before.ready with
          | .ok outcome final =>
            unless final.out == log && expected outcome do throw (IO.userError "wrong source effects or exit")
            checkCells names state.installed final raises
            have _published : ∃ after : CheckedLink state.layout.installed World.probe [], ∃ exported,
                names.Perm exported ∧ MachineOuter.Ending after exported (dispatch raises) 64 outcome
                  final.out final.world (fun a => readCell a final) := by
              obtain ⟨after, exported, _, perm, same⟩ := machine
              exact ⟨after, exported, perm, (same _ _ _ _ _ _).mp ⟨final, ran, rfl, rfl, fun _ _ => rfl⟩⟩
          | _ => throw (IO.userError "ordered machine did not reach an ending")
          have _outcomes := cert.outcomes raises
          let t := cert.state raises
          unless t.out == log do throw (IO.userError "wrong machine event order")
          for p in [state.installed, startup.candidate] do checkCells names p t raises
          let .ok exit s := attempt (MachineOuter.run (dispatch raises) 64 (unitsOf other.linked)) other.ready
            | throw (IO.userError "candidate stopped")
          unless s.out == log && expected exit do throw (IO.userError "wrong candidate effects or exit")
          checkCells names startup.candidate s raises

def main : IO Unit := do
  repeatedCalls
  checkPublication false
  checkPublication true

end
