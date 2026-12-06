import EsmSplit.CoreJS.Eval

open CoreJS

private def dataIs (obj : Option Obj) (key : String) (value : Val) (w e c : Bool) : Bool :=
  match obj.bind (fun o => o.props.lookup (.str key)) with
  | some (.data v writable enumerable configurable) =>
    decide (v = value) && writable == w && enumerable == e && configurable == c
  | _ => false

private def methodAttributes (obj : Option Obj) (key : String) : Bool :=
  match obj.bind (fun o => o.props.lookup (.str key)) with
  | some (.data (.host _) true false true) => true
  | _ => false

private def isUnknown {α : Type} : Res World.probe α → Bool
  | .unknown .. => true
  | _ => false

private def errorWorld (error domException : HostValue) : World :=
  { World.probe with
    hostRef := fun
      | .binding "Error", state => some (error, state)
      | .binding "DOMException", state => some (domException, state)
      | _, _ => none }

private def realm : World := errorWorld (.identity "%Error%") (.identity "%DOMException%")

private def binding (name : String) : Expr := .prim (.globalRef name) []

private def derived (base : Expr) : Expr := .derived (.fixed "Derived") false base [] none

private def runExpr (world : World) (expr : Expr) : Res world Val :=
  evalExpr 50 ⟨[], .undef, none⟩ expr { initialState world 1 [] with region := 1 }

private def heritage (name : String) : M realm Bool := do
  let eval := evalExpr 50 ⟨[], .undef, none⟩
  let call := callFn 50
  let base ← eval (binding name)
  let subclass ← eval (derived (binding name))
  let baseProto ← getProp call base (.str "prototype")
  let subclassProto ← getProp call subclass (.str "prototype")
  let parent ← prim call .getPrototypeOf [subclass]
  let parentProto ← prim call .getPrototypeOf [subclassProto]
  let constructor ← getProp call baseProto (.str "constructor")
  pure (parent == base && parentProto == baseProto && constructor == base)

private def modeledHeritage : M realm (List Bool) := do
  let eval := evalExpr 50 ⟨[], .undef, none⟩
  let call := callFn 50
  let error ← eval (binding "Error")
  let domException ← eval (binding "DOMException")
  let errorPrototype ← getProp call error (.str "prototype")
  let domPrototype ← getProp call domException (.str "prototype")
  let errorParent ← prim call .getPrototypeOf [error]
  let domParent ← prim call .getPrototypeOf [domException]
  let domProtoParent ← prim call .getPrototypeOf [domPrototype]
  let abortCode ← getProp call domException (.str "ABORT_ERR")
  let protoCode ← getProp call domPrototype (.str "ABORT_ERR")
  let tag ← getProp call domPrototype (.wellKnownSymbol .toStringTag)
  pure [← heritage "Error", ← heritage "DOMException", domParent == errorParent,
    domProtoParent == errorPrototype, abortCode == .num 20, protoCode == .num 20, tag == .str "DOMException"]

private def checkBoundaries : IO Unit := do
  for (name, identity) in [("Error", "%Error%"), ("DOMException", "%DOMException%")] do
    match runExpr realm (.call (binding name) []), runExpr realm (.new (derived (binding name)) []) with
    | .unknown (.world called) _, .unknown (.world constructed) _ =>
      unless called == s!"host function {identity} is called" && constructed == s!"host value {identity} is constructed" do
        throw (IO.userError "error call or construction reached the wrong host identity")
    | _, _ => throw (IO.userError "error call and construction must remain host operations")
  let replaced := errorWorld (.identity "CustomError") (.identity "CustomDOMException")
  for (name, identity) in [("Error", "CustomError"), ("DOMException", "CustomDOMException")] do
    match runExpr replaced (binding name), runExpr replaced (.new (binding name) []) with
    | .ok (.host seen) _, .unknown (.world reason) _ =>
      unless seen == identity && reason == s!"host value {identity} is constructed" do
        throw (IO.userError "a replaced global lost its host identity")
    | _, _ => throw (IO.userError "a replaced error global was treated as intrinsic")
  let replaced := errorWorld .undef .undef
  for name in ["Error", "DOMException"] do
    match runExpr replaced (derived (binding name)) with
    | .throw (.error .type _) _ => IO.println "TypeError"
    | _ => throw (IO.userError "a non-constructor error global became a superclass")
  match runExpr World.probe (binding "Error") with
  | .unknown (.unansweredHostRef (.binding "Error")) _ => pure ()
  | _ => throw (IO.userError "an unobserved Error binding became an intrinsic")

def main : IO Unit := do
  let s := initialState World.probe 1 []
  let ctor := s.objAt errorConstructor
  let proto := s.objAt errorProto
  let results :=
    [errorConstructor != errorProto, ctor.any (fun o => o.proto == some functionProto),
      proto.any (fun o => o.proto == some objectProto),
      dataIs ctor "name" (.str "Error") false false true,
      dataIs ctor "length" (.num 1) false false true,
      dataIs ctor "prototype" (.obj errorProto) false false false,
      dataIs proto "constructor" (.obj errorConstructor) true false true,
      dataIs proto "name" (.str "Error") true false true,
      dataIs proto "message" (.str "") true false true, methodAttributes proto "toString"]
  unless
    isUnknown (callFn 10 (.obj errorConstructor) .undef [] s) &&
      isUnknown (construct 10 (.obj errorConstructor) [] s) do
    throw (IO.userError "unmodeled Error behavior must remain unknown")
  IO.println (String.intercalate "\n" (results.map toString))
  let state : State realm := { initialState realm 1 [] with region := 1 }
  match modeledHeritage state with
  | .ok heritage _ => IO.println (String.intercalate "\n" (heritage.map toString))
  | .unknown why _ => throw (IO.userError why.message)
  | _ => throw (IO.userError "error heritage failed")
  checkBoundaries
