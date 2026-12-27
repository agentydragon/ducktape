module

import CoreJS.Machine.Basic

public section

open CoreJS

private def require (ok : Bool) (why : String) : IO Unit :=
  unless ok do
    throw (IO.userError why)

/-- Seals `Object.prototype` and `Array.prototype` under test-only promise ids. -/
private def sealedWorld : World :=
  { World.probe with
    sealed := [(objectProto.index, "test-sealed-object"), (arrayProto.index, "test-sealed-array")] }

private def ending {W : World} : Res W Unit → String
  | .ok .. => "normal"
  | .throw .. => "throw"
  | .unknown why _ => s!"unknown: {why}"
  | .fuel => "fuel"
  | .violated promise => s!"violated {promise}"

private def key (k : String) : Expr :=
  .str (.text k)

/-- `Object.getPrototypeOf({})`, which is `Object.prototype`. -/
private def objectPrototype : Expr :=
  .prim .getPrototypeOf [.obj []]

/-- `Object.getPrototypeOf([])`, which is `Array.prototype`. -/
private def arrayPrototype : Expr :=
  .prim .getPrototypeOf [.arr []]

private def rootWorld (target : String) : World :=
  { World.probe with
    absentRootKeys := [(.str "locked", "test-root-key")]
    talk := fun
      | .host (.embedder "writeRoot") _ [.handle root] false, state =>
        (.set (.handle root) (.prim (.str (.text target))) (.prim (.num 1)), state)
      | .host (.embedder "invoke") _ [.handle callback] false, state =>
        (.call (.handle callback) (.prim .undef) [], state)
      | .value result, state => (.done result, state)
      | message, state => World.probe.talk message state }

private def editRoot (k : String) : Stmt :=
  .expr (.assign (.member objectPrototype (key k)) (.num 1))

private def observeRoot (k : String) : Stmt :=
  .ite (.binary .strictEq (.get objectPrototype (key k)) (.num 1))
    (.block []) (.throw (.str "unrelated write was lost"))

private def checkRoot (name target : String) (program : List Stmt) (expected : String)
    (observeUnprotected : List Stmt := []) : IO Unit := do
  let world := rootWorld target
  let observed := ending (Machine.runProgram world [] 1000 (.single program))
  require (observed == expected) s!"{name}, protected root: {observed}"
  let ordinary := ending (Machine.runProgram { world with absentRootKeys := [] } [] 1000
    (.single (program ++ observeUnprotected)))
  require (ordinary == "normal") s!"{name}, unrestricted root: {ordinary}"

/-- `program` ends `sealed` in the sealed world and normally in the probe world, which seals nothing. -/
private def check (name : String) (program : List Stmt) (sealed : String) : IO Unit := do
  let inSealed := ending (Machine.runProgram sealedWorld [] 1000 (.single program))
  let inProbe := ending (Machine.runProgram World.probe [] 1000 (.single program))
  require (inSealed == sealed) s!"{name}, sealed world: {inSealed}"
  require (inProbe == "normal") s!"{name}, probe world: {inProbe}"

def main : IO Unit := do
  check "Object.prototype.x = 1"
    [.expr (.assign (.member objectPrototype (key "x")) (.num 1))] "violated test-sealed-object"
  check "Object.defineProperty(Object.prototype, \"x\", {value: 1})"
    [.expr (.prim .defineProperty [objectPrototype, key "x", .obj [.init (key "value") (.num 1)]])]
    "violated test-sealed-object"
  check "delete Object.prototype.hasOwnProperty"
    [.expr (.delete objectPrototype (key "hasOwnProperty"))] "violated test-sealed-object"
  check "Object.setPrototypeOf(Array.prototype, null)"
    [.expr (.prim .setPrototypeOf [arrayPrototype, .null])] "violated test-sealed-array"
  -- Ordinary objects stay writable in the sealed world.
  check "writes to an ordinary object"
    [.decl .const "o" (.obj []), .expr (.assign (.member (.var "o") (key "x")) (.num 1)),
      .expr (.prim .defineProperty [.var "o", key "y", .obj [.init (key "value") (.num 2)]]),
      .expr (.delete (.var "o") (key "x")), .expr (.prim .setPrototypeOf [.var "o", .null])]
    "normal"
  -- Only a modification breaks the promise: deleting an absent key changes nothing.
  check "delete Object.prototype.absent" [.expr (.delete objectPrototype (key "absent"))] "normal"
  let unsupported := "unknown: unsupported inherited global lookup after Object.prototype write: test-root-key"
  checkRoot "allow an unrelated own property" "" [editRoot "other", observeRoot "other"] "normal"
  checkRoot "preserve an absent key on direct write" "" [editRoot "locked"] unsupported
    [observeRoot "locked"]
  checkRoot "preserve the null prototype link" ""
    [.expr (.prim .setPrototypeOf [objectPrototype, .prim .create [.null]])] unsupported
  checkRoot "allow unrelated writes from opaque code" "other"
    [.expr (.call (.host (.embedder "writeRoot")) [objectPrototype]), observeRoot "other"] "normal"
  checkRoot "preserve an absent key from opaque request writes" "locked"
    [.expr (.call (.host (.embedder "writeRoot")) [objectPrototype])] unsupported [observeRoot "locked"]
  let callback := Expr.func (.mk (.fixed "") .normal false [] [editRoot "locked"])
  checkRoot "preserve an absent key when opaque code calls back" ""
    [.expr (.call (.host (.embedder "invoke")) [callback])] unsupported [observeRoot "locked"]
  let setter := Expr.func (.mk (.fixed "") .normal false ["value"]
    [.expr (.assign (.member (.var "root") (key "locked")) (.var "value"))])
  checkRoot "preserve an absent key when a setter writes through an alias" ""
    [.decl .const "root" objectPrototype,
      .decl .const "receiver" (.obj []),
      .expr (.prim .defineProperty [.var "receiver", key "entry", .obj [.init (key "set") setter]]),
      .expr (.assign (.member (.var "receiver") (key "entry")) (.num 1))]
    unsupported [observeRoot "locked"]

end
