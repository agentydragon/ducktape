module

public import EsmSplit.ESTree.Decode
public import EsmSplit.CoreJS.Modules.CheckedLink
public import EsmSplit.CoreJS.Modules.LinkedInput
public import EsmSplit.CoreJS.Machine.Machine
public import Lean.Data.Json
public import Operations.Machine.Scope.Check

public section

open CoreJS Lean EsmSplit.Approaches.Operations

private def observe (program : Program) : M World.probe Json := do
  let modules ← link program
  let [(_, env)] := modules | unknown "expected one linked module"
  Machine.runUnits 100 (unitsOf modules)
  let read (name : String) := readVar env name (W := World.probe)
  let .obj first ← read "first" | unknown "expected first promise"
  let .obj second ← read "second" | unknown "expected second promise"
  let .obj rejected ← read "rejected" | unknown "the caller did not continue after the rejection"
  let .obj payload ← read "payload" | unknown "expected the thrown object"
  let one ← getNonProxyObj first
  let two ← getNonProxyObj second
  let rejection ← getNonProxyObj rejected
  let some (.fulfilled (.num v1)) := one.promise | unknown "expected first fulfillment"
  let some (.fulfilled (.num v2)) := two.promise | unknown "expected second fulfillment"
  let some (.rejected (.obj reason)) := rejection.promise | unknown "expected an object rejection"
  let traces ←
    ["afterFirst", "afterSecond", "afterRejection", "afterCaller"].mapM fun name => do
        let .str text ← read name | unknown s!"expected a string in {name}"
        pure (name, toJson text)
  return Json.mkObj
      (traces ++
        [("firstValue", toJson v1), ("secondValue", toJson v2),
          ("fresh", toJson (first != second && first != rejected && second != rejected)),
          ("rejectionIdentity", toJson (reason == payload)),
          ("noOwnKeys", toJson ([one, two, rejection].all (·.props.isEmpty))),
          ("sharedPrototype", toJson ([one, two, rejection].all (·.proto == some promiseProto)))])

private def observeArrows (program : Program) : M World.probe Json := do
  let linked ← link program
  let [(_, env)] := linked | unknown "expected one linked module"
  Machine.runUnits 120 (unitsOf linked)
  let read := readVar env (W := World.probe)
  let .obj fn ← read "run" | unknown "expected arrow closure"
  let callee ← getNonProxyObj fn
  let values ← ["first", "second"].mapM fun name => do
    let .obj result ← read name | unknown "expected promise"
    let promise ← getNonProxyObj result
    let some (.fulfilled (.str value)) := promise.promise | unknown "expected fulfilled string"
    return value
  return Json.mkObj [("values", toJson values),
    ("constructor", toJson (← isConstructor (.obj fn))),
    ("asyncPrototype", toJson (callee.proto == some asyncFunctionProto)),
    ("ownPrototype", toJson ((callee.props.lookup (.str "prototype")).isSome))]

