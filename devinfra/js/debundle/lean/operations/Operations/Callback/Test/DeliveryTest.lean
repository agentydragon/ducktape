module

import Operations.Callback.Delivery
import NativeJs.Input

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink EsmSplit.Approaches.Operations
open EsmSplit.Approaches.Operations.CallbackDelivery EsmSplit.Approaches.Operations.ProtocolBranching

private inductive Mode where
  | ordinary | caught | propagate | twice | wrongSlot | unlisted | unanswered
  deriving DecidableEq

private def Mode.firstThrows (mode : Mode) : Bool :=
  mode == .caught || mode == .propagate

private abbrev host (mode : Mode) : World where
  σ := List String
  init := []
  step := fun _ _ _ s => (.unknown "unexpected primitive", s)
  hostRef := fun
    | .binding "register", s => some (.identity "register", s)
    | .binding "report", s => some (.identity "report", s)
    | _, _ => none
  talk := fun
    | .host "register" (.prim .undef) [.handle slot] false, [] =>
      let use := if mode == .wrongSlot then slot + 1 else slot
      (.call (.handle use) (.prim .undef) [.prim (.bool mode.firstThrows)], ["register"])
    | .value (.prim (.bool false)), ["register"] =>
      if mode == .twice then
        (.call (.handle 0) (.prim .undef) [.prim (.bool true)], ["register", "again"])
      else (.done (.prim (.bool true)), ["register", "returned"])
    | .threw (.prim (.str "delivery")), s =>
      if mode == .propagate then (.throw (.prim (.str "delivery")), s ++ ["rethrow"])
      else (.done (.prim (.bool true)), s ++ ["caught"])
    | .host "report" (.prim .undef) [.prim (.bool b)] false, s =>
      if mode == .unanswered then (.unknown "unanswered report", s)
      else (.done (.prim (.num 7)), s ++ [if b then "true" else "false"])
    | _, s => (.unknown "unexpected request", s)

private def stage : IO GraphState := do
  let text := "export const marker = true; export let live = null; " ++
    "function receive(next) { live = next; if (next) throw 'delivery'; return next; } " ++
    "const saved = register; const notify = report; export const result = saved(receive); " ++
    "export const seen = live; export const receipt = notify(seen); export { live as current };"
  let parsed ← IO.ofExcept (NativeJs.resolveSource text)
  let entry := "entry.mjs"
  let file ← IO.ofExcept (GraphModule.fromAST entry parsed.program (some parsed.writtenImports.toList))
  let input ← IO.ofExcept (({} : GraphInput).push file)
  let graph ← IO.ofExcept (GraphState.init [] entry input)
  let ops := [Operation.move ⟨entry, "callback.mjs", [1, 2], .exact []⟩,
    .rename ⟨"callback.mjs", "receive", "deliver"⟩]
  let state ← IO.ofExcept ((applyAll (·.apply · []) graph ops).mapError toString)
  unless state.startupDisplay.any (fun (_, name) => name == "deliver") do
    throw (IO.userError "missing renamed callback")
  return state

private def inspect (mode : Mode) (n : Nat) (d : Display) (p : Program) (k : BindingSpec) : IO Unit := do
  let some cells := exports (host mode) p | throw (IO.userError "missing exports")
  let _ ← IO.ofExcept (CallbackDelivery.aliases k cells)
  let some result := cells.lookup "result" | throw (IO.userError "missing result")
  let some seen := cells.lookup "seen" | throw (IO.userError "missing seen")
  let some receipt := cells.lookup "receipt" | throw (IO.userError "missing receipt")
  let written := mode.firstThrows || mode == .twice
  let final ← match Machine.runProgram (host mode) d (n+15) p with
    | .ok () t => do
      let history := if mode == .twice then ["register", "again", "caught", "true"]
        else if mode == .caught then ["register", "caught", "true"]
        else ["register", "returned", "false"]
      unless mode != .propagate && t.world.state == history &&
          t.cellAt result == some ⟨some (.bool true), false⟩ &&
          t.cellAt seen == some ⟨some (.bool written), false⟩ &&
          t.cellAt receipt == some ⟨some (.num 7), false⟩ do
        throw (IO.userError "did not resume at the updated capture")
      pure t
    | .throw (.str "delivery") t => do
      unless mode == .propagate && t.world.state == ["register", "rethrow"] &&
          [result, seen, receipt].all (fun a => t.cellAt a == some ⟨none, false⟩) do
        throw (IO.userError "rethrow initialized a destination or ran the suffix")
      pure t
    | _ => throw (IO.userError "expected a terminal outcome")
  unless final.cellAt k.cell == some ⟨some (.bool written), true⟩ &&
      final.world.handed[k.slot]? == some k.callback do
    throw (IO.userError "lost the callback or its live write")

