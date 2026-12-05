import EsmSplit.CoreJS.Eval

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

/-- `program` ends `sealed` in the sealed world and normally in the probe world, which seals nothing. -/
private def check (name : String) (program : List Stmt) (sealed : String) : IO Unit := do
  let inSealed := ending (runProgram sealedWorld [] 1000 (.single program))
  let inProbe := ending (runProgram World.probe [] 1000 (.single program))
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
