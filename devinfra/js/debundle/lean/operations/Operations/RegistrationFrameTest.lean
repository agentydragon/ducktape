module

import Operations.Graph
import Operations.NormalExport
import Operations.RegistrationFrame
import EsmSplit.CoreJS.ExactProjectedSwap
import NativeJs.Input

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations
open EsmSplit.Approaches.Operations.RegistrationFrame

private abbrev host (fail : Bool) : World where
  σ := List String
  init := []
  step := fun _ _ _ s => (.unknown "unexpected primitive", s)
  hostRef := fun
    | .binding "register", s => some (.identity "register", s)
    | _, _ => none
  talk := fun
    | .host "register" (.prim .undef) [.handle k] false, s =>
      (.call (.handle k) (.prim .undef) [.prim (.bool true)], s ++ ["register"])
    | .value (.prim (.bool true)), s =>
      if fail then (.throw (.prim (.str "failed")), s ++ ["throw"])
      else (.done (.prim (.bool true)), s ++ ["return"])
    | .threw _, s => (.done (.prim (.bool false)), s ++ ["callback threw"])
    | _, s => (.unknown "unexpected reply", s)

-- Preserve decoder-assigned unit identities when exchanging the two declarations.
private def exchange (decl rhs : String) : IO (Program × Program) := do
  let parsed ← IO.ofExcept (NativeJs.resolveSource (
    "export let live = false; function reader(next) { live = " ++ rhs ++ "; return live; } " ++
    "const saved = register; " ++ decl ++ " export const result = saved(reader); " ++
    "export const seen = live;"))
  let file ← IO.ofExcept (GraphModule.fromAST "main.mjs" parsed.program (some parsed.writtenImports.toList))
  let input ← IO.ofExcept (({} : GraphInput).push file)
  let graph ← IO.ofExcept (GraphState.init [] file.name input)
  let p := graph.installed
  let [m] := p.modules | throw (IO.userError "expected a single decoded module")
  let [live, reader, saved, pivot, call, seen] := m.body | throw (IO.userError "unexpected decoder units")
  return (p, { p with modules := [{ m with body := [live, reader, saved, call, pivot, seen] }] })

private def check {p q : Program} (pair : CheckedProbePair p q) : Option (Certificate p q) := do
  let [live, reader, saved, pivot, call, seen] := unitsOf pair.before.linked | none
  check? pair [live, reader, saved] pivot call [seen]

private def observe (p : Program) (fail : Bool) : IO Unit := do
  let some names := exports (host fail) p | throw (IO.userError "link failed")
  let some live := names.lookup "live" | throw (IO.userError "missing live")
  let some result := names.lookup "result" | throw (IO.userError "missing result")
  let some seen := names.lookup "seen" | throw (IO.userError "missing seen")
  let final ← match runProgram (host fail) [] 100 p with
    | .ok () t => do
      unless !fail && t.world.state == ["register", "return"] &&
          NormalExport.value t result == some (.bool true) && NormalExport.value t seen == some (.bool true) do
        throw (IO.userError "normal registration did not resume its suffix")
      pure t
    | .throw (.str "failed") t => do
      unless fail && t.world.state == ["register", "throw"] &&
          t.cellAt result == some ⟨none, false⟩ && t.cellAt seen == some ⟨none, false⟩ do
        throw (IO.userError "abrupt registration ran its suffix")
      pure t
    | _ => throw (IO.userError "registration did not reach a supported reply")
  unless NormalExport.value final live == some (.bool true) do
    throw (IO.userError "lost the callback write")
  match fromW (.handle 0) final with
  | .ok (.obj address) resolved =>
    match callFn 100 (.obj address) .undef [.bool false] resolved with
    | .ok (.bool false) t =>
      unless NormalExport.value t live == some (.bool false) do
        throw (IO.userError "the retained callback did not write live again")
    | _ => throw (IO.userError "retained call failed")
  | _ => throw (IO.userError "callback not retained")

private theorem admitted (w : World) : HostPromise.Worlds [] w := by simp [HostPromise.Worlds]

public def main : IO Unit := do
  let decl := "const flag = true;"
  let (p, q) ← exchange decl "next"
  let pair ← IO.ofExcept (checkProbePair p q)
  let some proof := check pair | throw (IO.userError "private frame rejected the decoded crossing")
  let _normal := proof.normal
  for program in [p, q] do
    observe program false
    observe program true
  let failed := atThrow (w := host true) proof.cell (.str "failed")
  if early : failed (runProgram (host true) [] 100 p) = some (some (.bool proof.flag)) then
    if late : failed (runProgram (host true) [] 100 q) = some none then
      let _refuted := proof.notAllOutcomes (admitted (host true)) early late
      pure ()
    else throw (IO.userError "the delayed cell was not in TDZ at throw")
  else throw (IO.userError "the early cell did not hold the literal at throw")

  -- The callback now reads the private flag before writing live. The
  -- alternate schedule hits TDZ; the host catches it and returns false.
  let (unsafeEarly, unsafeLate) ← exchange decl "flag"
  let unsafePair ← IO.ofExcept (checkProbePair unsafeEarly unsafeLate)
  if (check unsafePair).isSome then throw (IO.userError "callback capture passed the frame check")
  let some mismatch := NormalExport.refute? (admitted (host false)) [] unsafeEarly unsafeLate "live" 100
    | throw (IO.userError "the captured flag did not distinguish live")
  unless mismatch.before == .bool true && mismatch.after == .bool false &&
      mismatch.right.world.state == ["register", "callback threw"] do
    throw (IO.userError "expected the early live write and late callback throw")

  -- A var initialized with its link-time value really does commute,
  -- including at low fuel and on the registration throw.
  let (a, b) ← exchange "var flag = undefined;" "next"
  let exactPair ← IO.ofExcept (checkProbePair a b)
  let some ⟨same⟩ := StateMatch.probe exactPair.before.ready exactPair.after.ready
    | throw (IO.userError "different hoists")
  let .ok ⟨runs⟩ := ExactProjectedSwap.checkSchedule exactPair.before.ready
      (unitsOf exactPair.before.linked) (unitsOf exactPair.after.linked)
    | throw (IO.userError "the idempotent crossing did not prove exact")
  let _all : ScheduleEquivalent .allOutcomes (HostPromise.Worlds []) a b := by
    intro w _ d n
    rw [run_after_link _ (exactPair.before.forWorld w d), run_after_link _ (exactPair.after.forWorld w d)]
    change runUnits _ _ (linkState w d exactPair.before.ready) =
      runUnits _ _ (linkState w d exactPair.after.ready)
    rw [← same]
    exact runs w d n
  for program in [a, b] do
    observe program false
    observe program true
