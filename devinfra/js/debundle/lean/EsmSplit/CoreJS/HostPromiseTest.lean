module

import EsmSplit.CoreJS.HostPromise
import EsmSplit.CoreJS.StableIntrinsic

public section

open CoreJS

private def require (ok : Bool) (why : String) : IO Unit :=
  unless ok do
    throw (IO.userError why)

private def refuses (r : Except String HostPromises) (needle : String) (why : String) : IO Unit :=
  match r with
  | .ok _ => throw (IO.userError s!"{why}: accepted")
  | .error msg => require ((msg.splitOn needle).length > 1) s!"{why}: {msg}"

private def comparisonWorld : World :=
  { World.probe with
    hostRef := fun
      | .binding "window", state => some (.identity "window", state)
      | .property "window" "self", state => some (.identity "self", state)
      | .property "window" "document", state => some (.identity "document", state)
      | .property "document" "all", state => some (.identity "document.all", state)
      | _, _ => none
    hostObject := fun
      | "window" | "self" => some { identity := "window" }
      | "document" => some { identity := "document" }
      | "document.all" => some { identity := "document.all", htmlDda := true }
      | _ => none }

private def checkHostComparisons : IO Unit := do
  match strictEq (.host "Number") (.host "Number") with
  | .ok true => pure ()
  | _ => throw (IO.userError "the registered Number identity was not compared as an intrinsic")
  match strictEq (.host "Number") (.host "%Number.isFinite%") with
  | .ok false => pure ()
  | _ => throw (IO.userError "distinct registered Number identities were conflated")
  match strictEq (.host "Number") (.host "unclassified") with
  | .error (.unknown "host value Number is inspected") => pure ()
  | _ => throw (IO.userError "a native identity compared with an opaque host value")
  let window := Expr.prim (.globalRef "window") []
  let self := Expr.get window (.str "self")
  let document := Expr.get window (.str "document")
  let all := Expr.get document (.str "all")
  let comparisons := [
    ("window === window.self", Expr.binary .strictEq window self),
    ("window !== window.document", .binary .strictNe window document),
    ("window == window.self", .binary .eq window self),
    ("window != window.document", .binary .ne window document),
    ("document.all == document.all", .binary .eq all all),
    ("window !== {}", .binary .strictNe window (.obj [])),
    ("document.all !== undefined", .binary .strictNe all .undef),
    ("null !== document.all", .binary .strictNe .null all),
    ("document != null", .binary .ne document .null),
    ("undefined != document", .binary .ne .undef document),
    ("document.all == undefined", .binary .eq all .undef),
    ("null == document.all", .binary .eq .null all),
    ("!(document.all != null)", .unary .not (.binary .ne all .null))]
  for (name, expr) in comparisons do
    match runProgram comparisonWorld [] 1000 (.single [.ite expr (.block []) (.throw (.str name))]) with
    | .ok .. => pure ()
    | .unknown reason _ => throw (IO.userError s!"{name}: {reason}")
    | _ => throw (IO.userError name)
  let opaqueHandle := Expr.host "unclassified"
  for expr in [Expr.binary .strictEq window opaqueHandle, .binary .strictNe opaqueHandle opaqueHandle,
      .binary .eq window opaqueHandle, .binary .ne opaqueHandle opaqueHandle,
      .binary .eq opaqueHandle .null, .binary .ne .undef opaqueHandle] do
    match runProgram comparisonWorld [] 1000 (.single [.expr expr]) with
    | .unknown (.model "host value unclassified is inspected") _ => pure ()
    | _ => throw (IO.userError "comparison accepted an unclassified handle")
  match runProgram World.probe [] 1000 (.single [.expr (.binary .eq (.host "document.all") .null)]) with
  | .unknown (.model "host value document.all is inspected") _ => pure ()
  | _ => throw (IO.userError "a handle's spelling supplied its HTMLDDA classification")
  match runProgram comparisonWorld [] 1000 (.single [.expr (.binary .eq document (.num 0))]) with
  | .unknown (.model "host value document is inspected") _ => pure ()
  | _ => throw (IO.userError "object-to-primitive coercion bypassed the host boundary")

private def splitWorld : World :=
  { World.probe with talk := fun
      | .host "String.prototype.split" receiver [separator, limit] false, state =>
        (.prim .stringSplit [receiver, separator, limit], state)
      | .value result, state => (.done result, state)
      | message, state => World.probe.talk message state }

