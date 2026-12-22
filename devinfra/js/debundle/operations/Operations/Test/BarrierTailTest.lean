module

import Operations.Test.Fixtures.AlignedScalarFixture
import Operations.Common.Prefix
import Operations.LiteralView

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

private def scheduler : World := { World.probe with
  hostRef := fun
    | .binding "queueMicrotask", s => some (.identity "queueMicrotask", s)
    | _, _ => none
  talk := fun
    | .host "queueMicrotask" (.prim .undef) [.handle k] false, s => (.enqueueMicrotask (.handle k), s)
    | .value (.prim .undef), s => (.done (.prim .undef), s)
    | _, s => (.unknown "unexpected scheduling request", s) }

private def link (rows : List (Nat × String)) :=
  AlignedScalarFixture.decode [("main.mjs", rows.map Prod.fst, String.join (rows.map Prod.snd))]

public def main : IO Unit := do
  let a := (41, "const a = 6 * 7;")
  let b := (7, "const b = 3;")
  let enqueue := (29, "queueMicrotask(() => 2);")
  let stop := (0, "throw 'done';")
  let full ← IO.ofExcept (link [a,b])
  let moved ← IO.ofExcept (link [b,a])
  let fullPair ← IO.ofExcept (checkProbePair full moved)
  for n in [2, 1000] do
    let result ← IO.ofExcept (CommonValidator.checkView fullPair fun prep =>
      LiteralView.choose prep fun _ => return CommonValidator.arithmeticPrefix prep n)
    have _full := (result.exactLayout []).allOutcomes
    have _checkpoint := result.checkpoint scheduler [] 128
  let p ← IO.ofExcept (link [a,b,enqueue,stop])
  let q ← IO.ofExcept (link [b,a,enqueue,stop])
  let pair ← IO.ofExcept (checkProbePair p q)
  let check := fun n => CommonValidator.checkView pair fun prep =>
    LiteralView.choose prep fun _ => return CommonValidator.arithmeticPrefix prep n
  -- The first two slots suffice. A shorter prefix would let a barrier move;
  -- a longer one would need the opaque call's arithmetic budget.
  let .error "conflicting schedule" := check 1 | throw (IO.userError "crossed a barrier")
  for n in [3,4,1000] do
    let .error "missing source arithmetic budget" := check n
      | throw (IO.userError "skipped the opaque call inside the prefix")
  let c ← IO.ofExcept (check 2)
  have _layout := (c.exactLayout []).allOutcomes
  let w := scheduler
  have _zero := c.checkpoint w [] 0
  have _normalBound := c.checkpoint w [] 128
  for program in [p,q] do
    let .fuel := beforeJobs w [] 0 program | throw (IO.userError "ignored exhaustion")
    let .throw (.str "done") s := beforeJobs w [] 128 program
      | throw (IO.userError "lost the throwing continuation")
    let [.microtask (.obj _)] := s.jobs.toList | throw (IO.userError "lost the pending callback")
