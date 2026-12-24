module

import EsmSplit.CoreJS.Private.PrivateDrain
import EsmSplit.CoreJS.VisibleFrameCheck

public section

open CoreJS

private def live : Addr := ⟨1, 0⟩
private def hidden : Addr := ⟨2, 0⟩
private def callback : Val := .obj ⟨2, 0⟩
private def allowed (n : HeapNode) := n.addr.region != 2

/-- The two states differ in one cell read by an otherwise private closure. -/
private def setup (flag : Bool) (capture : Addr := hidden) : State World.probe :=
  let env : Env := { vars := [("flag", capture)], this := .undef }
  let closure : Obj :=
    { proto := none, props := [],
      code := some (.closure (.mk (.fixed "") .normal false [] [.throw (.var "flag")]) env []) }
  let s := initialState World.probe 2 []
  { s with
    cells := #[#[], #[⟨some (.num 7), true⟩], #[⟨some (.bool flag), false⟩]]
    heap := s.heap.set! 2 #[closure] }

private instance : DecidableEq World.probe.σ := by
  change DecidableEq Unit
  infer_instance

private def accepts (s t : State World.probe) (roots : List Val := []) : Bool :=
  (VisibleFrame.checkVisible allowed (fun _ zero => by simp [allowed, zero]) [live] roots s t).isOk

/-- Both queues contain the same closure. Changing only its capture
determines whether the reported callback exception discloses the edit. -/
private def checkDrain (capture : Addr) (expected changed : Val) : IO Unit := do
  let s := { setup true capture with jobs := #[Job.microtask callback] }
  let t := s.assign hidden (.bool false)
  let .fuel := Machine.drainJobs 128 0 t | throw (IO.userError "ran a job at budget zero")
  let .unknown why left := PrivateFrame.replay hidden (.bool false) (Machine.drainJobs 128 1 s)
    | throw (IO.userError "lost the source callback error")
  let .unknown other right := Machine.drainJobs 128 1 t
    | throw (IO.userError "lost the changed callback error")
  unless why == other && left.jobs.isEmpty && right.jobs.isEmpty &&
      left.microtaskErrors == #[expected] && right.microtaskErrors == #[changed] do
    throw (IO.userError "the checkpoint reported the wrong captured value")
  let replayed := (StateMatch.probe right left).isSome
  unless replayed == (capture == live) do
    throw (IO.userError "private replay ignored a callback capture")

def main : IO Unit := do
  let s := setup true
  let t := setup false
  unless s.cellAt hidden != t.cellAt hidden && accepts s t do
    throw (IO.userError "refused a private difference")
  let .ok () left := writeCell live (.bool true) s | throw (IO.userError "left write failed")
  let .ok () right := writeCell live (.bool true) t | throw (IO.userError "right write failed")
  unless accepts left right && !accepts left t do
    throw (IO.userError "wrong public write comparison")
  let tdz := fun (u : State World.probe) => {u with cells := u.cells.set! 1 #[⟨none, true⟩]}
  unless accepts (tdz s) (tdz t) && !accepts s (tdz t) do
    throw (IO.userError "wrong TDZ comparison")
  if accepts s t [callback] then throw (IO.userError "accepted a private argument")
  let jobs := #[Job.microtask callback]
  if accepts {s with jobs} {t with jobs} then throw (IO.userError "missed a queued closure")
  -- The private resolver is retained even though the handler is absent.
  let cap : PromiseCapability := ⟨.undef, .undef, callback⟩
  let waiting := Job.reaction .reject (some cap) none (.num 7)
  if (CheckpointRoots.check allowed {s with jobs := #[waiting]}).isOk then
    throw (IO.userError "missed a private reaction capability")
  let allowClosure : HeapNode → Bool := fun
    | .obj _ => true
    | .cell a => a != hidden
  have closureRealm (node : HeapNode) (zero : node.addr.region = 0) : allowClosure node = true := by
    cases node with
    | obj => rfl
    | cell a => exact bne_iff_ne.mpr (by rintro rfl; cases zero)
  if (VisibleFrame.checkVisible allowClosure closureRealm [live] [] {s with jobs} {t with jobs}).isOk then
    throw (IO.userError "missed a private binding captured by a public callback")
  let base := setup true live
  let before := { base with world := { base.world with handed := #[⟨2, 0⟩] } }
  let .isTrue closed := (inferInstance : Decidable (accessOk before [some live] allowClosure = true))
    | throw (IO.userError "expected the public callback to be closed")
  have initial : CheckpointRoots (fun n => allowClosure n) before :=
    ⟨by simp [before, base, setup, initialState], by simp [before, base, setup, initialState]⟩
  match ran : perform (Machine.call 128) (fun f => Machine.construct 128 f f)
      hostCode [some live] (.enqueueMicrotask (.handle 0)) before with
  | .ok _ publicJob =>
    have ⟨pending, access⟩ := initial.enqueueMicrotask (accessOk_sound closed) ran
    have _frame := pending.visible access closureRealm (hidden := hidden) (by decide) (.bool false)
    unless publicJob.jobs == jobs && (VisibleFrame.checkVisible allowClosure closureRealm [live] [] publicJob
        (publicJob.assign hidden (.bool false))).isOk do
      throw (IO.userError "refused a callback reading a public binding")
  | _ => throw (IO.userError "failed to enqueue a handed callback")
  checkDrain live (.num 7) (.num 7)
  checkDrain hidden (.bool true) (.bool false)
  let corruptHeap := t.heap.modify globalObject.region
    (·.modify globalObject.index fun obj => {obj with props := []})
  let corrupt := {t with heap := corruptHeap}
  if accepts s corrupt then throw (IO.userError "missed a changed global object")
  let report := fun (u : State World.probe) => {u with microtaskErrors := #[callback]}
  if accepts (report s) (report t) then throw (IO.userError "missed an error root")
  let hand := fun (u : State World.probe) => {u with world := {u.world with handed := #[⟨2, 0⟩]}}
  if accepts (hand s) (hand t) then throw (IO.userError "missed a host handle")
  let expose := fun (u : State World.probe) =>
    let obj : Obj := {proto := none, props := [("x", .accessor callback .undef true true)]}
    {u with heap := u.heap.set! 1 #[obj]}
  if accepts (expose s) (expose t) [.obj live] then throw (IO.userError "missed a getter")

end