private def checkStringSplit : IO Unit := do
  let splitKey := Expr.get (.host "%Symbol%") (.str "split")
  let getterMark := Expr.assignOp (.var "trace") .add (.str "get:")
  let splitter := Expr.func (.mk (.fixed "") .normal false ["text", "limit"]
    [.ret (.binary .add .this (.var "limit"))])
  let getter := Expr.func (.mk (.fixed "") .normal false []
    [.ite (.binary .strictEq .this (.str ".")) (.expr getterMark) (.throw (.str "wrong getter receiver")),
     .ret splitter])
  let descriptor := Expr.obj [.init (.str "get") getter]
  let stringProto := Expr.get (.get (.prim .globalObject []) (.str "String")) (.str "prototype")
  for owner in [stringProto, .prim .getPrototypeOf [.obj []]] do
    let body := [
      Stmt.decl .let_ "trace" (.str ""),
      .expr (.prim .defineProperty [owner, splitKey, descriptor]),
      .decl .const "split" (.callMethod (.str "a.b") (.str "split") [.str ".", .str "raw limit"]),
      .ite (.binary .strictEq (.binary .add (.var "trace") (.var "split")) (.str "get:.raw limit"))
        (.block []) (.throw (.str "inherited split getter"))]
    match runProgram splitWorld [] 1000 (.single body) with
    | .ok .. => pure ()
    | .unknown reason _ => throw (IO.userError reason.message)
    | _ => throw (IO.userError "inherited split getter order or receiver")

  let pieces (text separator : String) (limit : Expr) : Expr :=
    .callMethod (.str (.text text)) (.str "split") [.str (.text separator), limit]
  let cases : List (Expr × List JSString) := [
    (pieces "" "" .undef, []),
    (pieces "a" "," (.num 0), []),
    (pieces ",a,," "," (.num 3), ["", "a", ""]),
    (pieces "ababa" "ab" .undef, ["", "", "a"]),
    (pieces "a--b--" "--" .undef, ["a", "b", ""]),
    (pieces "🙂" "" .undef, [JSString.ofUnits [0xd83d], JSString.ofUnits [0xde42]])]
  for (expr, expected) in cases do
    let state := initialState splitWorld 1 []
    let readPieces : M splitWorld (Val × List Val) := do
      let result ← evalExpr 1000 ⟨[], .undef, none⟩ expr
      let read := getProp (callFn 1000) result
      return (← read (.str "length"), ← (List.range expected.length).mapM fun i => read (.str (toString i)))
    match readPieces state with
    | .ok (length, values) _ =>
      require (length == .num (Float.ofNat expected.length) && values == expected.map Val.str)
        "split returned different pieces"
    | .unknown reason _ => throw (IO.userError reason.message)
    | _ => throw (IO.userError "string split did not complete")

private def checkHostTruthiness : IO Unit := do
  let window := Expr.host "window"
  let all := Expr.host "document.all"
  let examples : List (String × Expr) := [
    ("window && true", .logical .and window (.bool true)),
    ("window || false", .binary .strictEq (.logical .or window (.bool false)) window),
    ("document.all && true", .binary .strictEq (.logical .and all (.bool true)) all),
    ("document.all || true", .logical .or all (.bool true)),
    ("document.all ?? true", .binary .strictEq (.logical .nullish all (.bool true)) all),
    ("!document.all", .unary .not all),
    ("window ? true : false", .cond window (.bool true) (.bool false)),
    ("window?.self", .binary .strictEq (.chain window [.guard, .get (.str "self")]) window)]
  for (name, expr) in examples do
    match runProgram comparisonWorld [] 1000 (.single [.ite expr (.block []) (.throw (.str name))]) with
    | .ok .. => pure ()
    | .unknown reason _ => throw (IO.userError s!"{name}: {reason}")
    | _ => throw (IO.userError name)
  let handle := Expr.host "unclassified"
  for expr in [Expr.unary .not handle, .logical .nullish handle .null, .cond handle .null .undef] do
    match runProgram comparisonWorld [] 1000 (.single [.expr expr]) with
    | .unknown (.model "host value unclassified is inspected") _ => pure ()
    | _ => throw (IO.userError "truthiness accepted an unclassified handle")