private def normalReply {p q : Program} {w : World} {d : Display} {n : Nat} {spec : Protocol}
    {cursor : ReplyTree.Cursor p q w d n spec} {k : BindingSpec}
    (mode : Mode) (h : Handoff k cursor) (e : h.First) :
    IO (Σ t : State w, PLift (h.Tail e (.returned (.bool true)) t)) := do
  if mode == .twice then
    let second ← IO.ofExcept (deliverFor machineRequest k h.obj (n+2) e.event e.after e.kept)
    unless second.value == .bool true && (second.event matches .threw (.prim (.str "delivery"))) do
      throw (IO.userError "second callback did not write and throw")
    match answer : talk second.event second.after with
    | .ok (.done (.prim (.bool true))) t => return ⟨t, ⟨second.prepend (.done answer rfl)⟩⟩
    | _ => throw (IO.userError "expected the host to catch the second throw")
  match answer : talk e.event e.after with
  | .ok (.done (.prim (.bool true))) t => return ⟨t, ⟨.done answer rfl⟩⟩
  | _ => throw (IO.userError "expected a normal host reply")

private def exercise (state : GraphState) (mode : Mode) (n : Nat) : IO Unit := do
  let w := host mode
  let d := state.startupDisplay
  let pair ← IO.ofExcept (checkProbePair state.installed state.layout.installed)
  let cut ← IO.ofExcept (ExchangeCut.check pair 2)
  let before := pair.before.forWorld w d
  let some count := (OrderedMachine.active before).findIdx? (fun u => u.stmt matches .decl .const "result" _)
    | throw (IO.userError "missing registration")
  let ⟨site, _⟩ ← IO.ofExcept (MachineDirectCall.locate before n count)
  let .obj callback := site.argument | throw (IO.userError "missing callback")
  let some cells := exports w state.installed | throw (IO.userError "missing entry exports")
  let some live := cells.lookup "live" | throw (IO.userError "missing live export")
  let k : BindingSpec := ⟨callback, 0, "live", live, "live", "current"⟩
  let allowed := if mode == .unlisted then [Reply.raised (.str "delivery")]
    else [.returned (.bool true), .raised (.str "delivery")]
  let spec : Protocol := ⟨"register", .undef, [.obj callback], allowed⟩
  let cursor ← IO.ofExcept (ReplyTree.root cut w d n count spec)
  let other := { callback with index := callback.index + 1 }
  unless CallbackDelivery.handoff { k with callback := other } cursor matches .error "different callback argument" do
    throw (IO.userError "accepted another argument")
  unless CallbackDelivery.handoff { k with lexical := "marker" } cursor matches .error "different captured binding" do
    throw (IO.userError "accepted another capture")
  unless CallbackDelivery.handoff { k with slot := 1 } cursor matches .error "different handed slot" do
    throw (IO.userError "accepted another conversion slot")
  let h ← IO.ofExcept (CallbackDelivery.handoff k cursor)
  if mode == .wrongSlot then
    unless h.deliver matches .error "wrong reentry slot" do
      throw (IO.userError "accepted a request for another slot")
    return
  let e ← IO.ofExcept h.deliver
  unless e.value == .bool mode.firstThrows && e.after.world.state == ["register"] do
    throw (IO.userError "wrong first write or host history")
  if mode.firstThrows then
    unless e.event matches .threw (.prim (.str "delivery")) do
      throw (IO.userError "missing exception report")
  else
    unless e.event matches .value (.prim (.bool false)) do
      throw (IO.userError "missing return report")
  if mode == .propagate then
    match reported : e.event with
    | .threw (.prim reason) =>
      match response : talk (.threw (.prim reason)) e.after with
      | .ok (.throw (.prim thrown)) t =>
        let .isTrue same := (inferInstance : Decidable (thrown = reason))
          | throw (IO.userError "changed rethrow")
        have answer : talk (.threw (.prim reason)) e.after = .ok (.throw (.prim reason)) t := same ▸ response
        have _kept := h.rethrow e reported answer
        have back : talk e.event e.after = .ok (.throw (.prim reason)) t := by
          rw [reported]
          exact answer
        have tail : MachineReply k.slot (n+3) e.event e.after (.error reason.val) t := .threw back rfl
        let _ ← IO.ofExcept (h.check e (.raised reason.val) tail)
        pure ()
      | _ => throw (IO.userError "expected a rethrow")
    | _ => throw (IO.userError "missing primitive throw")
  else
    let ⟨t, ⟨tail⟩⟩ ← normalReply mode h e
    let checked := h.check e (.returned (.bool true)) tail
    if mode == .unlisted then
      unless checked matches .error "unlisted host reply" do
        throw (IO.userError "accepted an unlisted host reply")
      return
    if mode == .unanswered then
      unless checked matches .error "unanswered reply branch" do
        throw (IO.userError "accepted a stopped suffix")
      return
    let _ ← IO.ofExcept checked
    have ran := (h.returned e (v := .bool true) (t := t) tail).1
    let report (b : Bool) : Protocol := ⟨"report", .undef, [.bool b], [.returned (.num 7)]⟩
    let written := mode.firstThrows || mode == .twice
    let _ ← IO.ofExcept (ReplyTree.child cut cursor ran (report written))
    unless ReplyTree.child cut cursor ran (report (!written)) matches .error "request mismatch" do
      throw (IO.userError "accepted the wrong post-delivery request")
  inspect mode n d state.installed k
  inspect mode n d state.layout.installed k

public def main : IO Unit := do
  let state ← stage
  for n in [55, 85] do
    for mode in [Mode.ordinary, .caught, .propagate, .twice, .wrongSlot, .unlisted, .unanswered] do
      exercise state mode n
