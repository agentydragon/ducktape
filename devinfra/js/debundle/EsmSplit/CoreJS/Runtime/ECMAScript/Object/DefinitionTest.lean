module

import EsmSplit.CoreJS.Machine.Machine

public section

open CoreJS

private def realm : World := { World.probe with errorRealm := some .standard }

private def initial : State realm := { initialState realm 1 [] with region := 1 }

private def fixed : Property := .data (.bool false) false false false

private def setup : M realm (Addr × Addr) := do
  let target ← alloc { proto := none, props := [("x", fixed)] }
  let desc ← alloc { proto := none, props := [("value", .data (.bool true) true true true)] }
  return (target, desc)

private def check (ok : Bool) (why : String) : IO Unit :=
  unless ok do throw (IO.userError why)

private def own (s : State realm) (a : Addr) (name : String) : Option Property :=
  (s.objAt a).bind fun o => o.props.lookup (.str name)

private def direct (name : String) (args : List Val) : M realm Val :=
  Machine.call 20 (.host name) .undef args

private def checkSingle : IO Unit := do
  let .ok (target, desc) s := setup initial | throw <| IO.userError "setup"
  let args := [Val.obj target, .str "x", .obj desc]
  let object := direct Object.definePropertyHandle
  let reflect := direct IntrinsicName.reflectDefineProperty
  let .ok (.bool false) refused := reflect args s
    | throw <| IO.userError "Reflect must refuse without throwing"
  check ((refused.objAt ⟨1, 2⟩).isNone && own refused target "x" == some fixed) "Reflect wrote on refusal"
  let .ok (.error (.obj a)) caught := attempt (object args) refused
    | throw <| IO.userError "missing native TypeError"
  let .ok (.error (.obj b)) after := attempt (object args) caught
    | throw <| IO.userError "second throw"
  let some err := after.objAt a | throw <| IO.userError "lost first error"
  check (a == ⟨1, 2⟩ && b == ⟨1, 3⟩ && err.proto == some (errorFamilyProto false (some .type)) &&
    own after target "x" == some fixed) "identity or target changed"
  let .unknown (.model _) _ := attempt (readOwnProperty a "message") after
    | throw <| IO.userError "invented diagnostic"
  let .ok (.bool true) written := reflect [.obj target, .str "added", .obj desc] after
    | throw <| IO.userError "Reflect did not accept"
  check (own written target "added" == some (.data (.bool true) false false false)) "missing write"
  for api in [object, reflect] do
    let .throw (.obj _) _ := api [.null, .host "opaque", .null] s
      | throw <| IO.userError "target must be checked before key"
    let .unknown (.model _) _ := api [.obj target, .host "opaque", .null] s
      | throw <| IO.userError "key must be converted before descriptor"
    let .throw (.obj _) _ := api [.obj target, .str "x", .null] s
      | throw <| IO.userError "invalid descriptor is abrupt even on Reflect"

/-- A getter on the second descriptor sees no write from the first. Its
own side effect survives both a later refusal and a conversion throw. -/
private def checkBatch (abrupt : Bool) : IO Unit := do
  let .ok (target, desc) start := setup initial | throw <| IO.userError "setup"
  let prepare : M realm Addr := do
    let second ← alloc { proto := none, props := [("value", .accessor (.host "get") .undef true true)] }
    alloc { proto := none, props := [("added", .data (.obj desc) true true true),
                      ("x", .data (.obj second) true true true)] }
  let .ok source s := prepare start | throw <| IO.userError "source"
  let getter : Call realm := fun _ _ _ => do
    let before ← getNonProxyObj target
    if (before.props.lookup (.str "added")).isSome then unknown "wrote during conversion"
    createData target "seen" (.bool true)
    if abrupt then throwVal (.str "sentinel") else pure (.bool true)
  let .ok (.error caught) after := attempt (objectDefineProperties getter [.obj target, .obj source]) s
    | throw <| IO.userError "batch did not throw"
  check ((own after target "seen").isSome && own after target "x" == some fixed) "lost getter effects"
  if abrupt then
    check (caught == .str "sentinel" && (own after target "added").isNone) "conversion must precede writes"
  else
    let .obj a := caught | throw <| IO.userError "batch failure not native"
    check ((after.objAt a).bind Obj.proto == some (errorFamilyProto false (some .type)) &&
      own after target "added" == some (.data (.bool true) false false false)) "earlier definition lost"

def main : IO Unit := do
  checkSingle
  checkBatch true
  checkBatch false
