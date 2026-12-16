module

public import EditorInit.Page
public import EsmSplit.CoreJS.Run

public section

open CoreJS

private def expectEqual (actual expected : Expr) (why : String) : Stmt :=
  .ite (.binary .strictEq actual expected) (.block []) (.throw (.str why))

/-- Editor action registration appends an action to a fresh list. A later push
mutates that list and must retain the identity of the earlier action. -/
private def registration : Program := .single [
  .decl .const "empty" (.arr []),
  .decl .const "action" (.obj []),
  .decl .const "actions" (.callMethod (.var "empty") (.str "concat") [.var "action"]),
  expectEqual (.get (.var "empty") (.str "length")) (.num 0) "concat changed its receiver",
  expectEqual (.callMethod (.var "actions") (.str "push") [.var "action"]) (.num 2) "push returned the wrong length",
  expectEqual (.get (.var "actions") (.str "0")) (.var "action") "concat lost the action identity",
  expectEqual (.get (.var "actions") (.str "1")) (.var "action") "push lost the action identity"]

def main : IO Unit := do
  match Machine.runProgram true (EditorInit.page "https://example.test" {}) [] 1000 registration with
  | .ok .. => pure ()
  | .throw v _ => throw (IO.userError (showVal v))
  | .unknown why _ => throw (IO.userError why.message)
  | .fuel => throw (IO.userError "action registration exhausted fuel")
  | .violated promise => throw (IO.userError promise)
