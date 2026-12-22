module

import Operations.LiteralView
import Operations.Test.Fixtures.AlignedScalarFixture

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

open AlignedScalarFixture ScalarSchedule

private def literal (pair : CheckedProbePair p q) (expected : Mode) :
    Except String (CommonValidator.Result p q) :=
  CommonValidator.checkView pair fun prep => do
    let view ← LiteralView.choose prep fun _ => throw "unexpected guarded producer"
    match expected, view with
    | .full, .literal .full | .mixed, .literal .mixed => return view
    | _, _ => throw "wrong literal view"

private def linked : IO Unit := do
  let src ← IO.ofExcept sourceProgram
  let dst ← IO.ofExcept (targetProgram false)
  let pair ← IO.ofExcept (checkProbePair src dst)
  let cert ← IO.ofExcept (literal pair .full)
  have _all := (cert.exactLayout [.ecmascript]).allOutcomes
  let redirected ← IO.ofExcept (targetProgram true)
  let bad ← IO.ofExcept (checkProbePair src redirected)
  let .error "candidate row mismatch" := literal bad .full |
    throw (IO.userError "accepted a redirected import")

  -- Sparse IDs: slot 2 is a write, occurrence 2 is the read.
  let p ← IO.ofExcept (decode [("main.mjs", [1,41,0,2],
    "const a = 2; var idle; const b = 3; export const result = a + b;")])
  let q ← IO.ofExcept (decode [("main.mjs", [0,1,41,2],
    "const b = 3; const a = 2; var idle; export const result = a + b;")])
  let mixed ← IO.ofExcept (checkProbePair p q)
  discard <| IO.ofExcept (literal mixed .mixed)
  let r ← IO.ofExcept (decode [("main.mjs", [1,41,2,0],
    "const a = 2; var idle; export const result = a + b; const b = 3;")])
  let early ← IO.ofExcept (checkProbePair p r)
  let verdict := CommonValidator.checkView early fun prep => do
    let .guarded s ← LiteralView.choose prep (fun _ =>
        return ⟨fun _ => none, fun _ => throw "finished a conflicting plan"⟩) |
      throw "classified a read crossing as literal"
    return .guarded s
  let .error "conflicting schedule" := verdict | throw (IO.userError "missed guarded barrier")
  let .throw (.error .reference _) _ := Machine.runProgram World.probe [] 128 r |
    throw (IO.userError "expected a read before initialization")

private def prog (xs : List (Nat × Stmt)) : Program := ⟨"entry", [⟨"entry",[],xs,[]⟩]⟩

public def main : IO Unit := do
  linked
  let idle : Nat × Stmt := (13, .varDecl "x")
  let pause : Nat × Stmt := (41, .expr (.prim (.await .discard) [.var "x"]))
  let p := prog [pause,idle]
  let q := prog [idle,pause]
  let pair ← IO.ofExcept (checkProbePair p q)
  let .error "different first machine transition" := literal pair .mixed |
    throw (IO.userError "projected away the original machine start")
  let .unknown .. := beforeJobs World.probe [] 1 p | throw (IO.userError "expected original pause")
  let .fuel := beforeJobs World.probe [] 1 q | throw (IO.userError "expected one-tick exhaustion")

  let stop : Nat × Stmt := (29, .throw (.num 7))
  let pair ← IO.ofExcept (checkProbePair (prog [stop,idle]) (prog [idle,stop]))
  let cert ← IO.ofExcept (literal pair .mixed)
  have _all := (cert.exactLayout []).allOutcomes
  have _one := cert.checkpoint World.probe [] 1
  for x in [prog [stop,idle],prog [idle,stop]] do
    let .throw (.num 7) s := beforeJobs World.probe [] 128 x | throw (IO.userError "lost throw")
    unless s.region == 30 do throw (IO.userError "lost throw region")

  let other : Nat × Stmt := (7,.varDecl "y")
  let pair ← IO.ofExcept (checkProbePair (prog [idle,other]) (prog [other,idle]))
  discard <| IO.ofExcept (literal pair .mixed)
  let .fuel := beforeJobs World.probe [] 0 (prog [idle,other]) | throw (IO.userError "lost nonempty source")
