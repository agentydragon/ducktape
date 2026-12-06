import EsmSplit.CoreJS.ArrayIncludes
import EsmSplit.CoreJS.Eval

open CoreJS

private def advance (pending : List ArrayIncludes.Pending) (next : ArrayIncludes.Next) :
    Request × List ArrayIncludes.Pending :=
  (next.1, next.2.toList ++ pending)

private def includesWorld : World where
  σ := List ArrayIncludes.Pending
  init := []
  step := fun _ _ _ state => (.ret .undef, state)
  talk := fun
    | .host "Array.prototype.includes" receiver args false, state =>
      match ArrayIncludes.start receiver args with
      | some next => advance [] next
      | none => (.unknown "unsupported Array.prototype.includes arguments", [])
    | result, pending :: rest => advance rest (ArrayIncludes.resume pending result)
    | .value value, [] => (.done value, [])
    | _, [] => (.unknown "unexpected Array.includes conversation", [])

private def includes (receiver : Val) (args : List Val) : M includesWorld Val := do
  let method ← getProp (callFn 200) receiver (.str "includes")
  callFn 200 method receiver args

private def traversalCases : M includesWorld (List Bool) := do
  let env : Env := ⟨[], .undef, none⟩
  let eval := evalExpr 1000 env
  let nan := .num (0.0 / 0.0)
  let nanArray ← eval (.arr [.num nan])
  let nanResult ← includes nanArray [.num nan]

  let sparse ← eval (.arr [.str "first", .str "removed"])
  discard (deleteProp sparse (.str "1"))
  defineOwn arrayProto (.str "1")
    { value := some (.str "inherited"), writable := some true, enumerable := some true,
      configurable := some true }
  let inheritedResult ← includes sparse [.str "inherited"]
  let missingResult ← includes sparse [.undef]
  discard (deleteProp (.obj arrayProto) (.str "1"))

  let sameObject ← eval (.obj [])
  let otherObject ← eval (.obj [])
  let objectArray ← construct 200 (.host "intrinsic.Array") [sameObject]
  let sameHandle ← includes objectArray [sameObject]
  let differentHandle ← includes objectArray [otherObject]

  let early ← eval (.arr [.str "match", .str "unread"])
  let getter ← alloc
    { proto := some functionProto, props := [],
      code := some (.closure (.mk (.fixed "get") .method false [] [.throw (.str "read too far")])
        ⟨[], .undef, none⟩ []) }
  defineOwn (match early with | .obj a => a | _ => objectProto) (.str "1")
    { get := some (.obj getter), configurable := some true }
  let shortCircuit ← includes early [.str "match"]

  pure [nanResult == .bool true, inheritedResult == .bool true, missingResult == .bool true,
    sameHandle == .bool true, differentHandle == .bool false, shortCircuit == .bool true]

private def evaluate (expr : Expr) : Res includesWorld Val :=
  evalExpr 500 ⟨[], .undef, none⟩ expr (initialState includesWorld 1 [])

private def nonArrayReceiver : M includesWorld Val := do
  let env : Env := ⟨[], .undef, none⟩
  let array ← evalExpr 200 env (.arr [])
  let method ← getProp (callFn 200) array (.str "includes")
  let receiver ← evalExpr 200 env (.obj [])
  callFn 200 method receiver [.str "target"]

private def checkUnknown (result : Res includesWorld Val) (expected : String) : IO Unit := do
  let reason := match result with
    | .unknown (.model message) _ | .unknown (.world message) _ => message
    | _ => ""
  unless (reason.splitOn expected).length > 1 do
    throw (IO.userError s!"expected Array.includes to refuse {expected}, got {result}")

def main : IO Unit := do
  match traversalCases (initialState includesWorld 1 []) with
  | .ok results _ =>
    unless results.all id do
      throw (IO.userError s!"Array.includes traversal cases failed: {results}")
  | .unknown reason _ => throw (IO.userError s!"Array.includes traversal failed: {reason.message}")
  | .throw _ _ => throw (IO.userError "Array.includes traversal unexpectedly threw")
  | .fuel => throw (IO.userError "Array.includes traversal exhausted fuel")
  | .violated promise => throw (IO.userError s!"Array.includes traversal violated {promise}")

  let arrayMethod := Expr.get (.arr []) (.str "includes")
  checkUnknown (evaluate (.call arrayMethod [.str "target", .num 0])) "unsupported Array.prototype.includes arguments"
  checkUnknown (evaluate (.call arrayMethod [.host "opaque", .num 0])) "unsupported Array.prototype.includes arguments"

  checkUnknown (nonArrayReceiver (initialState includesWorld 1 []))
    "requires a modeled Array receiver"

  let opaque := Expr.arr [.host "opaque"]
  checkUnknown (evaluate (.call (Expr.get opaque (.str "includes")) [.host "opaque"]))
    "unsupported identity in Array.includes"
