import EsmSplit.CoreJS.HostPromise

open CoreJS

private def require (ok : Bool) (why : String) : IO Unit :=
  unless ok do
    throw (IO.userError why)

private def refuses (r : Except String HostPromises) (needle : String) (why : String) : IO Unit :=
  match r with
  | .ok _ => throw (IO.userError s!"{why}: accepted")
  | .error msg => require ((msg.splitOn needle).length > 1) s!"{why}: {msg}"

private def hostObjects : World :=
  { World.probe with
    hostRef := fun
      | .property "intrinsic.Object" "prototype", state => some (.identity "intrinsic.Object.prototype", state)
      | _, _ => none
    hostObject := fun
      | "window" | "self" => some { identity := "window" }
      | "document.all" => some { identity := "document.all", htmlDda := true }
      | "Object" | "window.Object" => some { identity := "Object" }
      | _ => none }

private def checkHostObjects : IO Unit := do
  let window := Expr.host "window"
  let all := Expr.host "document.all"
  let objectProto := Expr.get (.host "intrinsic.Object") (.str "prototype")
  let getProtoOfEmpty := Expr.prim .getPrototypeOf [.obj []]
  let checks := [
    ("Object.prototype and Object.getPrototypeOf({}) alias", Expr.binary .strictEq objectProto getProtoOfEmpty),
    ("ordinary host object truth", Expr.logical .and window (.bool true)),
    ("HTMLDDA is falsy", .unary .not all),
    ("HTMLDDA is not nullish", .binary .strictEq (.logical .nullish all .undef) all),
    ("canonical names preserve aliases", .binary .strictEq window (.host "self")),
    ("property reads can name the same constructor", .binary .strictEq (.host "Object") (.host "window.Object")),
    ("different host objects compare unequal", .binary .strictNe window all),
    ("host objects differ from primitives", .binary .strictNe window (.str "window")),
    ("HTMLDDA is not strictly undefined", .binary .strictNe .undef all),
    ("a host-owned object differs from a modeled object", .binary .strictNe (.obj []) window)]
  for (name, expr) in checks do
    match runProgram hostObjects [] 1000 (.single [.ite expr (.block []) (.throw (.str name))]) with
    | .ok .. => pure ()
    | .unknown reason _ => throw (IO.userError s!"{name}: {reason}")
    | _ => throw (IO.userError name)
  let unknown := Expr.host "unclassified"
  for expr in [Expr.unary .not unknown, .binary .strictEq unknown unknown] do
    match runProgram hostObjects [] 1000 (.single [.expr expr]) with
    | .unknown "host value unclassified is inspected" _ => pure ()
    | _ => throw (IO.userError "an unclassified identity was inspected")
  let wrongProto := { hostObjects with hostRef := fun _ state => some (.identity "another.object", state) }
  match runProgram wrongProto [] 1000 (.single [.expr objectProto]) with
  | .unknown "ambient Object.prototype has an unsupported identity" _ => pure ()
  | _ => throw (IO.userError "an unconfirmed prototype reached the modeled object")

private def checkArrayBrand : IO Unit := do
  let isArray := Expr.host "intrinsic.Array.isArray"
  let realArray := Expr.arr [.num 1]
  let arrayLike := Expr.obj [.init (.str "length") (.num 1)]
  let inheritsArray := Expr.prim .create [realArray]
  let checks := [Expr.call isArray [realArray], .unary .not (.call isArray [arrayLike]),
    .unary .not (.call isArray [inheritsArray]), .unary .not (.call isArray [.null]),
    .unary .not (.call isArray []), .call isArray [realArray, .undef]]
  for expr in checks do
    match runProgram World.probe [] 1000 (.single [.ite expr (.block []) (.throw (.str "array brand"))]) with
    | .ok .. => pure ()
    | .unknown reason _ => throw (IO.userError reason)
    | _ => throw (IO.userError "incorrect array brand")
  match runProgram World.probe [] 1000 (.single [.expr (.call isArray [.host "unknown proxy"])]) with
  | .unknown "host function intrinsic.Array.isArray is called" _ => pure ()
  | _ => throw (IO.userError "the array brand of an opaque receiver needs its world")

