module

import CoreJS.Machine.Basic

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

private def direct (name : HostIdentity) (args : List Val) : M realm Val :=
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
    let .throw (.obj _) _ := api [.null, .host (.embedder "opaque"), .null] s
      | throw <| IO.userError "target must be checked before key"
    let .unknown (.model _) _ := api [.obj target, .host (.embedder "opaque"), .null] s
      | throw <| IO.userError "key must be converted before descriptor"
    let .throw (.obj _) _ := api [.obj target, .str "x", .null] s
      | throw <| IO.userError "invalid descriptor is abrupt even on Reflect"

/-- A getter on the second descriptor sees no write from the first. Its
own side effect survives both a later refusal and a conversion throw. -/
private def checkBatch (abrupt : Bool) : IO Unit := do
  let .ok (target, desc) start := setup initial | throw <| IO.userError "setup"
  let prepare : M realm Addr := do
    let second ← alloc { proto := none, props := [("value", .accessor (.host (.embedder "get")) .undef true true)] }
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

private def checkAccessorUpdates : IO Unit := do
  let original := Property.accessor (.host (.embedder "read")) (.host (.embedder "write")) false true
  let .ok target start := alloc { proto := none, props := [("x", original)] } initial
    | throw <| IO.userError "accessor setup"
  let update (fields : List (PropertyKey × Property)) : M realm Val := do
    let d ← alloc { proto := none, props := fields }
    direct Object.definePropertyHandle [.obj target, .str "x", .obj d]
  let .ok _ changed := update [("enumerable", .data (.bool true) true true true)] start
    | throw <| IO.userError "generic update failed"
  check (own changed target "x" == some (.accessor (.host (.embedder "read")) (.host (.embedder "write")) true true))
    "generic descriptor lost the accessors"
  let .ok _ cleared := update [("set", .data .undef true true true)] changed
    | throw <| IO.userError "explicit undefined setter failed"
  check (own cleared target "x" == some (.accessor (.host (.embedder "read")) .undef true true))
    "omitted getter or explicit undefined setter lost"
  let .ok _ data := update [("value", .data .undef true true true)] cleared
    | throw <| IO.userError "explicit undefined value failed"
  check (own data target "x" == some (.data .undef false true true))
    "explicit undefined value must convert a configurable accessor to data"

/-- Field reads can have effects even when conversion ultimately fails. -/
private def checkMixed (badGetter : Bool) : IO Unit := do
  let .ok (target, _) start := setup initial | throw <| IO.userError "setup"
  let .ok desc s := alloc { proto := none, props := [
      ("value", .data .undef true true true),
      ("get", .accessor (.host (.embedder "get")) .undef true true),
      ("set", .accessor (.host (.embedder "set")) .undef true true)] } start
    | throw <| IO.userError "mixed descriptor setup"
  let read : Call realm := fun f _ _ => do
    if f == .host (.embedder "get") then
      createData target "getter" (.bool true)
      return if badGetter then .num 0 else .undef
    let before ← getNonProxyObj target
    if (before.props.lookup (.str "getter")).isNone then unknown "setter read before getter"
    createData target "setter" (.bool true)
    return .undef
  let .throw (.obj err) after := defineProperty read false [.obj target, .str "new", .obj desc] s
    | throw <| IO.userError "mixed descriptor did not throw"
  check ((after.objAt err).bind Obj.proto == some (errorFamilyProto false (some .type)) &&
    (own after target "new").isNone && (own after target "getter").isSome &&
    (own after target "setter").isNone == badGetter) "wrong descriptor validation order"

def main : IO Unit := do
  checkSingle
  checkAccessorUpdates
  checkMixed false
  checkMixed true
  checkBatch true
  checkBatch false
