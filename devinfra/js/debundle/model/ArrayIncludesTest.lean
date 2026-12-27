module

import CoreJS.Runtime.ECMAScript.Array.Includes
import CoreJS.Machine.Basic
import ModelMachineExpr

public section

open CoreJS

private def advance (pending : List ArrayIncludes.Pending) (next : ArrayIncludes.Next) :
    Request × List ArrayIncludes.Pending :=
  (next.1, next.2.toList ++ pending)

private def includesWorld : World where
  σ := List ArrayIncludes.Pending
  init := []
  step := fun _ _ _ state => (.ret .undef, state)
  talk := fun
    | .host (.intrinsic ⟨"%Array.prototype.includes%"⟩) receiver args false, pending =>
      advance pending (ArrayIncludes.start receiver args)
    | result, pending :: rest => advance rest (ArrayIncludes.resume pending result)
    | .value value, [] => (.done value, [])
    | _, [] => (.unknown "unexpected Array.includes conversation", [])

private def includes (receiver : Val) (args : List Val) : M includesWorld Val := do
  let method ← getProp (Machine.call 200) receiver (.str "includes")
  Machine.call 200 method receiver args

private def boolResult : Val → M includesWorld Bool
  | .bool result => pure result
  | _ => unknown "Array.includes returned a non-boolean result"

private def traversalCases : M includesWorld (List Bool) := do
  let env : Env := ⟨[], .undef, none⟩
  let eval := ModelTest.runValue 1000 env
  let nan := 0.0 / 0.0
  let nanArray ← eval (.arr [.num nan])
  let nanResult ← includes nanArray [.num nan]

  let sparse ← eval (.arr [.str "removed"])
  discard (deleteProp sparse (.str "0"))
  defineOwn arrayProto (.str "0")
    { kind := .data (.value (.str "inherited") (some true)), enumerable := some true,
      configurable := some true }
  let inheritedResult ← includes sparse [.str "inherited"]
  let inheritedUndefinedResult ← includes sparse [.undef]
  discard (deleteProp (.obj arrayProto) (.str "0"))
  let missingResult ← includes sparse [.undef]

  let sameObject ← eval (.obj [])
  let otherObject ← eval (.obj [])
  let objectArray ← Machine.construct 200 (.host (.intrinsic ⟨"%Array%"⟩)) (.host (.intrinsic ⟨"%Array%"⟩)) [sameObject]
  let sameHandle ← includes objectArray [sameObject]
  let differentHandle ← includes objectArray [otherObject]

  let early ← eval (.arr [.str "match", .str "unread"])
  let getter ← alloc
    { proto := some functionProto, props := [],
      code := some (.closure (.mk (.fixed "get") .method false [] [.throw (.str "read too far")])
        ⟨[], .undef, none⟩ []) }
  defineOwn (match early with | .obj a => a | _ => objectProto) (.str "1")
    { kind := .accessor (.getter (.obj getter) none), configurable := some true }
  let shortCircuit ← includes early [.str "match"]

  let method ← getProp (Machine.call 200) sparse (.str "includes")
  let generic ← eval (.obj [.init (.str "length") (.str "2.9"), .init (.str "1") (.str "last")])
  let fromEnd ← Machine.call 200 method generic [.str "last", .num (-1), .num 42]
  let omitted ← Machine.call 200 method generic []
  let skipped ← Machine.call 200 method generic [.str "last", .num 2]
  let empty ← eval (.obj [])
  let emptyResult ← Machine.call 200 method empty [.undef, otherObject]
  let stringResult ← Machine.call 200 method (.str "abc") [.str "b", .num 1]

  pure [← boolResult nanResult, ← boolResult inheritedResult, ← boolResult inheritedUndefinedResult,
    ← boolResult missingResult, ← boolResult sameHandle, ← boolResult differentHandle,
    ← boolResult shortCircuit, ← boolResult fromEnd, ← boolResult omitted, ← boolResult skipped,
    ← boolResult emptyResult, ← boolResult stringResult]

private def evaluate (expr : Expr) : Res includesWorld Val :=
  ModelTest.runValue 500 ⟨[], .undef, none⟩ expr (initialState includesWorld 1 [])

private def checkUnknown (result : Res includesWorld Val) (expected : String) : IO Unit := do
  let reason := match result with
    | .unknown (.model message) _ | .unknown (.world message) _ => message
    | _ => ""
  unless (reason.splitOn expected).length > 1 do
    throw (IO.userError s!"expected Array.includes to refuse {expected}, got {reason}")

def main : IO Unit := do
  let results ← match traversalCases (initialState includesWorld 1 []) with
  | .ok results _ => pure results
  | .unknown reason _ => throw (IO.userError s!"Array.includes traversal failed: {reason.message}")
  | .throw _ _ => throw (IO.userError "Array.includes traversal unexpectedly threw")
  | .fuel => throw (IO.userError "Array.includes traversal exhausted fuel")
  | .violated promise => throw (IO.userError s!"Array.includes traversal violated {promise}")
  unless results == [true, true, false, true, true, false, true, true, true, false, false, true] do
    throw (IO.userError s!"Array.includes traversal cases failed: {results}")

  checkUnknown (evaluate (.callMethod (.arr [.num 1]) (.str "includes") [.num 1, .obj []]))
    "primitive fromIndex conversion"

  let opaqueArray := Expr.arr [.host (.embedder "opaque")]
  checkUnknown (evaluate (.callMethod opaqueArray (.str "includes") [.host (.embedder "opaque")]))
    "unsupported identity in Array.includes"

  for result in results do
    IO.println (toString result)

end