/-- Execute the exact saved member call at its original unit and sub-fuel.
The second scope retains just its checked free bindings. The replacement
getter makes the call boundary visible without adding Promise operations. -/
private def observeMemoCall (program : Program) : Except String Json := do
  let fuel := 120
  let setup : M World.probe (Stmt × Env × Nat) := do
    let linked ← link program
    let units := unitsOf linked
    let some unit := units.getLast? | unknown "missing saved call"
    let .expr (.callMethod ..) := unit.stmt | unknown "expected saved member call"
    Machine.runUnits fuel (units.take (units.length - 1))
    let closed : Env := ⟨[], .undef, none⟩
    let logText (text : String) := Stmt.expr (.prim .log [.str text])
    let method ← makeFunc closed (.mk (.fixed "replacement") .method false ["callback"] [
      logText "call", .expr (.assign (.member .this (.str "callback")) (.var "callback")),
      .throw (.str "stop")])
    let scope ← declare closed [("replacement", ⟨some method, false⟩)]
    let getter ← makeFunc scope (.mk (.fixed "get then") .method false [] [
      logText "lookup", .expr (.assign (.member .this (.str "seen")) (.bool true)),
      .ret (.var "replacement")])
    modifyObj promiseProto fun obj =>
      { obj with props := (.str "then", .accessor getter .undef true true) ::
        obj.props.filter (·.1 != .str "then") }
    return (unit.stmt, unit.env, unit.id)
  let .ok (stmt, env, ordinal) state :=
    setup (initialState World.probe program.regions []) | throw "could not prepare the saved call"
  let captured := env.capture stmt.free
  let .isTrue bindings := (inferInstance : Decidable
      (∀ x ∈ stmt.free, captured.vars.lookup x = env.vars.lookup x))
    | throw "captured scope changed a free binding"
  let .isTrue supported := (inferInstance : Decidable (MachineScope.supported stmt = true))
    | throw "unsupported saved member call scope"
  have _sameCall : (Machine.execStmt fuel captured stmt : M World.probe Flow) =
      Machine.execStmt fuel env stmt :=
    MachineScope.statement (stmt := stmt) (e := captured) (e' := env)
      ⟨rfl, rfl, bindings⟩ supported (fuel - 2)
  let start := { state with region := ordinal + 1 }
  let .throw (.str "stop") after := Machine.execStmt fuel env stmt start | throw "replacement did not throw"
  unless Machine.execStmt fuel captured stmt start matches .throw (.str "stop") _ do
    throw "captured scope changed the outcome"
  let heap := (after.heap[ordinal + 1]?).getD #[]
  let some promise := heap.find? (fun obj => obj.promise.isSome) | throw "missing actual memo promise"
  let some (.fulfilled (.str value)) := promise.promise | throw "memo did not settle to a string"
  let receiverSeen := promise.props.lookup (.str "seen") matches some (.data (.bool true) ..)
  let callbackSeen := match promise.props.lookup (.str "callback") with
    | some (.data (.obj fn) ..) => ((after.objAt fn).bind (·.code)).isSome
    | _ => false
  return Json.mkObj [("value", toJson value), ("trace", toJson after.out),
    ("receiverSeen", toJson receiverSeen), ("callbackSeen", toJson callbackSeen)]

private def probe (input : Json) : Except String Json := do
  let program ← LinkedInput.decodeSingletonSource (← input.getObjVal? "source" >>= ESTree.Decode.program) "fixture.mjs"
  let mode ← input.getObjValAs? String "mode"
  if mode == "memo-call" then
    observeMemoCall program
  else if mode == "arrows" then
    match observeArrows program (initialState World.probe program.regions []) with
    | .ok result _ => return result
    | .unknown msg _ => throw msg.message
    | .throw _ _ => throw "arrow call threw synchronously"
    | .fuel => throw "ran out of fuel"
    | .violated promise => throw s!"violated {promise}"
  else if mode == "normal" then
    match observe program (initialState World.probe program.regions []) with
    | .ok result _ =>
      return result
    | .unknown msg _ =>
      throw msg.message
    | .throw _ _ =>
      throw "async call threw synchronously"
    | .fuel =>
      throw "ran out of fuel"
    | .violated promise =>
      throw s!"violated {promise}"
  else if mode == "suspended" then
    -- Observe the queue before runProgram drains it.
    let pause : M World.probe Unit := do
      Machine.runUnits 100 (unitsOf (← link program))
    match pause (initialState World.probe program.regions []) with
    | .ok _ after => return Json.mkObj [("jobs", toJson after.jobs.size)]
    | _ => throw "expected a normal end with pending jobs"
  else
    match Machine.runProgram World.probe [] 100 program with
    | .ok _ after =>
      let some exports := LinkedBehavior.exports World.probe program | throw "missing exports"
      let some cell := exports.lookup "pending" | throw "missing pending export"
      let .ok (.obj a) _ := readCell cell after | throw "missing pending promise"
      let some (.fulfilled (.str result)) := (after.objAt a).bind (·.promise)
        | throw "expected the resumed function to fulfill"
      return Json.mkObj [("result", toJson result)]
    | .unknown msg _ => return Json.mkObj [("unknown", toJson msg.message)]
    | _ => throw "linked async program did not complete"

def main : IO Unit := do
  let input ← (← IO.getStdin).getLine
  match Json.parse input >>= probe with
  | .error msg =>
    throw (IO.userError msg)
  | .ok result =>
    IO.println result.compress