private def checkDescriptorComparisons : IO Unit := do
  let original := Val.host "original"
  let replacement := Val.str "replacement"
  let descriptor : Desc := { value := some replacement }
  for configurable in [false, true] do
    match applyDesc (some (.data original true false configurable)) descriptor with
    | .ok (some (.data value true false flag)) =>
      require (value == replacement && flag == configurable) "write changed data property attributes"
    | _ => throw (IO.userError "a writable data update inspected the old value")
  match applyDesc (some (.data original false false true)) descriptor with
  | .ok (some (.data value false false true)) =>
    require (value == replacement) "configurable data property kept the old value"
  | _ => throw (IO.userError "a configurable data update inspected the old value")
  match applyDesc (some (.accessor original .undef false true)) { get := some .undef } with
  | .ok (some (.accessor .undef .undef false true)) => pure ()
  | _ => throw (IO.userError "a configurable accessor update inspected the old getter")
  let fixed := some (Property.data original false false false)
  match applyDesc fixed descriptor with
  | .error (.unknown _) => pure ()
  | _ => throw (IO.userError "updating a fixed value skipped the identity comparison")
  match applyDesc fixed { descriptor with writable := some true } with
  | .ok none => pure ()
  | _ => throw (IO.userError "a forbidden writable attribute inspected the old value")

private def checkFunctionMetadata : IO Unit := do
  let realm := (HostPromise.premisesFor [.ecmascript]).specialize World.probe
  let env : Env := ⟨[], .undef, none⟩
  let objectMethod := Expr.get (.prim (.globalRef "Object") []) (.str "toString")
  let functionPrototype := Expr.get (.prim (.globalRef "Function") []) (.str "prototype")
  let compare : M realm Bool := do
    let value ← evalExpr 100 env objectMethod
    let method ← evalExpr 100 env (.get functionPrototype (.str "toString"))
    let fn ← getNonProxyObj (← requireObj "Function.prototype.toString" method)
    let same := value == method
    match fn.props.lookup (.str "name"), fn.props.lookup (.str "length") with
    | some (.data (.str name) false false true), some (.data (.num length) false false true) =>
      pure (same && name == "toString" && length == 0)
    | _, _ => pure false
  let state := initialState realm 1 []
  match compare state with
  | .ok result _ => require result "native toString identity or descriptors differed"
  | .unknown reason _ => throw (IO.userError reason.message)
  | _ => throw (IO.userError "reading native toString failed")
  let replaced : M realm Val := do
    let prototype ← evalExpr 100 env functionPrototype
    setProp (callFn 100) prototype (.str "toString") (.num 0)
    evalExpr 100 env objectMethod
  match replaced state with
  | .unknown (.model "cannot verify Object.toString after Function.prototype.toString changed") _ => pure ()
  | _ => throw (IO.userError "the Object.toString observation survived replacing Function.prototype.toString")

private def checkAmbientUndefinedType : IO Unit := do
  require ((HostPromise.ofId "typeof-undefined:").toOption.isNone) "an empty typeof name is invalid"
  for (binding, id) in [("require", "typeof-require-undefined"), ("loaderHook", "typeof-undefined:loaderHook")] do
    let promise ← IO.ofExcept (HostPromise.ofId id)
    require (promise.id == id) "the host typeof promise lost its ID"
    let supplied : HostPromise := .observations "loader" { typeofBindings := [(binding, .function)] }
    let loader ← IO.ofExcept (({} : HostPromises).add supplied)
    refuses (loader.add promise) "same typeof observation" s!"a loader exposes callable {binding}"
    for (premise, expected) in [(promise, "undefined"), (supplied, "function")] do
      let world := (HostPromise.premisesFor [premise]).specialize World.probe
      let state := initialState world 0 []
      match evalExpr 100 ⟨[], .undef, none⟩ (.prim (.globalTypeof binding) []) state with
      | .ok (.str value) _ => require (value == (expected : JSString)) "the host typeof result changed"
      | _ => throw (IO.userError s!"the host did not answer typeof {binding}")
      match readHostRef (.binding binding) state with
      | .unknown (.unansweredHostRef (.binding name)) _ =>
        require (name == binding) "the unanswered host reference changed"
      | _ => throw (IO.userError "the typeof premise established a bare binding read")

