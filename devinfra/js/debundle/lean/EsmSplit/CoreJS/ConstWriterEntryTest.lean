module

import EsmSplit.CoreJS.ConstWriterEntryAudit

open CoreJS CoreJS.LinkedBehavior

private def sample (kind : DeclKind) (params : List Name) (extra : List Stmt) :=
  Program.single (extra ++ [.decl kind "x" (.num 1),
    .funDecl (.mk (.fixed "write") .normal false params [.expr (.assign (.var "x") (.num 3))] none)])

public def main : IO Unit := do
  let p := sample .const [] []
  let some h := ConstWriterEntry.check? p | throw (IO.userError "missing literal writer")
  let .ok () done := Machine.runProgram World.probe [] 20 p | throw (IO.userError "startup failed")
  let .ok writer _ := readVar h.writerEnv h.label.spelling done | throw (IO.userError "writer missing")
  let .fuel := Machine.call 10 writer .undef [.num 7] done
    | throw (IO.userError "writer completed without unwinding both frames")
  let .throw (.error .type _) after := Machine.call 11 writer .undef [.num 7] done
    | throw (IO.userError "initialized write did not throw TypeError")
  let .ok (.num v) _ := readVar h.closed h.x after | throw (IO.userError "lost capture")
  unless v == 1 do throw (IO.userError "write changed the constant")
  let .throw (.error .reference _) _ := Machine.call 30 (.obj h.fn) .undef [] h.link.ready
    | throw (IO.userError "pre-initialization write did not throw ReferenceError")
  for invalid in [sample .let_ [] [], sample .const ["x"] [],
      sample .const [] [.expr (.call (.var "write") [])]] do
    if (ConstWriterEntry.check? invalid).isSome then
      throw (IO.userError "unexpected writer witness for mutable, shadowed or early write")
