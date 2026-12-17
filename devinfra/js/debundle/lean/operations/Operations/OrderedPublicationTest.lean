module

import Operations.MachineCallBoundary
import Operations.MachineReplyPrefix
import Operations.OrderedPublication
import EsmSplit.CoreJS.Machine
import NativeJs.Input

public section

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

private def readPublic (lookup : Name → Option Addr) (name : Name) : M World.probe Val := do
  let some addr := lookup name | unknown s!"missing export {name}"
  readCell addr

/-- Hold the callback across a throw. The next call must return the very
object thrown by the first call. Read the mutable binding by its alias. -/
private def twice (lookup : Name → Option Addr) : M World.probe (List Val) := do
  let bump ← readPublic lookup "bump"
  let .error token ← attempt (Machine.call 64 bump .undef [.bool true]) | unknown "expected a throw"
  let first ← readPublic lookup "now"
  let again ← Machine.call 64 bump .undef [.bool false]
  unless token == again && (token matches .obj _) do unknown "lost token identity"
  return [first, ← readPublic lookup "now"]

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
    match resolved : EntryExports.resolve m.name before.linked with
    | .error why => throw (IO.userError why)
    | .ok names =>
      let .isTrue unique := (inferInstance : Decidable (names.map Prod.fst).Nodup)
        | throw (IO.userError "ambiguous public names")
      have transfer := GraphState.orderedClient ordered (before := before)
        (List.mem_of_find?_eq_some found) resolved unique Machine.call 64 twice
      let run := fun p => runPublicClient p m.name [] Machine.call 64 twice
      match done : run state.installed with
      | .ok outcome final =>
        have _candidate := (transfer outcome final).mp done
        unless outcome matches .ok [.num 1, .num 2] do throw (IO.userError "wrong client reads")
      | _ => throw (IO.userError "client stopped")
      let .ok (.ok [.num 1, .num 2]) _ := run state.layout.installed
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
      let .ok (.ok [.num 0, .num 0]) _ := run (ambiguous true) | throw (IO.userError "expected stale reads")
      let .ok (.ok [.num 1, .num 2]) _ := run (ambiguous false) | throw (IO.userError "expected live reads")

/-- The original startup returns. A later choice of dispatch can throw
after the initializer's callee writes an export and before its result is set. -/
private def dispatch (raises : Bool) (fuel : Nat) : Call World.probe := fun callee receiver args => do
  let result ← Machine.call fuel callee receiver args
  -- Saving the callback returns an object. Only the call that ran it may throw.
  let saved := (result matches .obj _)
  modifyState fun s => { s with out := s.out.push (if saved then "saved" else "called") }
  if raises && !saved then throwVal result else pure result

/-- Use the evaluated arguments and remaining budget at the actual
machine boundary. Only the event and the choice to raise are injected. -/
private def instrument (raises : Bool) (a : MachineCallBoundary.Request World.probe) : M World.probe Val :=
  dispatch raises (a.spare + 3) a.callee .undef a.args

private def publication {units : List LinkedUnit} {s : State World.probe}
    (site : MachineCallBoundary.Segment 62 units s) (raises : Bool) :=
  MachineSites.checkpoint 64 (site.resume (instrument raises site.request))

private def machineEnding (chain raises : Bool) (p : Program) : IO (Res World.probe Unit) := do
  let linked ← IO.ofExcept (checkLink p)
  let some count := (OrderedMachine.active linked).findIdx? (fun u =>
      u.stmt matches .decl .const _ (.call _ _))
    | throw (IO.userError "missing publication call")
  let first ← IO.ofExcept (MachineCallBoundary.findCall linked 62 count)
  if chain then
    let saved ← IO.ofExcept (first.segment.next (instrument raises first.request) 0)
    unless saved.later.request.args == [saved.value] && saved.returned.out == #["saved"] do
      throw (IO.userError "lost saved callback or first event")
    return publication saved.later raises
  unless first.request.args.isEmpty do throw (IO.userError "unexpected direct arguments")
  return publication first.segment raises

private def run (raises : Bool) (p : Program) :=
  attempt (link p >>= fun ms => DirectCallSchedule.run (dispatch raises) 64 (unitsOf ms))
    (initialState World.probe p.regions [])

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
  let first ← IO.ofExcept (MachineReplyPrefix.first pair.before pair.after 49 count)
  let second ← IO.ofExcept (first.next 0)
  let call := second.source.cut
  unless call.argument == first.source.cut.argument && names.lookup "result" == some call.result do
    throw (IO.userError "the second call lost the saved callback or result")
  match reply : second.source.cut.production with
  | .ok (.num 4) written =>
    have _runs := second.runs reply
    for (program, site) in [(p, call), (q, second.candidate.cut)] do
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
        have observations := (GraphState.orderedPublication accepted verified ordered).2.2 before original
          (List.mem_of_find?_eq_some found) names resolved
        -- Normal startup leaves both cells holding 4. A later throw distinguishes them.
        if names.lookup "live" == names.lookup "result" then throw (IO.userError "aliased live and result")
        let world := (HostPromise.premisesFor state.promises).startupWorld deployment.world
        for p in [state.installed, startup.candidate] do
          let .ok () final := Machine.runProgram world state.startupDisplay referenceFuel p
            | throw (IO.userError "machine startup did not complete")
          checkCells names p final false
        if chain then checkChain state.installed startup.candidate names
        let log := if chain then #["saved", "called"] else #["called"]
        for raises in [false, true] do
          match done : run raises state.installed with
          | .ok outcome final =>
            have _transfer : ∃ exported, names.Perm exported ∧
                PublicEnding state.layout.installed exported [] (dispatch raises) 64 outcome final.out final.world
                  (fun a => readCell a final) := by
              obtain ⟨_, exported, _, perm, same⟩ := observations
              exact ⟨exported, perm, (same _ _ _ _ _ _).mp ⟨final, done, rfl, rfl, fun _ _ => rfl⟩⟩
            for p in [state.installed, startup.candidate] do
              let t ← match ← machineEnding chain raises p with
                | .ok () t => do
                  if raises then throw (IO.userError "machine lost post-write throw")
                  pure t
                | .throw (.num 4) t => do
                  unless raises do throw (IO.userError "unexpected machine throw")
                  pure t
                | _ => throw (IO.userError "incomplete machine publication")
              unless t.out == log do throw (IO.userError "wrong machine event order")
              checkCells names p t raises
              let .ok exit s := run raises p | throw (IO.userError "unexpected stop")
              unless s.out == log && (if raises then exit matches .error (.num 4) else exit matches .ok ()) do
                throw (IO.userError "wrong effects or exit")
              checkCells names p s raises
          | _ => throw (IO.userError "missing original ending")

def main : IO Unit := do
  repeatedCalls
  checkPublication false
  checkPublication true

end
