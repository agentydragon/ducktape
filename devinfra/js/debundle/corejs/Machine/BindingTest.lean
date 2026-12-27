module

import CoreJS.Machine.Job

open CoreJS

public def main : IO Unit := do
  let pattern := BindingPattern.array [
    some (.defaultValue (.name "first") (.assign (.var "result") (.num 7))),
    some (.defaultValue (.name "second") (.var "missing"))] none
  let stmt := Stmt.tryCatch (.block [.bind .const pattern (.arr [])]) none
    (.block [.throw (.var "result")])
  let p := Program.single [.decl .let_ "result" (.num 0), stmt]
  let .throw (.num v) _ := Machine.runProgram World.probe [] 192 p
    | throw (IO.userError "expected catch after failed binding")
  unless v == 7 do throw (IO.userError "lost the earlier default's write")
