module

import EsmSplit.CoreJS.HostDispatchClient
import EsmSplit.CoreJS.SyntaxMatch

public section

open CoreJS CoreJS.HoistedFunctionLink CoreJS.LinkedBehavior CoreJS.ThrowingRegistration

private def statements (name : String) : List Stmt :=
  [.decl .let_ "value" (.bool false), .funDecl RetainedCallback.reader,
   .decl .const "result" (.call (.host name) [.var "read"])]

private def bundle : EsmSplit.Bundle :=
  [{ src := "", defs := ["value"], effect := true },
   { src := "", defs := ["read"], lazy := ["value"] },
   { src := "", defs := ["result"], eager := ["read"], effect := true }]

private def spec : EsmSplit.Spec :=
  { entry := "entry.mjs", sequential := true, order := ["reader.mjs"]
    modules := [("reader.mjs", [.stmt 0, .stmt 1]), ("entry.mjs", [.stmt 2])] }

private def check (name : String) : IO Unit := do
  let body := statements name
  let plan := EsmSplit.mkPlan bundle spec
  unless decide (EsmSplit.Valid bundle spec plan ∧ FootprintsOfSyntax body bundle ∧ OrderKept body plan) do
    throw (IO.userError "expected a valid ordered split")
  let moved := splitProgram body bundle plan
  let some entry := moved.find "entry.mjs" | throw (IO.userError "missing entry")
  unless decide (entry.imports = [⟨"reader.mjs", [("read", "read")]⟩]) do
    throw (IO.userError "expected an imported reader")
  for p in [Program.single body, moved] do
    let linked := (← IO.ofExcept (checkLink p)).forWorld host []
    let [first, (id, .decl .const x (.call f args), env)] :=
        captureUnits ((unitsOf linked.linked).filter fun u => !u.stmt.inert)
      | throw (IO.userError "expected a live initializer and a registration")
    let .ok pending s := suspend callFn 22 [first] id env x f args [] linked.ready
      | throw (IO.userError "did not reach the direct call")
    let (.host callee, [.obj a]) := (pending.callee, pending.args)
      | throw (IO.userError "expected one object argument")
    let some result := env.vars.lookup x | throw (IO.userError "missing result cell")
    unless callee == name && linkedValue s env "read" == some (.obj a) do
      throw (IO.userError "wrong callee or argument")
    let some o := s.objAt a | throw (IO.userError "missing reader object")
    let some (.closure fn closed []) := o.code | throw (IO.userError "expected a closure")
    let some cell := first.env.vars.lookup "value" | throw (IO.userError "missing owner binding")
    unless linked.ready.region == 0 && o.proxy.isNone && (SyntaxMatch.funcEq fn RetainedCallback.reader).isSome &&
        closed.vars.lookup "value" == some cell && s.cellAt cell == some ⟨some (.bool false), true⟩ do
      throw (IO.userError "expected the hoisted reader of the live owner cell")
    unless hostFallback s callee a == (name == "register") do
      throw (IO.userError "misclassified host fallback for the reader")
    if name == "register" then
      let .throw (.str "registration failed") t := runProgram host [] 24 p
        | throw (IO.userError "registration did not throw")
      let some k := t.world.state | throw (IO.userError "registration lost the handle")
      unless t.world.handed[k]? == some a && t.cellAt result == some ⟨none, false⟩ do
        throw (IO.userError "registration saved a different object or initialized the result")
      let .ok (.bool false) before := callSaved 9 t | throw (IO.userError "lost the initial value")
      let .ok () after := writeVar first.env "value" (.bool true) before
        | throw (IO.userError "failed to advance the captured cell")
      let .ok (.bool true) _ := callSaved 9 after | throw (IO.userError "retained a snapshot")
    else
      let .ok () t := runProgram host [] 24 p | throw (IO.userError "native call failed")
      unless t.world.handed.isEmpty && t.cellAt result == some ⟨some (.bool false), false⟩ do
        throw (IO.userError "Array.isArray handed off the reader or returned the wrong result")

def main : IO Unit := do
  check "register"
  check Array.isArrayHandle

end