def main : IO Unit := do
  checkFunctionMetadata
  checkAmbientUndefinedType
  checkStringSplit
  checkDescriptorComparisons
  checkHostComparisons
  checkHostTruthiness
  match readHostRef (.binding "console") (initialState World.probe 0 []) with
  | .unknown (.unansweredHostRef (.binding "console")) _ => pure ()
  | _ => throw (IO.userError "an unanswered global read lost its host reference")
  -- `ecmascript` fixes the reads. The ECMAScript type follows even
  -- when the world supplies no separate typeof observations.
  let language := HostPromise.premisesFor [.ecmascript]
  require (language.typeofBindings == [("BigInt", .function)])
    "BigInt remains an independent typeof-only observation"
  require (!(language.typeofIdentities.any fun (id, _) =>
      ["%Math.abs%", "%Math.clz32%", "%Math.floor%"].contains id))
    "ECMAScript derives registered Math callable types without duplicate observations"
  require ((intrinsicType? "Number").map TypeofTag.text == some "function" &&
      (intrinsicType? "%Math.abs%").map TypeofTag.text == some "function")
    "registered native identities supply their ECMAScript typeof"
  let symbol := HostRef.property "%Symbol%" "for"
  let realm := language.specialize World.probe
  let state := initialState realm 0 []
  let guardExpr := Expr.logical .and
    (.binary .strictEq (.prim (.globalTypeof "Symbol") []) (.str "function"))
    (.binary .strictEq (.unary .typeof (StableIntrinsic.unreplacedSymbol.readExpr)) (.str "function"))
  match evalExpr 100 ⟨[], .undef, none⟩ guardExpr state with
  | .ok (.bool true) _ => pure ()
  | _ => throw (IO.userError "unreplaced Symbol did not settle its typeof guard")
  for constructor in [CoreJS.Promise.identity, CoreJS.Error.identity] do
    let reads : HostPremises := { refs := [(.binding "saved", .identity constructor)] }
    let savedWorld := reads.specialize World.probe
    match evalExpr 100 ⟨[], .undef, none⟩ (.prim (.globalTypeof "saved") [])
        (initialState savedWorld 0 []) with
    | .ok (.str t) _ => require (t == "function") s!"wrong typeof for {constructor}"
    | _ => throw (IO.userError s!"reading {constructor} did not settle typeof")
  let promise := Val.host CoreJS.Promise.identity
  let error := Val.host CoreJS.Error.identity
  match strictEq promise promise, strictEq promise error with
  | .ok true, .ok false => pure ()
  | _, _ => throw (IO.userError "native Promise and Error identities were not comparable")
  let replaced : HostPremises := { refs := [(.binding "Symbol", .identity "%Symbol%"), (symbol, .number 0)] }
  match evalExpr 100 ⟨[], .undef, none⟩ (.unary .typeof StableIntrinsic.unreplacedSymbol.readExpr)
      (initialState (replaced.specialize World.probe) 0 []) with
  | .ok (.str t) _ => require (t == "number") "typeof ignored the replacement value"
  | _ => throw (IO.userError "typeof did not inspect the actual property value")
  -- Override the ambient binding while retaining the standard receiver's property reads.
  let bindings : HostPremises := { refs := [(.binding "saved", .identity "%Math%"), (.binding "Math", .identity "other")] }
  let aliasWorld := bindings.specialize realm
  let member := fun name => Expr.get (.prim (.globalRef name) []) (.str "min")
  match evalExpr 10 ⟨[], .undef, none⟩ (member "saved") (initialState aliasWorld 0 []) with
  | .ok (.host "%Math.min%") _ => pure ()
  | _ => throw (IO.userError "saved realm receiver lost its static method")
  match evalExpr 10 ⟨[], .undef, none⟩ (member "Math") (initialState aliasWorld 0 []) with
  | .unknown (.unansweredHostRef (.property "other" "min")) _ => pure ()
  | _ => throw (IO.userError "a rebound global inherited the native static method")
  let window := HostPromise.premisesFor [HostPromise.windowStartup]
  require (window.refs.lookup (.binding "document") == some (.identity "document") &&
    window.refs.lookup (.property "document" "nodeType") == some (.number 0x4022000000000000) &&
    (window.typeofBindings.lookup "Worker").isNone && (window.refs.lookup symbol).isNone)
    "selecting Window described an undeclared capability"
  let given ← IO.ofExcept (({} : HostPromises).add HostPromise.ecmascript)
  refuses (given.add (.observations "other" { typeofIdentities := [("Proxy", .object)] }))
    "same typeof observation" "conflicting host identity types"
  refuses (given.add (.observations "other" { typeofBindings := [("Proxy", .undefined)] }))
    "type of the value read from Proxy" "conflicting global types"
  refuses (given.add (.observations "other" { typeofIdentities := [("%Symbol.for%", .object)] }))
    "intrinsic type" "the host cannot reclassify an intrinsic"
  let some base := (({} : HostPromises).add .ecmascript).toOption | throw (IO.userError "bundle refused")
  require (base.entries.map (fun (p, by_) => (p.id, by_)) ==
      [("ecmascript", none), (StableIntrinsic.standardMathPI.id, some "ecmascript"),
        (StableIntrinsic.unreplacedSymbol.id, some "ecmascript"),
        ("Object.defineProperty", some "ecmascript"),
        ("Object.defineProperties", some "ecmascript"), (StableIntrinsic.mathMin.id, some "ecmascript"),
        ("unreplaced-Map", some "ecmascript"), ("unreplaced-Set", some "ecmascript"),
        ("unreplaced-WeakMap", some "ecmascript"),
        ("unreplaced-WeakSet", some "ecmascript")])
    "a bundle brings what it implies"
  require (base.given == [.ecmascript]) "only the bundle is given"
  refuses (base.add .ecmascript) "is given twice (already given)" "bundle twice"
  refuses (base.add (.intrinsic .standardMathPI)) "is given twice (already implied by `ecmascript`)"
    "a promise the bundle implies"
  -- A test-only descriptor reading the binding `Math` as another host value.
  let other : StableIntrinsic := ⟨"test-other-Math", ⟨"Math", ⟨"test.otherMath"⟩⟩, ⟨"PI", .number 0⟩⟩
  refuses (base.add (.intrinsic other)) "contradicts `ecmascript`" "contradiction"
  let some both := (base.add (.importMetaAbsent "env")).toOption | throw (IO.userError "independent promise refused")
  require (both.given == [.ecmascript, .importMetaAbsent "env"]) "independent promises compose"
  require (HostPromise.importMetaAbsentKeys both.given == ["env"]) "absent keys"
  require (HostPromise.intrinsics both.given ==
      [.standardMathPI, .unreplacedSymbol, .objectDefineProperty, .objectDefineProperties, .mathMin])
    "implied intrinsics"
  require ((HostPromise.ofId "Math.E").toOption.isNone) "unknown promise"
  require ((HostPromise.ofId StableIntrinsic.standardMathPI.id).toOption.isNone) "an implied fact is not a promise"
  require ((HostPromise.ofId StableIntrinsic.unreplacedSymbol.id).toOption.isNone) "unreplaced-Symbol is not a promise"
  require ((HostPromise.ofId "unreplaced-WeakMap").toOption.isNone) "an implied binding fact is not a promise"
  let absent := HostPromise.globalPropertyUndefined "key:with:colons"
  require ((HostPromise.ofId absent.id).toOption == some absent) "global property names keep embedded colons"
  require (HostPromise.globalAbsentRootKeys [.ecmascriptGlobal, absent] == [(.str "key:with:colons", absent.id)])
    "only an undefined global property observation protects its inherited key"
  for key in ["", "toString", "__proto__", "Infinity", "NaN"] do
    require (HostPromise.ofId (HostPromise.globalPropertyUndefined key).id).toOption.isNone
      s!"invalid isolated global observation for {key}"
  let rootKey : HostPromise := .objectPrototypeOwnAbsent "key:with:colons"
  require ((HostPromise.ofId rootKey.id).toOption == some rootKey) "an absence promise preserves its exact key"
  require ((HostPromise.ofId StableIntrinsic.objectDefineProperty.id).toOption.isNone)
    "the native defineProperty read is derived from ecmascript"
  require ((HostPromise.ofId StableIntrinsic.objectDefineProperties.id).toOption.isNone)
    "the native defineProperties read is derived from ecmascript"
  -- A test-only descriptor reading the binding `WeakMap` as another host value.
  let otherWeakMap : StableIntrinsic := ⟨"test-other-WeakMap", ⟨"WeakMap", ⟨"test.otherWeakMap"⟩⟩, ⟨"size", .undef⟩⟩
  refuses (base.add (.intrinsic otherWeakMap)) "contradicts `ecmascript`" "a binding fact contradiction"
  let d := StableIntrinsic.standardMathPI
  let method := StableIntrinsic.mathMin
  require (d.evalValue? method.readExpr).isNone "an unreplaced Math binding establishes no writable method"
  require (method.evalValue? method.readExpr).isSome "the selected property observation establishes Math.min"
  -- `Symbol.for` of a string literal through the unreplaced `Symbol` is the registered symbol, without effects.
  let symbol := StableIntrinsic.unreplacedSymbol
  require (symbol.evalValue? (symbol.registryExpr "react.element")).isSome
    "Symbol.for of a string literal is pure under unreplaced-Symbol"
  require (d.evalValue? (symbol.registryExpr "react.element")).isNone "unreplaced-Math premises no Symbol.for"
  -- A key that is not a string literal may need user code to convert.
  require (symbol.evalValue? (.callMethod (.prim (.globalRef "Symbol") []) (.str "for") [.var "key"])).isNone
    "Symbol.for of a variable key is not pure"
