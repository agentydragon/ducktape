module

import EsmSplit.CoreJS.VisibleFrameCheck

public section

open CoreJS

private def live : Addr := ⟨1, 0⟩
private def hidden : Addr := ⟨2, 0⟩
private def callback : Val := .obj ⟨2, 0⟩
private def allowed (n : HeapNode) := n.addr.region != 2

/-- The two states differ in one cell read by an otherwise private closure. -/
private def setup (flag : Bool) : State World.probe :=
  let env : Env := { vars := [("flag", hidden)], this := .undef }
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
  (VisibleFrame.checkVisible allowed [live] roots s t).isOk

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
  let allowClosure : HeapNode → Bool := fun
    | .obj _ => true
    | .cell a => a != hidden
  if (VisibleFrame.checkVisible allowClosure [live] [] {s with jobs} {t with jobs}).isOk then
    throw (IO.userError "missed a private binding captured by a public callback")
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