private def checkSplitGetter : IO Unit := do
  let splitKey := Expr.get (.host "intrinsic.Symbol") (.str "split")
  let getterMark := Expr.assignOp (.var "trace") .add (.str "get:")
  let splitter := Expr.func (.mk (.fixed "") .normal false ["text", "limit"]
    [.ret (.binary .add .this (.var "limit"))])
  let getter := Expr.func (.mk (.fixed "") .normal false []
    [.expr getterMark, .ret splitter])
  let descriptor := Expr.obj [.init (.str "get") getter]
  let body := [
    Stmt.decl .let_ "trace" (.str ""),
    .expr (.prim .defineProperty [.prim .getPrototypeOf [.obj []], splitKey, descriptor]),
    .decl .const "split" (.prim .stringSplit [.str "a.b", .str ".", .str "raw limit"]),
    .ite (.binary .strictEq (.binary .add (.var "trace") (.var "split")) (.str "get:.raw limit"))
      (.block []) (.throw (.str "inherited split getter"))]
  match runProgram World.probe [] 1000 (.single body) with
  | .ok .. => pure ()
  | .unknown reason _ => throw (IO.userError reason)
  | _ => throw (IO.userError "inherited split getter order or receiver")

def main : IO Unit := do
  checkHostObjects
  checkArrayBrand
  checkSplitGetter
  let some base := (({} : HostPromises).add .standardGlobals).toOption | throw (IO.userError "bundle refused")
  require (base.entries.map (fun (p, by_) => (p.id, by_)) ==
      [("standard-globals", none), (StableIntrinsic.standardMathPI.id, some "standard-globals"),
        (StableIntrinsic.unreplacedSymbol.id, some "standard-globals"),
        ("unreplaced-Map", some "standard-globals"), ("unreplaced-Set", some "standard-globals"),
        ("unreplaced-WeakMap", some "standard-globals"),
        ("unreplaced-WeakSet", some "standard-globals")])
    "a bundle brings what it implies"
  require (base.given == [.standardGlobals]) "only the bundle is given"
  refuses (base.add .standardGlobals) "is given twice (already given)" "bundle twice"
  refuses (base.add (.intrinsic .standardMathPI)) "is given twice (already implied by `standard-globals`)"
    "a promise the bundle implies"
  -- A test-only descriptor reading the binding `Math` as another host value.
  let other : StableIntrinsic := ⟨"test-other-Math", "Math", "test.otherMath", "PI", .number 0⟩
  refuses (base.add (.intrinsic other)) s!"contradicts `{StableIntrinsic.standardMathPI.id}`" "contradiction"
  let some both := (base.add (.importMetaAbsent "env")).toOption | throw (IO.userError "independent promise refused")
  require (both.given == [.standardGlobals, .importMetaAbsent "env"]) "independent promises compose"
  require (HostPromise.importMetaAbsentKeys both.given == ["env"]) "absent keys"
  require (HostPromise.intrinsics both.given == [.standardMathPI, .unreplacedSymbol]) "implied intrinsics"
  require ((HostPromise.ofId "Math.E").toOption.isNone) "unknown promise"
  require ((HostPromise.ofId StableIntrinsic.standardMathPI.id).toOption.isNone) "an implied fact is not a promise"
  require ((HostPromise.ofId StableIntrinsic.unreplacedSymbol.id).toOption.isNone) "unreplaced-Symbol is not a promise"
  require ((HostPromise.ofId "unreplaced-WeakMap").toOption.isNone) "an implied binding fact is not a promise"
  -- A test-only descriptor reading the binding `WeakMap` as another host value.
  let otherWeakMap : StableIntrinsic := ⟨"test-other-WeakMap", "WeakMap", "test.otherWeakMap", "size", .undef⟩
  refuses (base.add (.intrinsic otherWeakMap)) "contradicts `unreplaced-WeakMap`" "a binding fact contradiction"
  -- `Math.min` read through the unreplaced `Math` is the method's identity.
  let d := StableIntrinsic.standardMathPI
  require (d.evalValue? (d.memberExpr "min")).isSome "a Math method read is pure under unreplaced-Math"
  require (d.evalValue? (d.memberExpr "tau")).isNone "a non-method Math key is not"
  -- `Symbol.for` of a string literal through the unreplaced `Symbol` is the registered symbol, without effects.
  let symbol := StableIntrinsic.unreplacedSymbol
  require (symbol.evalValue? (symbol.registryExpr "react.element")).isSome
    "Symbol.for of a string literal is pure under unreplaced-Symbol"
  require (d.evalValue? (symbol.registryExpr "react.element")).isNone "unreplaced-Math premises no Symbol.for"
  -- A key that is not a string literal may need user code to convert.
  require (symbol.evalValue? (.callMethod (.prim (.globalRef "Symbol") []) (.str "for") [.var "key"])).isNone
    "Symbol.for of a variable key is not pure"
