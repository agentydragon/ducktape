module

import Operations.AlignedScalarFixture
import Operations.ProjectedSuffix
import Operations.ScalarFramesAudit

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations AlignedScalarRows

private def scheduler : World := { World.probe with
  hostRef := fun
    | .binding "queueMicrotask", s => some (.identity "queueMicrotask", s)
    | _, _ => none
  talk := fun
    | .host "queueMicrotask" (.prim .undef) [.handle k] false, s => (.enqueueMicrotask (.handle k), s)
    | .value (.prim .undef), s => (.done (.prim .undef), s)
    | _, s => (.unknown "unexpected scheduling request", s) }

private def program (rows : List (Nat × String)) :=
  AlignedScalarFixture.decode [("main.mjs", rows.map Prod.fst, String.join (rows.map Prod.snd))]

-- Use the existing literal exchange only for the projected prefix.
private def swapped (row : Nat → LinkedUnit) (s : State World.probe) :
    (xs ys : List Nat) → Option (PLift (ProjectedSuffix.Runs row s xs ys))
  | [i,j], [k,l] => do
    if h : k = j ∧ l = i then
      let x ← ScalarFrames.Write.check? (row i)
      let y ← ScalarFrames.Write.check? (row j)
      if ne : x.cell ≠ y.cell then
        return ⟨by
          obtain ⟨rfl,rfl⟩ := h
          exact ⟨fun _ _ n => x.evaluator y ne n _, fun _ _ n => x.machine y ne n _⟩⟩
      else none
    else none
  | _, _ => none

public def main : IO Unit := do
  let a := (41, "const a = 2;")
  let b := (7, "const b = 3;")
  let enqueue := (0, "queueMicrotask(() => 2);")
  let stop := (29, "throw 'done';")
  let p ← IO.ofExcept (program [a,b,enqueue,stop])
  let q ← IO.ofExcept (program [b,a,enqueue,stop])
  let pair ← IO.ofExcept (checkProbePair p q)
  let ⟨aligned⟩ ← IO.ofExcept (check pair)
  let cut := ProjectedSuffix.split (source pair) (target pair)
  unless cut.tail == [0,29] do throw (IO.userError "wrong common tail")
  let some ⟨pre⟩ := swapped (row pair) pair.before.ready cut.left cut.right |
    throw (IO.userError "expected independent literal writes")
  have both := cut.extend pre
  let _ := (exactLayout (ps := []) aligned (fun w _ d n => both.eval w d n)).allOutcomes
  have _ := checkpoint aligned scheduler [] 128 (both.machine _ _ _)
  for actual in [p,q] do
    for run in [runProgram, beforeJobs] do
      let .throw (.str "done") s := run scheduler [] 128 actual
        | throw (IO.userError "expected throw from identical suffix")
      let [.microtask (.obj _)] := s.jobs.toList
        | throw (IO.userError "throw lost the queued microtask")
      let .fuel := run scheduler [] 0 actual | throw (IO.userError "expected low-fuel stop")

  -- An opaque row that is itself unmoved is still inside the prefix if
  -- an inversion follows it. Checking only the crossed rows would miss it.
  let p ← IO.ofExcept (program [enqueue,a,b,stop])
  let q ← IO.ofExcept (program [enqueue,b,a,stop])
  let bad ← IO.ofExcept (checkProbePair p q)
  let _ ← IO.ofExcept (check bad)
  let crossed := ProjectedSuffix.split (source bad) (target bad)
  unless crossed.left == [0,41,7] && crossed.tail == [29] do
    throw (IO.userError "lost unchanged row before the final inversion")

  let changed ← IO.ofExcept (program [enqueue,b,a,(29, "throw 'changed';")])
  let other ← IO.ofExcept (checkProbePair p changed)
  let .error "candidate row mismatch" := check other
    | throw (IO.userError "changed suffix escaped full row alignment")
