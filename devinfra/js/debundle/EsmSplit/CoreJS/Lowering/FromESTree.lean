module

public import Std.Data.HashMap
public import EsmSplit.CoreJS.Syntax
public import EsmSplit.ESTree.Syntax
public import EsmSplit.CoreJS.Lowering.ESTreeName
public import EsmSplit.CoreJS.Fragment
public import EsmSplit.CoreJS.Host.HostProfile
public import EsmSplit.CoreJS.Modules.ModuleInput
public import EsmSplit.CoreJS.Number
public import EsmSplit.CoreJS.OpaqueContext
public import EsmSplit.CoreJS.StructuralRefusal
public import EsmSplit.ESTree.Node

public section

/-! Lower a module from the annotated ESTree used by the split checker.
Statement identities are the source ordinals Lean derives from the module body. -/

namespace CoreJS.FromESTree

open ESTree (Node)
open CoreJS.OpaqueContext

/-- Existing unclassified throw sites stay concise inside linked lowering.
Only the explicit `LoweringError.caused` branches attach actionable causes. -/
private instance : MonadExceptOf String (Except LoweringError) where
  throw reason := .error (.unclassified reason)
  tryCatch result handler :=
    match result with
    | .ok value => .ok value
    | .error (.unclassified reason) => handler reason
    | .error error@(.caused ..) => .error error

private def liftStringError {α : Type} (result : Except String α) : Except LoweringError α :=
  result.mapError LoweringError.unclassified

/-- The dumper's `lit` key of a literal. Lean-built glue literals have none. -/
private def literalKey (l : ESTree.Literal) : Except String String := do
  let some key := l.key | throw "literal has no lit annotation"
  return key

/-- The identifier a binding pattern consists of. -/
private def patternIdentifier : ESTree.Pattern → Except String ESTree.Identifier
  | .identifier id => pure id
  | _ => throw "expected an identifier"

private def exprType (e : ESTree.Expr) : String :=
  (Node.expr e).type

private def stmtType (s : ESTree.Stmt) : String :=
  (Node.stmt s).type

private def patternType (p : ESTree.Pattern) : String :=
  (Node.ofPattern p).type

/-- Whether `p` holds of a node or of any node below it, in field-name order. -/
private partial def anyNode (p : Node → Bool) (n : Node) : Bool :=
  p n || n.children.any (anyNode p)

/-- The `s16:` literal key and ill-formed cooked template text list a string's code points in hexadecimal. An
isolated surrogate is its own code point. -/
private def illFormedString (codes : String) : Except String JSString := do
  let units ← (codes.splitOn ",").mapM fun hex => do
    let some code := Num.natOf 16 hex.toList | throw s!"invalid code point {hex} in a string literal"
    if code ≤ 0xffff then
      pure [code.toUInt16]
    else if code ≤ 0x10ffff then
      let offset := code - 0x10000
      pure [(0xd800 + offset / 0x400).toUInt16, (0xdc00 + offset % 0x400).toUInt16]
    else
      throw s!"invalid code point {hex} in a string literal"
  return JSString.ofUnits units.flatten

/-- The cooked text of a template segment; `none` for a malformed escape. -/
def cookedText (q : ESTree.TemplateElement) : Except String (Option JSString) :=
  q.cooked.mapM fun (text : String) => if q.cookedWellFormed then pure ↑text else illFormedString text

private def literal (key : String) : Except String Expr := do
  match key with
  | "null" =>
    return .null
  | "b:true" =>
    return .bool true
  | "b:false" =>
    return .bool false
  | _ =>
    if key.startsWith "s16:" then
      return .str (← illFormedString (key.drop 4).toString)
    if key.startsWith "s:" then
      return .str (key.drop 2).toString
    if key.startsWith "bi:" then
      let some n := ((key.drop 3).toString.toNat?) | throw s!"invalid BigInt literal {key}"
      return .prim (.bigint n) []
    if key.startsWith "n:" then
      let s := (key.drop 2).toString
      let n := Num.ofString s
      unless !n.isNaN && Num.toString n == s do
        throw s!"invalid numeric literal {key}"
      return .num n
    throw "unsupported literal"

/-- Read a scope-annotated reference. The linked fragment also accepts local references
inside function bodies. -/
private def reference (imports : List Name) (inFunction : Bool) (id : ESTree.Identifier)
    (profile : HostProfile := .empty) : Except LoweringError Expr := do
  let x ← (ESTreeName.identifier id).mapError LoweringError.unclassified
  match id.binding with
  | some .module =>
    return .var x
  | some .nested =>
    unless inFunction do
      throw s!"unexpected function-local name {x}"
    return .var x
  | some .imported =>
    unless imports.contains x do
      throw s!"unlinked imported name {x}"
    return .var x
  | some .global =>
    -- The standalone profile resolves selected writable bindings from
    -- the realm's ordinary global object. Keep the property read at the point
    -- of use so a saved value and a later global lookup can differ.
    if profile.writableGlobal x then
      return .get (.prim .globalObject []) (.str x)
    if profile.readsBinding x then
      return .prim (.globalRef x) []
    if profile.recordedHostValue x then
      return .host
        (if x == "Math" then IntrinsicName.math
         else if x == "Reflect" then IntrinsicName.reflect
         else x)
    -- A successful typeof guard does not establish what a direct lookup would do.
    if profile.opaqueBinding x then
      return .prim (.opaqueAmbientRef x) []
    match x with
    | "undefined" =>
      return .undef
    | "Infinity" =>
      return .num Num.inf
    | "NaN" =>
      return .num Num.nan
    | _ =>
      if profile.undeclaredGlobal x then
        return .var x
      .error (.caused (.unsupportedGlobal x) s!"unsupported global {x}")
  | none =>
    throw s!"identifier {x} has no scope annotation"

private def unary (op : ESTree.UnaryOperator) (argument : ESTree.Expr) (lower : Unit → Except String Expr) :
    Except String Expr := do
  match op with
  | .not =>
    return .unary .not (← lower ())
  | .minus =>
    let .literal l := argument | throw "expected a numeric literal after unary minus"
    let .num n ← literal (← literalKey l) | throw "expected a numeric literal after unary minus"
    return .unary .neg (.num n)
  | _ =>
    throw s!"unsupported unary operator {op.toString}"

private def exprWithImports (imports : List Name) : ESTree.Expr → Except String Expr
  | .literal l => do literal (← literalKey l)
  | .identifier id => (reference imports false id).mapError LoweringError.reason
  | .unary op argument => unary op argument fun _ => exprWithImports imports argument
  | e => throw s!"unsupported expression {exprType e}"

def expr :=
  exprWithImports []

def moduleBinding (id : ESTree.Identifier) : Except String Name := do
  let x ← ESTreeName.identifier id
  unless id.binding == some .module do
    throw "expected a module binding"
  return x

/-- `named id x`: the name a function or class initializing the binding `id`, spelled `x`, gets. -/
private def declaratorWith (binder : ESTree.Identifier → Except String Name)
    (named : ESTree.Identifier → Name → DisplayName)
    (initializer : DisplayName → ESTree.Expr → Except String Expr) (kind : ESTree.VariableKind)
    (d : ESTree.VariableDeclarator) : Except String (Name × Stmt) := do
  let id ← patternIdentifier d.id
  let x ← binder id
  match kind, d.init with
  | .var, none =>
    return (x, .varDecl x)
  | .let_, none =>
    return (x, .decl .let_ x .undef)
  | .var, some e =>
    return (x, .decl .var x (← initializer (named id x) e))
  | .let_, some e =>
    return (x, .decl .let_ x (← initializer (named id x) e))
  | .const, none =>
    throw "const declaration needs an initializer"
  | .const, some e =>
    return (x, .decl .const x (← initializer (named id x) e))
  | kind, _ =>
    throw s!"unsupported declaration {kind.toString}"

private def parseDeclKind : ESTree.VariableKind → Except String DeclKind
  | .var => pure .var
  | .let_ => pure .let_
  | .const => pure .const
  | kind => throw s!"unsupported declaration {kind.toString}"

private def declarationWith (binder : ESTree.Identifier → Except String Name)
    (named : ESTree.Identifier → Name → DisplayName)
    (initializer : DisplayName → ESTree.Expr → Except String Expr) (d : ESTree.VariableDeclaration) :
    Except String (Name × Stmt) := do
  let #[v] := d.declarations | throw "expected a single declarator"
  declaratorWith binder named initializer d.kind v

/-- Decode an emitted declaration. Retained references to module bindings keep their source
annotation and resolve by name in the emitted module's scope. -/
def declaration (imports : List Name) (d : ESTree.VariableDeclaration) : Except String (Name × Stmt) :=
  declarationWith moduleBinding (fun _ x => .fixed x) (fun _ => exprWithImports imports) d

private def statementWith (lower : ESTree.Expr → Except String Expr)
    (decl : ESTree.VariableDeclaration → Except String (Name × Stmt)) (inFunction : Bool) (s : ESTree.Stmt) :
    Except String Stmt := do
  match s with
  | .declaration (.variable d) =>
    return (← decl d).2
  | .expression e _ =>
    return .expr (← lower e)
  | .throw e =>
    return .throw (← lower e)
  | .return_ argument =>
    unless inFunction do
      throw "unexpected module-level return"
    let value ←
      match argument with
      | none => pure .undef
      | some e => lower e
    return .ret value
  | s =>
    throw s!"unsupported statement {stmtType s}"

private def localBinding (id : ESTree.Identifier) : Except String Name := do
  let name ← ESTreeName.identifier id
  unless id.binding == some .nested do
    throw "expected a function-local binding"
  return name

/-- Flat object-pattern bindings in property evaluation order. Even an empty pattern
checks coercibility, so it cannot be lowered to an empty sequence of property reads. -/
private def linkedObjectPattern (props : Array ESTree.PatternProperty) (binding : ESTree.Pattern → Except String α) :
    Except String (List (Name × α)) := do
  if props.isEmpty then
    throw "unsupported empty object pattern"
  props.toList.mapM fun
    | .property key value _ => do
      let key ←
        match key with
        | .identifier id => ESTreeName.identifier id
        | .literal l => ESTreeName.stringLiteral l
        | _ => throw "expected a static object pattern property"
      return (key, ← binding value)
    | .rest _ => throw "expected a static object pattern property"

private def linkedPatternIdentifier (binder : ESTree.Identifier → Except String Name) :
    ESTree.Pattern → Except String Name
  | .identifier id => binder id
  | _ => throw "expected an identifier in binding pattern"

private def splitBindingDefault : ESTree.Pattern → ESTree.Pattern × Option ESTree.Expr
  | .assign left right => (left, some right)
  | p => (p, none)

private def linkedParameterBinding (p : ESTree.Pattern) : Except String (Name × Option ESTree.Expr) := do
  let (target, fallback) := splitBindingDefault p
  return (← linkedPatternIdentifier localBinding target, fallback)

private def objectRestPattern (props : Array ESTree.PatternProperty) : Bool :=
  props.back? matches some (.rest _)

/-- A trailing rest binding with static exclusions. Selected properties may have defaults. -/
private def linkedObjectRestParameter (props : Array ESTree.PatternProperty) :
    Except String (List (Name × Name × Option ESTree.Expr) × Name) := do
  let some (.rest tail) := props.back? | throw "expected an object rest parameter"
  let rest ← patternIdentifier tail >>= localBinding
  let selected := props.pop
  let fields ← if selected.isEmpty then pure [] else linkedObjectPattern selected linkedParameterBinding
  return (fields, rest)

/-- Parameter bindings with their default expressions, for checks that precede lowering. -/
private def objectParameterBindings (props : Array ESTree.PatternProperty) :
    Except String (List (Name × Option ESTree.Expr)) := do
  if objectRestPattern props then
    let (fields, rest) ← linkedObjectRestParameter props
    return fields.map (·.2) ++ [(rest, none)]
  return (← linkedObjectPattern props linkedParameterBinding).map (·.2)

/-- Flat array parameters use the array binding evaluator, including for elisions. -/
private def flatArrayParameterPattern (elements : Array (Option ESTree.Pattern)) :
    Except String BindingPattern := do
  let items ←
    elements.toList.mapM fun
      | none => pure none
      | some elem => do return some (.name (← linkedPatternIdentifier localBinding elem))
  return .array items none

private def hasObjectParameterDefault : ESTree.Pattern → Bool
  | .object props => props.any fun | .property _ (.assign ..) _ => true | _ => false
  | _ => false

/-- A default reads a saved value. An undefined value triggers the initializer. -/
private def withBindingDefault (name : Name) (fallback : Option Expr) : Expr :=
  match fallback with
  | none => .var name
  | some init => .cond (.binary .strictEq (.var name) .undef) init (.var name)

/-- A numeric property name uses the string form of the parsed Number, independent of its source spelling. -/
private def staticPropertyName : ESTree.PropertyKey → Except String Name
  | .identifier id => ESTreeName.identifier id
  | .literal l => do
    if let some annotation := l.key then
      if annotation.startsWith "n:" then
        let name ←
          match l.value with
          | some (.number value) =>
            pure (Num.toString (Num.ofString (toString value)))
          -- The frontend transports an overflowing numeric literal as a JSON string.
          | some (.string "Infinity") =>
            pure "Infinity"
          | _ =>
            throw "expected a numeric property key"
        unless annotation == "n:" ++ name do
          throw "numeric property key differs from its annotation"
        return name
    ESTreeName.stringLiteral l
  | .privateName _ | .computed _ => throw "expected an identifier"

/-- Whether `n` contains a `super` that belongs to a method around `n`. -/
private partial def readsEnclosingSuper (n : Node) : Bool :=
  match n with
  | .expr .super => true
  | .expr (.function_ _) | .stmt (.declaration (.function_ _)) => false
  | _ => n.children.any readsEnclosingSuper

def isAnonymousDefinition : Option ESTree.Expr → Bool
  | some (.arrow _) => true
  | some (.function_ f) => f.id.isNone
  | some (.class_ c) => c.id.isNone
  | _ => false

/-- A method, getter or setter value. -/
private def methodFunction : ESTree.Expr → Except LoweringError ESTree.Function
  | .function_ f => pure f
  | e => throw s!"expected a method function, found {exprType e}"

/-- Evaluate object elements in source order. Only a colon-form __proto__ initializer
sets the prototype. Shorthand properties and methods with that name define own properties. -/
private def linkedObject (lower : DisplayName → ESTree.Expr → Except LoweringError Expr)
    (method : DisplayName → ESTree.Function → Except LoweringError Func) (members : Array ESTree.ObjectMember) :
    Except LoweringError Expr := do
  let mut props := #[]
  for m in members do
    match m with
    | .spread argument =>
      props := props.push (.spread (← lower (.fixed "") argument))
    | .property p =>
      let value := p.value
      if let .computed k := p.key then
        let key ← lower (.fixed "") k
        match p.kind with
        | .get =>
          props := props.push (.getter key (← method (.fixed "") (← methodFunction value)))
          continue
        | .set =>
          props := props.push (.setter key (← method (.fixed "") (← methodFunction value)))
          continue
        | .init => pure ()
        if p.method then
          props := props.push (.method key (← method (.fixed "") (← methodFunction value)))
          continue
        if isAnonymousDefinition (some value) then
          -- `SetFunctionName` needs the evaluated key, which a method definition also uses. It differs only in
          -- its home object, which `super` in an arrow would read. A class gets its name before its static
          -- elements run, so it has no such form.
          if readsEnclosingSuper (.ofExpr value) then
            throw "unsupported arrow with `super` named by a computed key"
          let .func f ← lower (.fixed "") value | throw "unsupported class named by a computed key"
          props := props.push (.method key f)
          continue
        props := props.push (.init key (← lower (.fixed "") value))
        continue
      let key ← liftStringError (staticPropertyName p.key)
      let keyExpr := Expr.str key
      let prop ←
        match p.kind with
        | .get =>
          pure (.getter keyExpr (← method (.fixed ("get " ++ key)) (← methodFunction value)))
        | .set =>
          pure (.setter keyExpr (← method (.fixed ("set " ++ key)) (← methodFunction value)))
        | .init =>
          if p.method then
            pure (.method keyExpr (← method (.fixed key) (← methodFunction value)))
          else if key == "__proto__" && !p.shorthand then
            pure (.proto (← lower (.fixed "") value))
          else
            pure (.init keyExpr (← lower (.fixed key) value))
      props := props.push prop
  return .obj props.toList

/-- In an untagged template each substitution is converted before the next
expression runs. Raw escape spellings are observable only in a tagged template. -/
private def linkedTemplate (lower : ESTree.Expr → Except LoweringError Expr) (t : ESTree.TemplateLiteral) :
    Except LoweringError Expr := do
  let first :: rest := t.quasis.toList | throw "expected an initial template element"
  unless rest.length == t.expressions.size do
    throw "template element count does not match substitutions"
  let cooked := fun (q : ESTree.TemplateElement) => do
    let some text ← liftStringError (cookedText q) | throw "template element has no cooked text"
    return Expr.str text
  let mut result ← cooked first
  for (expression, quasi) in t.expressions.toList.zip rest do
    let value := Expr.unary .toString (← lower expression)
    result := .binary .add result value
    result := .binary .add result (← cooked quasi)
  return result

/-- The member name of `o.name`; a private name is not one. -/
private def memberName : ESTree.MemberProperty → Except String Name
  | .identifier id => ESTreeName.identifier id
  | _ => throw "expected an identifier"

private def ambientSymbolMember? : ESTree.Expr → Option Name
  | .member { object := .identifier receiver, property := .identifier prop, optional := false } => do
    guard (receiver.binding == some .global && (ESTreeName.identifier receiver).toOption == some "Symbol")
    (ESTreeName.identifier prop).toOption
  | _ => none

/-- Source identifiers cannot name these cells. A new evaluation of the class
allocates a separate table for every declared private name. -/
private def privateTable (name : String) :=
  ":private:" ++ name

private def privateMethodValue (name : String) :=
  ":private-method:" ++ name

/-- The one function of an instance private method or accessor half per class
evaluation. Brand installation runs as the first instance field, whose home
object is the prototype, so the function made there resolves `super` like a
public method. The first construction makes it; later ones reuse it. Until
then no code can reach it. -/
private def privateMethodOnce (binding : Name) (f : Func) : Expr :=
  .assignLogical (.var binding) .nullish (.func f)

/-- A static private element is installed on the class by a static block in its
place: ECMA-262 adds static private methods and accessors before any static
field or block runs, and defines static fields in source order. The block, like
a field initializer, runs with the class as `this` and home object. -/
private def privateStaticBlock (install : Expr) : ClassMember :=
  .staticBlock (.mk (.fixed "") .arrow false [] [.expr install])

/-- The arithmetic operator of a compound assignment. -/
private def compoundOperator? : ESTree.AssignmentOperator → Option BinOp
  | .binary .add => some .add
  | .binary .sub => some .sub
  | .binary .mul => some .mul
  | .binary .div => some .div
  | .binary .mod => some .mod
  | .binary .bitAnd => some .bitAnd
  | .binary .bitOr => some .bitOr
  | .binary .bitXor => some .bitXor
  | .binary .shl => some .shl
  | .binary .shr => some .shr
  | .binary .ushr => some .ushr
  | .binary .exp => some .exp
  | _ => none

/-- Private names below a node, in field-name order. -/
private partial def privateNamesIn (n : Node) : List String :=
  match n with
  | .privateName name => [name]
  | n => n.children.toList.flatMap privateNamesIn

/-- Where the linked lowering is. -/
private structure Lowering where
  profile : HostProfile
  imports : List Name
  /-- The least source unit that declares each module-scope binding (`DisplayKey`). A function or class named after
  a binding missing here gets a fixed name. -/
  declaring : Std.HashMap Name Nat
  /-- The private names the enclosing class bodies declare. Their members reach them through per-class tables. -/
  privates : List String := []
  /-- `new.target` here is that of the enclosing ordinary function, read from its cell: inside its parameters and
  body, through arrows, and not inside a nested function or class. -/
  newTarget : Bool := false
  /-- The statements of a derived constructor before its superclass call. -/
  beforeSuper : Bool := false
  /-- The path of the module a unit stays in when its `import()` requests and `import.meta.url` reads lower
  concretely: each literal request that resolves from it, and each non-optional `import.meta.url` read. -/
  location : Option ModuleInput.Location := none
  /-- The uses of `import.meta` and `import()` that the host makes the same in every module, as
  `ModuleLocation.sealedMeta` keeps them for this module. The read in `import.meta.<key>` lowers to
  `HostRef.importMeta key`, and `import()` of a host module to a call of an unknown host function. -/
  shared : List SharedMeta := []
  /-- `this` is the derived constructor's receiver cell: inside an arrow written before the superclass call.
  Directly in the statements before it, `beforeSuper` says so. -/
  derivedThis : Bool := false
  /-- Directly in an async function body, where an `await` expression lowers to `Prim.awaitValue`. -/
  awaits : Bool := false

/-- The name a function or class gets from binding `id`, spelled `x`: binding-derived for a module-scope binding. -/
private def Lowering.bindingName (cx : Lowering) (id : ESTree.Identifier) (x : Name) : DisplayName :=
  if id.binding == some .module then
    match cx.declaring[x]? with
    | some unit => .binding ⟨unit, x⟩
    | none => .fixed x
  else .fixed x

/-- The context of an ordinary function's parameters and body, once its `new.target` is prepared. -/
private def Lowering.ordinaryFunction (cx : Lowering) (newTarget : Bool) : Lowering :=
  { cx with newTarget, beforeSuper := false, derivedThis := false, awaits := false }

/-- An arrow keeps its surroundings' `new.target`, and sees the derived receiver before a superclass call. -/
private def Lowering.arrow (cx : Lowering) : Lowering :=
  { cx with derivedThis := cx.derivedThis || cx.beforeSuper, awaits := false }

/-- A class body has its own `new.target` for keys, fields and static blocks. -/
private def Lowering.classBody (cx : Lowering) : Lowering :=
  { cx with newTarget := false, beforeSuper := false, derivedThis := false, awaits := false }

/-- A member access through an instance private name of an enclosing class. -/
private def privateMember? (privates : List String) : ESTree.Expr → Option String
  | .member { property := .privateName name, optional := false, .. } =>
    if privates.contains name then some name else none
  | _ => none

private def isSuperMember : ESTree.Expr → Bool
  | .member { object := .super, .. } => true
  | _ => false

private def memberKey (privates : List String) (lower : ESTree.Expr → Except LoweringError Expr)
    (m : ESTree.MemberExpression) : Except LoweringError Expr := do
  match m.property with
  | .privateName name =>
    throw (if privates.contains name then "expected an identifier" else "unsupported private member access")
  | .computed e => lower e
  | .identifier id => Expr.str <$> liftStringError (ESTreeName.identifier id)

/-- Decode a property access, retaining the receiver and the unevaluated key for
the interpreter's property read, call, or write. -/
private def linkedMember (privates : List String) (lower : ESTree.Expr → Except LoweringError Expr)
    (m : ESTree.MemberExpression) : Except LoweringError (Expr × Expr) := do
  if m.optional then
    throw "unsupported optional member access"
  if m.object matches .super then
    throw "unsupported super member access"
  let base ← (lower m.object).mapError fun error =>
    match ambientSymbolMember? (.member m) with
    | some member => .unclassified s!"unsupported ambient member Symbol.{member}"
    | none => error
  return (base, ← memberKey privates lower m)

private structure LinkedExprScope where
  inFunction : Bool
  allowClassLocals : Bool

private def linkedIdentifierTarget (cx : Lowering) (scope : LinkedExprScope) (id : ESTree.Identifier) :
    Except LoweringError Target := do
  let ref ← reference cx.imports (scope.inFunction || scope.allowClassLocals) id cx.profile
  if let .get (.prim .globalObject []) key := ref then
    return .member (.prim .globalObject []) key
  let .var name := ref | throw "expected a binding in linked assignment"
  -- Glue imports keep the original module reference annotation. Local references shadow imports.
  if id.binding != some .nested && cx.imports.contains name then
    return .frozen name
  return .var name

private def linkedMemberTarget (cx : Lowering) (lower : ESTree.Expr → Except LoweringError Expr)
    (m : ESTree.MemberExpression) : Except LoweringError Target := do
  if m.object matches .super then
    return .superMember (← memberKey cx.privates lower m)
  let (base, key) ← linkedMember cx.privates lower m
  return .member base key

/-- An assignment target or a for-of target. -/
private def linkedTarget (cx : Lowering) (scope : LinkedExprScope) (lower : ESTree.Expr → Except LoweringError Expr) :
    ESTree.Pattern → Except LoweringError Target
  | .identifier id => linkedIdentifierTarget cx scope id
  | .member m => linkedMemberTarget cx lower m
  | p => throw s!"unsupported linked assignment target {patternType p}"

/-- `[t₀, , t₂] = rhs`, with `none` for a hole
([ArrayAssignmentPattern](https://tc39.es/ecma262/#sec-runtime-semantics-destructuringassignmentevaluation)).
Array bindings step the iterator before a target is known. An assignment evaluates each target's reference
before the step that gives its value, so this writes out the iterator protocol. The step is the right-hand
side of an ordinary assignment. A throw from a target or its write closes the iterator; a throw from the
iterator does not. -/
private def arrayPatternAssignment (targets : List (Option Target)) (rhs : Expr) : Expr :=
  let source := ":array-assignment-source"
  let iterator := ":array-assignment-iterator"
  let next := ":array-assignment-next"
  let done := ":array-assignment-done"
  let step := ":array-assignment-step"
  let takesValue := ":array-assignment-takes-value"
  let result := ":array-assignment-result"
  let value := ":array-assignment-value"
  let close := ":array-assignment-return"
  let error := ":array-assignment-error"
  let arrow (params : List Name) (body : List Stmt) := Expr.func (.mk (.fixed "") .arrow false params body)
  let nothing := Stmt.block []
  let setDone (b : Bool) := Stmt.expr (.assign (.var done) (.bool b))
  let onIterator (method : Name) := Expr.prim .callWithReceiver [.var method, .var iterator]
  let closing (use : Expr → Expr) := Stmt.ite (.var done) nothing <| .block [
    .decl .const close (.get (.var iterator) (.str "return")),
    .ite (.logical .or (.binary .strictEq (.var close) .undef) (.binary .strictEq (.var close) .null)) nothing
      (.expr (use (onIterator close)))]
  let stepBody := [
    .ite (.var done) (.ret .undef) nothing,
    -- The iterator counts as finished while it runs, and stays finished if it throws.
    setDone true,
    .decl .const result (.prim .iteratorObject [onIterator next]),
    .ite (.get (.var result) (.str "done")) (.ret .undef) nothing,
    .decl .const value (.cond (.var takesValue) (.get (.var result) (.str "value")) .undef),
    setDone false,
    .ret (.var value)]
  let elements := targets.map fun
    | some target => Stmt.expr (.assign target (.call (.var step) [.bool true]))
    | none => .expr (.call (.var step) [.bool false])
  .call (arrow [source] [
    .decl .const iterator (.prim .iteratorObject [.callMethod (.var source) (.prim .iteratorSymbol []) []]),
    .decl .const next (.get (.var iterator) (.str "next")),
    .decl .let_ done (.bool false),
    .decl .const step (arrow [takesValue] stepBody),
    .tryCatch (.block elements) (some error)
      (.block [.tryCatch (closing id) none nothing, .throw (.var error)]),
    closing fun closed => .prim .iteratorObject [closed],
    .ret (.var source)]) [rhs]

/-- The operand of `++` or `--`. -/
private def linkedUpdateTarget (cx : Lowering) (scope : LinkedExprScope)
    (lower : ESTree.Expr → Except LoweringError Expr) : ESTree.Expr → Except LoweringError Target
  | .identifier id => linkedIdentifierTarget cx scope id
  | .member m => linkedMemberTarget cx lower m
  | e => throw s!"unsupported linked assignment target {exprType e}"

private def pairSequences : List Expr → List Expr
  | a :: b :: rest => .seq a b :: pairSequences rest
  | rest => rest

/-- Successive pairing keeps ESTree's left-to-right order and final value.
A flat operand list then needs logarithmic expression depth in CoreJS. -/
private partial def sequenceTree (head : Expr) : List Expr → Expr
  | [] => head
  | next :: tail => sequenceTree (.seq head next) (pairSequences tail)

/-- A final abrupt statement prevents fallthrough. A break inside an inner
loop or switch is consumed there, so inspecting its subtree would be unsound. -/
private partial def endsSwitchCase : ESTree.Stmt → Bool
  | .block body => body.back?.any endsSwitchCase
  | .if_ _ consequent alternate => endsSwitchCase consequent && alternate.any endsSwitchCase
  | .break_ _ | .continue_ _ | .return_ _ | .throw _ => true
  | _ => false

private def isSuperCall : ESTree.Expr → Bool
  | .call .super .. => true
  | _ => false

/-- Find a direct super call among the top-level comma operands. Earlier operands
execute before construction, and the residual sees the initialized receiver and fields. -/
private def directSuper? (stmt : ESTree.Stmt) :
    Option (List ESTree.Stmt × Array ESTree.Element × Option ESTree.Stmt) := do
  let (expr, rebuild) : ESTree.Expr × (ESTree.Expr → ESTree.Stmt) ←
    match stmt with
    | .expression e directive => some (e, (.expression · directive))
    | .if_ test consequent alternate => some (test, (.if_ · consequent alternate))
    | .return_ (some e) => some (e, (.return_ <| some ·))
    | .throw e => some (e, .throw)
    | _ => none
  let operands :=
    match expr with
    | .sequence expressions => expressions.toList
    | e => [e]
  let (earlier, remaining) := operands.span (!isSuperCall ·)
  let .call _ args _ :: rest := remaining | none
  let prior := earlier.map (ESTree.Stmt.expression · none)
  if stmt matches .expression .. then
    if rest.isEmpty then
      return (prior, args, none)
  let residual :=
    match rest with
    | [] => ESTree.Expr.this_
    | [e] => e
    | _ => .sequence rest.toArray
  return (prior, args, some (rebuild residual))

/-- The superclass call of a constructor's statement list: one direct call, or an if/else whose arms each hold one.
`before` and `after` are the statements around it in its list. -/
private inductive SuperTree where
  | call (before : List ESTree.Stmt) (args : Array ESTree.Element) (after : List ESTree.Stmt)
  | branch (before : List ESTree.Stmt) (test : ESTree.Expr) (yes no : SuperTree) (after : List ESTree.Stmt)
  deriving Inhabited

private partial def superTree? : List ESTree.Stmt → Option SuperTree
  | [] => none
  | stmt :: after =>
    if let some (before, args, residual) := directSuper? stmt then
      some (.call before args (residual.toList ++ after))
    else
      let arm : ESTree.Stmt → Option SuperTree
        | .block body => superTree? body.toList
        | single => superTree? [single]
      let here := do
        let .if_ test consequent (some alternate) := stmt | none
        return SuperTree.branch [] test (← arm consequent) (← arm alternate) after
      here <|> (superTree? after).map fun
        | .call before args after => .call (stmt :: before) args after
        | .branch before test yes no after => .branch (stmt :: before) test yes no after

private def ordinarySourceSite (f : ESTree.Function) (kind : FuncKind) : Option (Nat × Nat) := do
  guard (kind == .normal)
  let site ← f.site
  guard site.ranged
  return (site.unit, site.part)

/-- LinkedInput numbers each callable by its original unit and lexical site and checks emitted syntax.
The scope resolver supplies references to cells outside the retained callable. `newTarget` and `derived` say
what `new.target` and `this` read in the function, as in `deferredBody?`. -/
private def deferredFunction (privates : List String) (location : Option ModuleInput.Location) (shared : List SharedMeta)
    (newTarget derived : Bool)
    (f : ESTree.Function)
    (kind : FuncKind) (name : DisplayName) (self : Bool) (arity : Nat) (reason : String)
    (checkPrivateNames := true) (scripted := false) (suspends := false) : Except LoweringError Func := do
  -- Linked lowering retains the entire parsed method and its lexical arrows. The
  -- closure keeps its home object, and invocation with a refusal always stops replay.
  let refusal (why : String) :=
    if kind.isAsync || kind == .asyncGenerator then
      -- The outer function can retain this refusal. Its syntax must still match
      -- across relocated modules, so use the linker's stable callable identity.
      let location :=
        match f.site with
        | some site => s!" at unit {site.unit}, callable {site.part}"
        | none => ""
      let label := if kind == .asyncGenerator then "async generator" else "async function"
      s!"cannot retain {label} definition{location}: {why}"
    else reason
  let node := Node.expr (.function_ f)
  if let some context := deferredBody? node privates location shared newTarget derived checkPrivateNames then
    let refusalReason := refusal s!"syntax requires lexical or module context ({context})"
    match context with
    | .importExpression => .error (.caused .unsupportedLinkedExpressionImport refusalReason)
    | .metaProperty => .error (.caused .unsupportedLinkedExpressionMeta refusalReason)
    | .other _ => throw refusalReason
  let some captures := f.opaqueCaptures | throw (refusal "missing capture list")
  let some site := f.site | throw (refusal "missing source unit")
  let privateCells := ((privateNamesIn node).filter privates.contains).eraseDups.map privateTable
  return .opaque name kind self arity site.unit site.part (captures.toList ++ privateCells)
      (if scripted then .world else if suspends then .suspended else .refused reason)

/-- Each closure reads the selected arm's actual cells. Creating it does not
evaluate its argument. A spread still attempts iteration at the original argument position. -/
private def delayedSuperArguments (arm : String) (args : List Expr) :
    List Name × List Stmt × List Expr :=
  let wrapped :=
    args.zipIdx.map fun (arg, i) =>
      let slot := s!":super-argument{arm}:{i}"
      let (spread, operand) := arg.argument
      let thunk := Expr.func (.mk (.fixed "") .arrow false [] [.ret operand])
      let call := Expr.call (.var slot) []
      (slot, Stmt.expr (.assign (.var slot) thunk), if spread then Expr.spreadArg call else call)
  (wrapped.map (·.1), wrapped.map (·.2.1), wrapped.map (·.2.2))

private inductive LinkedScope where
  | module
  | moduleBlock
  | function
  deriving BEq

private def LinkedScope.varBinder (scope : LinkedScope) (kind : ESTree.VariableKind) :
    ESTree.Identifier → Except String Name :=
  if scope == .function || kind != .var then localBinding else moduleBinding

private def linkedArgument (lower : ESTree.Expr → Except LoweringError Expr) :
    Option ESTree.Element → Except LoweringError Expr
  | none => throw "unsupported array hole"
  | some (.spread argument) => do return .spreadArg (← lower argument)
  | some (.expr e) => lower e

/-- Build the chain spine from left to right. Keep the ordinary prefix intact so
the linked lowering still applies its host rules to calls such as Object.create. -/
private structure LinkedChain where
  base : Expr
  reversed : List (ChainStep Expr) := []
  superReceiver : Bool := false

private def LinkedChain.step (c : LinkedChain) (guarded : Bool) (step : ChainStep Expr) : LinkedChain :=
  { c with reversed := step :: (if guarded then .guard :: c.reversed else c.reversed) }

private partial def collectChain (privates : List String) (lower : ESTree.Expr → Except LoweringError Expr) :
    ESTree.Expr → Except LoweringError (Option LinkedChain)
  | .chain inner => do
    let some c ← collectChain privates lower inner | throw "expected a guarded chain"
    return some { c with reversed := .boundary :: c.reversed }
  | .member m => do
    let prior ← collectChain privates lower m.object
    if prior.isNone && !m.optional then return none
    let c ← match prior with
      | some c => pure c
      | none => do pure { base := ← lower m.object }
    return some (c.step m.optional (.get (← memberKey privates lower m)))
  | .call callee arguments optional => do
    let prior ← collectChain privates lower callee
    if prior.isNone && !optional then return none
    let c ← match prior, callee with
      | some c, _ => pure c
      | none, .member m => do
        if isSuperMember callee then
          pure { base := ← lower callee, superReceiver := true }
        else
          let (base, key) ← linkedMember privates lower m
          pure { base, reversed := [.get key] }
      | none, _ => do pure { base := ← lower callee }
    let args ← arguments.toList.mapM (linkedArgument lower ∘ some)
    return some (c.step optional (.call args))
  | _ => pure none

private def linkedChain (privates : List String) (lower : ESTree.Expr → Except LoweringError Expr)
    (inner : ESTree.Expr) (after : List (ChainStep Expr) := []) : Except LoweringError Expr := do
  let some c ← collectChain privates lower inner | throw "expected a guarded chain"
  return .chain c.base (c.reversed.reverseAux after) c.superReceiver

/-- Primitive constant operands cannot observe the array's not-yet-exposed allocation. -/
private def sparseConstant : Option ESTree.Element → Bool
  | none => true
  | some (.expr (.literal l)) => (l.key.bind fun key => (literal key).toOption).isSome
  | some (.expr (.identifier id)) =>
    id.binding == some .global && ["undefined", "NaN", "Infinity"].contains id.name
  | some (.expr (.unary .minus (.literal l))) => l.key.any (·.startsWith "n:")
  | _ => false

/-- A structural opaque unit cannot replace the linked lowering's refusal for
an effectful sparse array. Keep this predicate next to `sparseConstant` so
both paths use the same definition of a safely lowerable sparse literal. -/
def containsUnsupportedSparseArrayHole (n : Node) : Bool :=
  anyNode (fun
    | .expr (.array elements) => elements.any Option.isNone && !elements.all sparseConstant
    | _ => false) n

-- Labels are lexical control targets, not bindings. Reset the target stack
-- at every function boundary, including functions nested inside expressions.
private partial def labelIsLoop : ESTree.Stmt → Bool
  | .labeled _ body => labelIsLoop body
  | .while_ .. | .doWhile .. | .for_ .. | .forOf .. => true
  | _ => false

private partial def validateLabelTargets (targets : List (Name × Bool)) (n : Node) : Except String Unit := do
  match n with
  | .stmt (.labeled label body) =>
    let name ← ESTreeName.identifier label
    if targets.any (fun target => target.1 == name) then throw "duplicate active label"
    validateLabelTargets ((name, labelIsLoop body) :: targets) (.stmt body)
  | .stmt (.break_ target) | .stmt (.continue_ target) =>
    if let some target := target then
      let name ← ESTreeName.identifier target
      let some isLoop := targets.lookup name | throw "unbound control label"
      if n matches .stmt (.continue_ _) && !isLoop then throw "continue target is not a supported loop"
  | _ =>
    let nested := isFunctionNode n
    for child in n.children do
      validateLabelTargets (if nested then [] else targets) child

private partial def attachLabelContinue (label : Name) : Stmt → Except String Stmt
  | .loop init test update body post => pure (.loop init test update (.labelContinue label body) post)
  | .forOf kind pattern source body => pure (.forOf kind pattern source (.labelContinue label body))
  | .labelScope inner body => .labelScope inner <$> attachLabelContinue label body
  | _ => throw "labeled loop lowering requires a supported loop"

/-- An `await` statement at the top level of an async function body, with its target and operand:
`await e;` (`inl none`), `x = await e;` (`inl x`), or a single-declarator `var`, `let` or `const x = await e;`. -/
private def awaitStatement? :
    ESTree.Stmt → Option ((Option ESTree.Identifier ⊕ (ESTree.VariableKind × ESTree.Identifier)) × ESTree.Expr)
  | .expression (.await operand) _ => some (.inl none, operand)
  | .expression (.assign .assign (.identifier x) (.await operand)) _ => some (.inl (some x), operand)
  | .declaration (.variable d) =>
    match d.kind, d.declarations.toList with
    | .var, [⟨_, .identifier x, some (.await operand)⟩]
    | .let_, [⟨_, .identifier x, some (.await operand)⟩]
    | .const, [⟨_, .identifier x, some (.await operand)⟩] => some (.inr (d.kind, x), operand)
    | _, _ => none
  | _ => none

/-- Named defaults initialize lexical parameter cells in order from the raw argument slots.
Ordinary functions then enter a body block; derived constructors run their prefix before super. -/
private inductive LinkedFunctionParts where
  | complete (fn : Func)
  | objectBindings (slots : List Name) (initializers body : List Stmt)
  | defaults (slots : List Name) (arity : Nat) (initializers body : List Stmt)

mutual
private partial def linkedExprScoped (cx : Lowering) (scope : LinkedExprScope) (nameHint : DisplayName)
    (e : ESTree.Expr) : Except LoweringError Expr := do
  let profile := cx.profile
  let imports := cx.imports
  match e with
  | .literal l =>
    let key ← liftStringError (literalKey l)
    if let some rx := l.regex then
      unless key == "r:" ++ rx.pattern ++ "/" ++ rx.flags do
        throw "regexp literal differs from its annotation"
      return .regexp ⟨rx.pattern, rx.flags⟩
    if key.startsWith "s:" then
      return .str (← liftStringError (ESTreeName.stringLiteral l))
    liftStringError (literal key)
  | .identifier id =>
    reference imports (scope.inFunction || scope.allowClassLocals) id profile
  | .this_ =>
    return if cx.derivedThis || cx.beforeSuper then .var derivedReceiverName else .this
  | .member m =>
    if let some key := ModuleInput.absentImportMetaKey? cx.shared e then
      -- The same host read in every module (`HostRef.importMeta`); a promise fixes its result.
      return .prim (.importMeta key) []
    if let some location := cx.location then
      if ModuleInput.isImportMetaUrl e then
        -- The module's URL, uninspectable: only the deployment knows its base.
        return .host s!"import.meta.url {location.path}"
    if let some sym := (ambientSymbolMember? e).bind WellKnownSymbol.ofMember? then
      if profile.observesSymbolMembers then
        return .prim (.wellKnownSymbol sym) []
      -- Otherwise a profile that reads the `Symbol` binding reads the member from it (`symbolMember`).
      if scope.inFunction && !profile.readsBinding "Symbol" then
        return .prim (.opaqueAmbientMemberRef "Symbol" sym.member) []
    let lower := linkedExprScoped cx scope (.fixed "")
    if let some name := privateMember? cx.privates e then
      return .prim (.privateSlot .get) [.var (privateTable name), ← lower m.object]
    if isSuperMember e then
      return .getSuper (← memberKey cx.privates lower m)
    let (base, key) ← linkedMember cx.privates lower m
    return .get base key
  | .chain chained =>
    linkedChain cx.privates (linkedExprScoped cx scope (.fixed "")) chained
  | .assign op left rhs =>
    let lower := linkedExprScoped cx scope (.fixed "")
    if op == .assign then
      if let .object props := left then
        let fields ← liftStringError <| linkedObjectPattern props fun pattern =>
          (linkedTarget cx scope lower pattern).mapError fun _ => "unsupported object assignment target"
        -- The wrapper evaluates the RHS once and returns it. Keep each property
        -- read on the assignment's RHS: target references run before the getter,
        -- and a failed read or write stops the remaining properties.
        let source := ":object-assignment-source"
        let mut body := []
        for (key, target) in fields do
          body := body ++ [.expr (.assign target (.get (.var source) (.str key)))]
        body := body ++ [.ret (.var source)]
        return .call (.func (.mk (.fixed "") .arrow false [source] body)) [← lower rhs]
      if let .array elements := left then
        let targets ← elements.toList.mapM fun element => element.mapM fun pattern =>
          (linkedTarget cx scope lower pattern).mapError fun _ => LoweringError.unclassified "unsupported array assignment target"
        return arrayPatternAssignment targets (← lower rhs)
    if let .member leftMember := left then
      if let some name := privateMember? cx.privates (.member leftMember) then
        let receiver ← lower leftMember.object
        let rhs ← lower rhs
        if op == .assign then
          return .prim (.privateSlot .set) [.var (privateTable name), receiver, rhs]
        -- Evaluate the receiver once, read the element (brand check first), then
        -- the right-hand side, and write through the same receiver. A logical
        -- assignment writes only when it does not short-circuit.
        let bound := ":private-receiver"
        let old := ":private-assign"
        let access := [Expr.var (privateTable name), .var bound]
        let get := Expr.prim (.privateSlot .get) access
        let set (value : Expr) := Expr.prim (.privateSlot .set) (access ++ [value])
        let body ←
          match op, compoundOperator? op with
          | _, some binop =>
            pure [Stmt.decl .let_ old get, .ret (set (.assignOp (.var old) binop rhs))]
          | .logical .and, none => pure [.ret (.logical .and get (set rhs))]
          | .logical .or, none => pure [.ret (.logical .or get (set rhs))]
          | .logical .nullish, none => pure [.ret (.logical .nullish get (set rhs))]
          | _, none => throw s!"unsupported linked assignment operator {op.toString}"
        return .call (.func (.mk (.fixed "") .arrow false [bound] body)) [receiver]
    let target ← linkedTarget cx scope lower left
    let targetName :=
      match target, left with
      | .var name, .identifier id | .frozen name, .identifier id => cx.bindingName id name
      | .member (.prim .globalObject []) _, .identifier id => .fixed id.name
      | _, _ => .fixed ""
    let named := linkedExprScoped cx scope targetName
    match op with
    | .assign =>
      return .assign target (← named rhs)
    | .logical .and =>
      return .assignLogical target .and (← named rhs)
    | .logical .or =>
      return .assignLogical target .or (← named rhs)
    | .logical .nullish =>
      return .assignLogical target .nullish (← named rhs)
    | op =>
      let some binop := compoundOperator? op | throw s!"unsupported linked assignment operator {op.toString}"
      return .assignOp target binop (← lower rhs)
  | .update op pre argument =>
    let inc := op == .increment
    let lower := linkedExprScoped cx scope (.fixed "")
    if let some name := privateMember? cx.privates argument then
      let .member argumentMember := argument | throw "expected a private member"
      -- GetValue performs the brand check before numeric conversion. Reuse
      -- ordinary update to obtain both the stored number and the expression
      -- result, then write through the original branded receiver.
      let receiver := ":private-receiver"
      let value := ":private-update"
      let result := ":private-update-result"
      let access := [Expr.var (privateTable name), .var receiver]
      let steps := [
        Stmt.decl .let_ value (.prim (.privateSlot .get) access),
        .decl .const result (.update (.var value) inc pre),
        .expr (.prim (.privateSlot .set) (access ++ [.var value])),
        .ret (.var result)]
      return .call (.func (.mk (.fixed "") .arrow false [receiver] steps)) [← lower argumentMember.object]
    let target ← linkedUpdateTarget cx scope lower argument
    return .update target inc pre
  | .object members =>
    linkedObject (linkedExprScoped cx scope) (fun name => linkedFunction cx .method name false) members
  | .array elements =>
    let lower := linkedExprScoped cx scope (.fixed "")
    if elements.any Option.isNone then
      unless elements.all sparseConstant do
        throw "unsupported array hole"
      let holes := (elements.toList.zipIdx.filterMap fun (el, i) => if el.isNone then some i else none)
      let values ←
        elements.toList.mapM fun
          | none => pure .undef
          | some (.expr x) => lower x
          | some (.spread _) => throw "unsupported linked expression SpreadElement"
      return .prim (.sparseArray holes) values
    return .arr (← elements.toList.mapM (linkedArgument lower))
  | .taggedTemplate callee quasi =>
    let some slot := quasi.templateBinding | throw "tagged template has no linked site"
    let lower := linkedExprScoped cx scope (.fixed "")
    let args := Expr.var slot :: (← quasi.expressions.toList.mapM lower)
    match callee with
    | .member calleeMember =>
      if calleeMember.object matches .super then
        return .callSuper (← memberKey cx.privates lower calleeMember) args
      let (base, key) ← linkedMember cx.privates lower calleeMember
      return .callMethod base key args
    | .chain _ =>
      throw "unsupported optional chain as a template tag"
    | _ =>
      return .call (← lower callee) args
  | .template t =>
    linkedTemplate (linkedExprScoped cx scope (.fixed "")) t
  | .await operand =>
    if cx.awaits then
      return .prim .awaitValue [← linkedExprScoped cx scope (.fixed "") operand]
    throw "await outside an async function body"
  | .unary operator argument =>
    let lower := linkedExprScoped cx scope (.fixed "")
    if operator == .delete then
      let .member target := argument | throw "expected a member expression after delete"
      let (base, key) ← linkedMember cx.privates lower target
      return .delete base key
    let op : UnOp ←
      match operator with
      | .plus =>
        pure .pos
      | .minus =>
        pure .neg
      | .not =>
        pure .not
      | .bitNot =>
        pure .bitNot
      | .typeof =>
        pure .typeof
      | .void =>
        pure .void
      | other =>
        throw s!"unsupported unary operator {other.toString}"
    if op == .typeof then
      -- Evaluating a BigInt literal has no effects. Its type is known even
      -- when CoreJS cannot represent the value or perform BigInt operations.
      if let .literal l := argument then
        if let some digits := l.bigint then
          unless l.regex.isNone && l.key == some ("bi:" ++ digits) do
            throw "BigInt literal differs from its annotation"
          return .str "bigint"
      if let .identifier id := argument then
        if id.binding == some .global then
          let name ← liftStringError (ESTreeName.identifier id)
          if profile.observesGlobalTypeof name then
            return .prim (.globalTypeof name) []
    return .unary op (← lower argument)
  | .binary op leftExpr rightExpr =>
    let lower := linkedExprScoped cx scope (.fixed "")
    let left ← lower leftExpr
    let right ← lower rightExpr
    match op with
    | .add =>
      return .binary .add left right
    | .sub =>
      return .binary .sub left right
    | .mul =>
      return .binary .mul left right
    | .div =>
      return .binary .div left right
    | .mod =>
      return .binary .mod left right
    | .bitAnd =>
      return .binary .bitAnd left right
    | .bitOr =>
      return .binary .bitOr left right
    | .bitXor =>
      return .binary .bitXor left right
    | .shl =>
      return .binary .shl left right
    | .shr =>
      return .binary .shr left right
    | .ushr =>
      return .binary .ushr left right
    | .lt =>
      return .binary .lt left right
    | .le =>
      return .binary .le left right
    | .gt =>
      return .binary .gt left right
    | .ge =>
      return .binary .ge left right
    | .strictEq =>
      return .binary .strictEq left right
    | .strictNe =>
      return .binary .strictNe left right
    | .instanceof =>
      return .prim .instanceOf [left, right]
    | .in_ =>
      return .hasProp left right
    | .eq =>
      return .binary .eq left right
    | .ne =>
      return .binary .ne left right
    | .exp =>
      return .binary .exp left right
  | .privateIn name right =>
    -- `#x in o`: a brand check against the table of the enclosing class that declares `#x`.
    if cx.privates.contains name then
      return .prim (.privateSlot .has) [.var (privateTable name), ← linkedExprScoped cx scope (.fixed "") right]
    -- An undeclared private name is not an expression.
    throw s!"unsupported linked expression {if cx.privates.contains name then "CoreJSInstancePrivateIdentifier" else "PrivateIdentifier"}"
  | .logical operator leftExpr rightExpr =>
    let op : LogOp :=
      match operator with
      | .and => .and
      | .or => .or
      | .nullish => .nullish
    let lower := linkedExprScoped cx scope (.fixed "")
    return .logical op (← lower leftExpr) (← lower rightExpr)
  | .conditional test consequent alternate =>
    let lower := linkedExprScoped cx scope (.fixed "")
    return .cond (← lower test) (← lower consequent) (← lower alternate)
  | .sequence expressions =>
    let first :: second :: rest := expressions.toList | throw "expected at least two sequence operands"
    let lower := linkedExprScoped cx scope (.fixed "")
    return sequenceTree (← lower first) (← (second :: rest).mapM lower)
  | .class_ c =>
    linkedClassScoped cx scope nameHint c
  | .new callee arguments =>
    let lower := linkedExprScoped cx scope (.fixed "")
    let args := arguments.toList.map some
    if let .identifier id := callee then
      if id.binding == some .global then
        let name ← liftStringError (ESTreeName.identifier id)
        if profile.opaqueConstructor name then
          -- Evaluation stops at the callee, before an argument can throw or mutate state.
          -- Retain argument syntax and binding references in the deferred function.
          return .new (.prim (.opaqueConstructorRef name) []) (← args.mapM (linkedArgument lower))
    return .new (← lower callee) (← args.mapM (linkedArgument lower))
  | .call callee arguments optional =>
    if optional then
      throw "unsupported optional call"
    let lower := linkedExprScoped cx scope (.fixed "")
    let args := arguments.toList
    if cx.shared.contains .absoluteRequire then
      if let some path := ModuleInput.absoluteRequire? e then
        return .call (.prim (.importMeta "require") []) [.str path]
    if let some location := cx.location then
      if location.staticResolve then
        if let some target := ModuleInput.resolvedMetaTarget location.path e then
          -- Under the static resolver contract, this literal resolves back to the
          -- original module URL. Model it as the same opaque host read as import.meta.url.
          return .host s!"import.meta.url {target}"
    if profile == .browserPage then
      if let .member { object := .identifier owner, property := .identifier method, .. } := callee then
        if owner.binding == some .global && (ESTreeName.identifier owner).toOption == some "Array" &&
            (ESTreeName.identifier method).toOption == some "from" then
          if let [.expr source] := args then
            -- Observe the constructor and method before evaluating the argument. On the
            -- supported fresh-realm template iterable, Array.from creates a mutable copy.
            return .seq (.prim .checkArrayFrom [])
                (.arr [.spreadArg (.prim .templateIterable [← lower source])])
    if profile.ambientSymbols then
      if let .identifier symbol := callee then
        if symbol.binding == some .global && (ESTreeName.identifier symbol).toOption == some "Symbol" then
          match args with
          | [] =>
            return .prim .freshSymbol []
          | [.expr (.literal l)] =>
            if let .ok description := ESTreeName.stringLiteral l then
              return .prim .freshSymbol [.str description]
          | _ =>
            pure ()
    -- The recorded Node host's ambient `String` is the intrinsic conversion of its one argument.
    if profile == .nodeRecording then
      if let .identifier string := callee then
        if string.binding == some .global && (ESTreeName.identifier string).toOption == some "String" then
          if let [.expr arg] := args then
            return .unary .string (← lower arg)
    if let .member { object := .identifier owner, property, .. } := callee then
      if !(property matches .computed _) && owner.binding == some .global then
        if let some p := profile.recordedPrim (← liftStringError (ESTreeName.identifier owner))
            (← liftStringError (memberName property)) then
          let plain ← args.mapM fun
            | .expr x => pure x
            | .spread _ => throw "unsupported spread argument to a recorded host primitive"
          return .prim p (← plain.mapM lower)
    match callee with
    | .member calleeMember =>
      if let some name := privateMember? cx.privates callee then
        let receiver := Expr.var ":private-receiver"
        let method := Expr.prim (.privateSlot .get) [.var (privateTable name), receiver]
        let argv ← args.mapM (linkedArgument lower ∘ some)
        let invoke := Expr.prim .callWithReceiver (method :: receiver :: argv)
        return .call (.func (.mk (.fixed "") .arrow false [":private-receiver"] [.ret invoke]))
            [← lower calleeMember.object]
      if isSuperMember callee then
        return .callSuper (← memberKey cx.privates lower calleeMember) (← args.mapM (linkedArgument lower ∘ some))
      if ambientSymbolMember? callee == some "for" && !profile.readsBinding "Symbol" then
        -- Retain deferred arguments and their captures. Initialization stops at
        -- the opaque callee reference before it can evaluate an argument. A profile that
        -- reads the `Symbol` binding calls the member it reads (`symbolFor`).
        return .call (.prim (.opaqueAmbientMemberRef "Symbol" "for") [])
            (← args.mapM (linkedArgument lower ∘ some))
      let (base, key) ← linkedMember cx.privates lower calleeMember
      return .callMethod base key (← args.mapM (linkedArgument lower ∘ some))
    | .chain inner =>
      linkedChain cx.privates lower inner [.boundary, .call (← args.mapM (linkedArgument lower ∘ some))]
    | _ =>
      return .call (← lower callee) (← args.mapM (linkedArgument lower ∘ some))
  | .arrow f =>
    return .func (← linkedFunction cx .arrow nameHint false f)
  | .function_ f =>
    let name ←
      match f.id with
      | none => pure nameHint
      | some id => .fixed <$> liftStringError (localBinding id)
    return .func (← linkedFunction cx .normal name f.id.isSome f)
  | e =>
    if cx.newTarget && isNewTarget e then
      return .var newTargetName
    if let some source := ModuleInput.hostImport? cx.shared e then
      -- The host runs the request; nothing is known about it beyond its argument.
      return .call (.host "import()") [← linkedExprScoped cx scope (.fixed "") source]
    if let some location := cx.location then
      if let some specifier := ModuleInput.literalImportSpecifier e then
        if location.rejects specifier then
          return .prim (.unresolvedImport none specifier) []
        match ModuleInput.resolve location.path specifier with
        | .ok target => return .prim (.dynamicImport target) []
        | .error _ => return .prim (.unresolvedImport (some location.path) specifier) []
    let reason := s!"unsupported linked expression {exprType e}"
    match e with
    | .importCall .. => .error (.caused .unsupportedLinkedExpressionImport reason)
    | .metaProperty .. => .error (.caused .unsupportedLinkedExpressionMeta reason)
    | _ => throw reason
private partial def linkedExpr (cx : Lowering) (inFunction : Bool) (nameHint : DisplayName) (e : ESTree.Expr) :
    Except LoweringError Expr :=
  linkedExprScoped cx ⟨inFunction, false⟩ nameHint e
private partial def linkedFunction (cx : Lowering) (kind : FuncKind) (name : DisplayName) (self : Bool)
    (f : ESTree.Function) (declaration := false) : Except LoweringError Func := do
  match ← linkedFunctionParts cx kind name self f declaration with
  | .complete fn =>
    return fn
  | .objectBindings slots initializers body =>
    return .mk name kind self slots (initializers ++ body) (ordinarySourceSite f kind)
  | .defaults slots arity initializers body =>
    return .withDefaults name kind self slots arity (initializers ++ [.block body]) (ordinarySourceSite f kind)
/-- `declaration`: `f` is a function declaration. `prepared`: its `new.target` reads its cell already, as in a
derived constructor split around its superclass call. -/
private partial def linkedFunctionParts (cx : Lowering) (kind : FuncKind) (name : DisplayName) (self : Bool)
    (f : ESTree.Function) (declaration : Bool) (prepared := false) : Except LoweringError LinkedFunctionParts := do
  let node := Node.expr (.function_ f)
  for child in node.children do
    liftStringError (validateLabelTargets [] child)
  let arrow := kind == .arrow
  -- What `new.target` and `this` read inside `f`, before and after it prepares its `new.target`.
  let inner (prepared : Bool) : Lowering := if arrow then cx.arrow else cx.ordinaryFunction prepared
  let needsContext (prepared : Bool) :=
    needsContext node cx.privates cx.location cx.shared (inner prepared).newTarget (inner prepared).derivedThis true false false false false
  let async := f.async
  let parameters := f.params
  let tags := parameters.map patternType
  let arity :=
    (tags.toList.takeWhile fun t => t != "AssignmentPattern" && t != "RestElement").length
  let generator := f.generator
  if cx.profile == .nodeRecording && f.site.any (·.scripted) then
    if async || generator || needsContext prepared then
      throw "scripted callable requires unsupported invocation or lexical context"
    return .complete (← deferredFunction cx.privates cx.location cx.shared (inner prepared).newTarget (inner prepared).derivedThis f kind name self arity "scripted callable" (scripted := true))
  if generator then
    if async then
      return .complete
          (←
            deferredFunction cx.privates cx.location cx.shared (inner prepared).newTarget (inner prepared).derivedThis f .asyncGenerator name self arity
                "async generator invocation requires asynchronous suspension semantics")
    return .complete
        (← deferredFunction cx.privates cx.location cx.shared (inner prepared).newTarget (inner prepared).derivedThis f .generator name self arity "generator parameter binding runs code"
            (suspends := tags.all (· == "Identifier")))
  if async then
    let asyncKind := if arrow then FuncKind.asyncArrow else FuncKind.asyncFn
    if (arrow || (kind == .normal && declaration)) && tags.all (· == "Identifier") && !needsContext prepared then
      let params ← parameters.toList.mapM fun param => do
        let id ← liftStringError (patternIdentifier param)
        liftStringError (localBinding id)
      if params.Nodup then
        let body := { inner prepared with awaits := true }
        let lowered :=
          match f.body with
          | .block stmts => linkedBlockBody body .function stmts (allowFunctions := true) (awaits := true)
          | .expression e =>
            if arrow then (linkedExpr body true (.fixed "") e).map fun result => [.ret result]
            else .error (.unclassified "expected an async function body block")
        if let .ok stmts := lowered then
          let functions := (funDecls stmts).map Func.name
          if functions.Nodup &&
              !functions.any (fun x => params.contains x || (varNamesOf stmts).contains x) then
            return .complete (.mk name asyncKind self params stmts)
    return .complete (← deferredFunction cx.privates cx.location cx.shared (inner prepared).newTarget (inner prepared).derivedThis f asyncKind name self arity "async invocation requires Promise semantics")
  -- An ordinary function reads its own `new.target` from here on.
  let cxf := inner true
  let deferPattern := deferredFunction cx.privates cx.location cx.shared (inner true).newTarget (inner true).derivedThis f kind name self arity (checkPrivateNames := true)
  let hasDefaults := tags.contains "AssignmentPattern" || parameters.any hasObjectParameterDefault
  let mut rest : Option Name := none
  let mut slots : Array Name := #[]
  let mut bound : Array Name := #[]
  let mut initializers : Array Stmt := #[]
  for (param, i) in parameters.toList.zipIdx do
    let slot := s!":parameter:{i}"
    let (target, fallback) := splitBindingDefault param
    match target with
    | .identifier id =>
      let x ← liftStringError (localBinding id)
      slots := slots.push (if hasDefaults then slot else x)
      bound := bound.push x
      if hasDefaults then
        let value ← fallback.mapM (linkedExpr cxf true (.fixed x))
        initializers := initializers.push (.decl .let_ x (withBindingDefault slot value))
    | .object props =>
      let parsed :=
        if objectRestPattern props then
          (linkedObjectRestParameter props).map fun (fields, restName) => (fields, some restName)
        else
          (linkedObjectPattern props linkedParameterBinding).map (·, none)
      let (fields, restName) ←
        match parsed with
        | .ok result =>
          pure result
        | .error reason =>
          return .complete (← deferPattern reason)
      slots := slots.push slot
      bound := bound ++ (fields.map (·.2.1)).toArray ++ restName.toList.toArray
      let excluded := fields.map (·.1)
      if hasDefaults then
        let props ←
          fields.mapM fun (key, x, fallback) => do
              let bind := BindingPattern.name x
              let pattern ←
                match fallback with
                | none =>
                  pure bind
                | some e =>
                  .defaultValue bind <$> linkedExpr cxf true (.fixed x) e
              pure (Expr.str key, pattern)
        let value ← fallback.mapM (linkedExpr cxf true (.fixed ""))
        match restName with
        | none =>
          initializers :=
            initializers.push (.bind .let_ (.object props) (withBindingDefault slot value))
        | some restName =>
          -- Property defaults run before the rest copy, which reads the defaulted argument.
          let source := s!":parameter-value:{i}"
          initializers := initializers.push (.decl .let_ source (withBindingDefault slot value))
          initializers := initializers.push (.bind .let_ (.object props) (.var source))
          initializers :=
            initializers.push (.decl .let_ restName (.obj [.spread (.var source) excluded]))
      else
        match restName with
        | none =>
          for (key, x, _) in fields do
            initializers := initializers.push (.decl .var x (.get (.var slot) (.str key)))
        | some restName =>
          let bindings := fields.map fun (key, x, _) => (Expr.str key, BindingPattern.name x)
          -- Even a rest-only pattern checks coercibility before copying properties.
          initializers := initializers.push (.bind .var (.object bindings) (.var slot))
          initializers :=
            initializers.push (.decl .var restName (.obj [.spread (.var slot) excluded]))
    | .rest argument =>
      unless
        i + 1 == parameters.size &&
          tags.toList.all (fun t => t == "Identifier" || t == "RestElement") do
        return .complete
            (← deferPattern "rest requires a terminal binding and fixed identifier parameters")
      match argument with
      | .identifier id =>
        let x ← liftStringError (localBinding id)
        rest := some x
        bound := bound.push x
      | .array elements =>
        let pattern ←
          match flatArrayParameterPattern elements with
          | .ok pattern =>
            pure pattern
          | .error reason =>
            return .complete (← deferPattern reason)
        rest := some slot
        bound := bound ++ pattern.names.toArray
        initializers := initializers.push (.bind .var pattern (.var slot))
      | _ =>
        return .complete (← deferPattern "unsupported rest parameter binding")
    | .array elements =>
      unless !hasDefaults && tags.all (fun tag => tag == "Identifier" || tag == "ArrayPattern") do
        return .complete
            (← deferPattern "unsupported array parameter combined with defaults or other patterns")
      let pattern ←
        match flatArrayParameterPattern elements with
        | .ok result =>
          pure result
        | .error reason =>
          return .complete (← deferPattern reason)
      slots := slots.push slot
      bound := bound ++ pattern.names.toArray
      -- No parameter expressions can observe the preallocated mutable cells.
      -- These cells are also used by body var redeclarations of the parameter.
      initializers := initializers.push (.bind .var pattern (.var slot))
    | other =>
      throw s!"unsupported function parameter {patternType other}"
  unless bound.toList.Nodup do
    throw "duplicate function parameter"
  let lowered :=
    match f.body with
    | .block stmts => linkedBlockBody cxf .function stmts (allowFunctions := true)
    | .expression e =>
      if kind == .arrow then linkedExpr cxf true (.fixed "") e |>.map (fun e => [.ret e])
      else throw "expected a function body block"
  if let .error reason := lowered then
    return .complete
        (←
          deferredFunction cx.privates cx.location cx.shared (inner true).newTarget (inner true).derivedThis f kind name self arity reason.reason (checkPrivateNames :=
              hasDefaults || kind == .method || kind == .classCtor))
  let stmts ← lowered
  let functions := (funDecls stmts).map Func.name
  let bodyVars := if hasDefaults || !functions.isEmpty then varNamesOf stmts else []
  -- CoreJS allocates every function name in its own body-scope cell. JavaScript
  -- can instead reuse a parameter or var cell, or select the last declaration.
  unless functions.Nodup do
    throw "duplicate local function declaration"
  if functions.any (fun x => bound.contains x || bodyVars.contains x) then
    throw "local function declaration overlaps a parameter or var binding"
  if hasDefaults then
    -- The evaluator hoists body vars at entry. Only admit that hoisting when
    -- it cannot shadow a reference in a default or merge a body's var with the parameter cell.
    let reads := freeStmts initializers.toList
    if bodyVars.any (fun x => bound.contains x || reads.contains x) then
      throw "body var overlaps default parameters or their references"
    return .defaults slots.toList arity initializers.toList stmts
  -- Static keys and identifier targets have no parameter expressions. The reads
  -- run before the body, using the same mutable cells as any body var redeclarations.
  if let some restName := rest then
    return .complete (.withRest name kind self slots.toList restName (initializers.toList ++ stmts)
      (ordinarySourceSite f kind))
  if initializers.isEmpty then
    return .complete (.mk name kind self slots.toList stmts (ordinarySourceSite f kind))
  return .objectBindings slots.toList initializers.toList stmts
/-- `cx` is the constructor's context with `beforeSuper` set. -/
private partial def linkedBeforeSuper (cx : Lowering) (statements : List ESTree.Stmt) :
    Except LoweringError (List Stmt) := do
  let mut before := #[]
  for stmt in statements do
    match stmt with
    | .declaration (.variable d) =>
      liftStringError (checkBeforeSuper true false (.stmt stmt))
      for v in d.declarations do
        before := before ++ (← linkedPrefixDeclarator (linkedExpr cx true) d.kind v before.size)
    | .expression e _ =>
      liftStringError (checkBeforeSuper true false (.ofExpr e))
      before := before.push (.expr (← linkedExpr cx true (.fixed "") e))
    | _ =>
      -- Any other statement runs to completion or throws before the superclass call; a
      -- non-normal completion makes the derived constructor's evaluation unknown.
      liftStringError (checkBeforeSuper true false (.stmt stmt))
      before := before.push (← linkedStatement cx .function stmt)
  return before.toList
private partial def linkedSuperArguments (cx : Lowering) (rawArgs : Array ESTree.Element) :
    Except LoweringError (List Expr) :=
  rawArgs.toList.mapM fun arg => do
    liftStringError (checkBeforeSuper true false (.ofElement arg))
    linkedArgument (linkedExpr cx true (.fixed "")) (some arg)
/-- The statements after a superclass call in the block of an if/else arm. An arrow created in that block keeps its
lexical bindings, and is called once the superclass call has returned. -/
private partial def linkedAfterSuper (cx : Lowering) (arm : String) (statements : List ESTree.Stmt) :
    Except LoweringError (List Name × List Stmt × List Stmt) := do
  if statements.isEmpty then return ([], [], [])
  for stmt in statements do
    liftStringError (checkBeforeSuper true false (.stmt stmt))
  let body ← linkedBlockBody cx.arrow .function statements.toArray
  unless (varNamesOf body).isEmpty do
    throw "unsupported var declaration after a conditional super call"
  let slot := s!":super-after{arm}"
  return ([slot], [.expr (.assign (.var slot) (.func (.mk (.fixed "") .arrow false [] body)))],
    [.expr (.call (.var slot) [])])
/-- One list of `superTree?`, below a choice: the constructor cells it sets, its statements up to the superclass
call, the call and the statements after it. `arm` spells the choices that lead here. -/
private partial def linkedSuperTree (cx : Lowering) (arm : String) :
    SuperTree → Except LoweringError (List Name × List Stmt × SuperCall × List Stmt)
  | .call before args after => do
    let before ← linkedBeforeSuper cx before
    let args ← linkedSuperArguments cx args
    let (slots, assign, delayed) := delayedSuperArguments arm args
    let (afterSlots, saveAfter, after) ← linkedAfterSuper cx arm after
    return (slots ++ afterSlots, before ++ assign ++ saveAfter, .explicit delayed, after)
  | .branch before test yes no after => do
    let before ← linkedBeforeSuper cx before
    liftStringError (checkBeforeSuper true false (.ofExpr test))
    let test ← linkedExpr cx true (.fixed "") test
    let (yesSlots, yes, yesCall, yesAfter) ← linkedSuperTree cx (arm ++ ":0") yes
    let (noSlots, no, noCall, noAfter) ← linkedSuperTree cx (arm ++ ":1") no
    let (afterSlots, saveAfter, after) ← linkedAfterSuper cx arm after
    let choice := s!":super-branch{arm}"
    let afterArms :=
      if yesAfter.isEmpty && noAfter.isEmpty then []
      else [Stmt.ite (.var choice) (.block yesAfter) (.block noAfter)]
    return (choice :: yesSlots ++ noSlots ++ afterSlots,
      before ++ [.expr (.assign (.var choice) (.cond test (.bool true) (.bool false))),
        .ite (.var choice) (.block yes) (.block no)] ++ saveAfter,
      .conditional choice yesCall noCall, afterArms ++ after)
/-- Split a derived constructor around the superclass call. The prefix and
the remaining function body run with the same parameter and local cells. -/
private partial def linkedDerivedConstructor (cx : Lowering) (name : DisplayName) (fn : ESTree.Function) :
    Except LoweringError (List Stmt × SuperCall × Func) := do
  let cxs := { cx.ordinaryFunction true with beforeSuper := true }
  for param in fn.params do
    let (target, fallback) := splitBindingDefault param
    if let some e := fallback then
      liftStringError (checkBeforeSuper false false (.ofExpr e))
    match target with
    | .object props =>
      for (_, propertyDefault) in ← liftStringError (objectParameterBindings props) do
        if let some e := propertyDefault then
          liftStringError (checkBeforeSuper false false (.ofExpr e))
    | .rest argument =>
      discard <| liftStringError (patternIdentifier argument >>= localBinding)
    | _ =>
      discard <| liftStringError (patternIdentifier target >>= localBinding)
  let .block statements := fn.body | throw "expected a constructor body block"
  let some tree := superTree? statements.toList | throw "expected a direct super call"
  let (before, args, afterArms, stmts) ←
    match tree with
    | .call before rawArgs after => do
      let before ← linkedBeforeSuper cxs before
      let forward :=
        match rawArgs with
        | #[.spread (.identifier arguments)] =>
          (ESTreeName.identifier arguments).toOption == some "arguments" && arguments.binding == some .nested
        | _ => false
      let args ←
        if forward && before.isEmpty && fn.params.isEmpty then
          pure SuperCall.forward
        else
          SuperCall.explicit <$> linkedSuperArguments cxs rawArgs
      pure (before, args, [], after)
    | .branch before test yes no after => do
      let (slots, before, args, afterArms) ← linkedSuperTree cxs "" (.branch before test yes no [])
      pure (slots.map (Stmt.decl .let_ · .undef) ++ before, args, afterArms, after)
  let prefixVars := varNamesOf before
  let checkFunctionOverlap := fun body =>
    if (funDecls body).any (fun f => prefixVars.contains f.name) then
      throw "local function declaration overlaps a var binding before super"
    else pure ()
  match
    ←
      linkedFunctionParts cx .classCtor name false { fn with body := .block stmts.toArray } false
        (prepared := true) with
  | .objectBindings slots initializers body =>
    -- The argument slots are already bound. A getter or coercion can throw before
    -- any constructor statement, superclass call or instance-field initializer runs.
    checkFunctionOverlap body
    return (initializers ++ before, args, .mk name .classCtor false slots (afterArms ++ body))
  | .complete body =>
    -- An opaque body may depend on the derived constructor's home object or new.target.
    if let some (_, _, _, invocation) := body.opaqueBody then
      throw (match invocation with
        | .refused why => why
        | _ => "unsupported derived constructor body")
    checkFunctionOverlap body.body
    let body ←
      match body with
      | .mk name kind self params body site => pure (Func.mk name kind self params (afterArms ++ body) site)
      | .withRest name kind self fixed rest body site =>
        pure (Func.withRest name kind self fixed rest (afterArms ++ body) site)
      | _ => throw "unsupported derived constructor body"
    return (before, args, body)
  | .defaults slots arity initializers body =>
    -- derivedScope enters both halves of the body at once. A body lexical binding must
    -- not hide an outer name used by a default. Check prefix vars against the parameter
    -- cells and default references, as linkedFunctionParts does for vars in the tail.
    let reads := freeStmts initializers
    if (lexNames (before ++ body)).any reads.contains then
      throw "derived constructor body binding shadows a default parameter reference"
    if prefixVars.any reads.contains then
      throw "var before super overlaps default parameters or their references"
    checkFunctionOverlap body
    return (initializers ++ before, args, .withDefaults name .classCtor false slots arity (afterArms ++ body))
  /-- Class elements with default or explicit derived constructors. -/
  private partial def linkedClassScoped (cx : Lowering) (scope : LinkedExprScope) (hint : DisplayName)
      (c : ESTree.Class) : Except LoweringError Expr := do
    let name ←
      liftStringError do
        match c.id with
        | none => pure hint
        | some id => cx.bindingName id <$> ESTreeName.identifier id
    -- A named class gets an immutable inner binding around its heritage and body.
    -- The frontend annotates references to that cell as function-local even when
    -- the class appears at module scope.
    let classScope := { scope with allowClassLocals := scope.allowClassLocals || c.id.isSome }
    let cxc := cx.classBody
    let mut ctor := Func.mk name .classCtor false [] []
    let mut derivedCtor := none
    let mut members := #[]
    -- Each private key: its name, the method kind (`""` for a field), and whether it is static.
    let privateKeys :=
      c.body.toList.filterMap fun
        | .method { key := .privateName n, kind, static, .. } =>
          some (n, (match kind with
            | .constructor => "constructor" | .method => "method" | .get => "get" | .set => "set"), static)
        | .property { key := .privateName n, static, .. } => some (n, "", static)
        | _ => none
    let privateNames := (privateKeys.map (·.1)).eraseDups
    -- Each private name is declared once, except a getter and a setter of the same placement.
    unless privateNames.all fun n =>
        match privateKeys.filter (·.1 == n) with
        | [_] => true
        | [(_, first, s1), (_, second, s2)] =>
          s1 == s2 && ((first, second) == ("get", "set") || (first, second) == ("set", "get"))
        | _ => false do
      throw "duplicate private name"
    if (c.superClass.toList.flatMap (privateNamesIn ∘ Node.ofExpr)).any
        (fun n => cx.privates.contains n && privateNames.contains n) then
      throw "shadowed private name in class heritage"
    -- Members reach the class's own private names, and those of the enclosing classes, through tables.
    let cxm := { cxc with privates := cxc.privates ++ privateNames }
    let mut declarations :=
      privateNames.map fun n => Stmt.decl .const (privateTable n) (.obj [.proto .null])
    let mut brands := #[]
    let mut staticBrands := #[]
    -- Each private accessor: its name, whether it is static, and its getter and setter.
    let mut accessors : Array (String × Bool × Option Func × Option Func) := #[]
    for member in c.body do
      let (keyNode, static, value, methodKind) ←
        match member with
        | .staticBlock body =>
          let body ← linkedBlockBody cxm .function body
          members := members.push (.staticBlock (.mk (.fixed "") .arrow false [] body))
          continue
        | .method m => pure (m.key, m.static, some (ESTree.Expr.function_ m.value), some m.kind)
        | .property p => pure (p.key, p.static, p.value, none)
      if let .privateName spelling := keyNode then
        let table := Expr.var (privateTable spelling)
        let label := "#" ++ spelling
        match methodKind, value with
        | none, _ =>
          let init ←
            match value with
            | none => pure .undef
            | some v => linkedExprScoped cxm classScope (.fixed label) v
          let install := Expr.prim (.privateSlot .addField) [table, .this, init]
          members :=
            members.push (if static then privateStaticBlock install else .field false (.str "") install)
        | some kind, some (.function_ fn) =>
          if kind == .get || kind == .set then
            let prefix_ := if kind == .get then "get" else "set"
            let f ← linkedFunction cxm .method (.fixed (prefix_ ++ " " ++ label)) false fn
            let (getter, setter) :=
              match accessors.find? (·.1 == spelling) with
              | some (_, _, getter, setter) => (getter, setter)
              | none => (none, none)
            let entry :=
              if kind == .get then (spelling, static, some f, setter) else (spelling, static, getter, some f)
            accessors := (accessors.filter (·.1 != spelling)).push entry
            continue
          let f ← linkedFunction cxm .method (.fixed label) false fn
          if static then
            staticBrands :=
              staticBrands.push (privateStaticBlock (.prim (.privateSlot .addMethod) [table, .this, .func f]))
            continue
          let binding := privateMethodValue spelling
          declarations := declarations ++ [.decl .let_ binding .undef]
          brands :=
            brands.push
              (.field false (.str "")
                (.prim (.privateSlot .addMethod) [table, .this, privateMethodOnce binding f]))
        | some _, _ =>
          throw "expected a method function"
        continue
      let (key, keyExpr) ←
        if let .computed k := keyNode then
          do
            -- `evalMembers` evaluates each computed key once, in source order, with
            -- ToPropertyKey, while defining the class. Static initializers run after.
            if methodKind.isNone then
              if isAnonymousDefinition value then
                throw "unsupported function or class named by a computed field key"
            let label :=
              match (ambientSymbolMember? k).bind WellKnownSymbol.ofMember? with
              | some sym => s!"[{sym.description}]"
              | none => ""
            pure (label, ← linkedExprScoped cxm classScope (.fixed "") k)
        else
          do
            let name ←
              liftStringError do
                match keyNode with
                | .identifier id => ESTreeName.identifier id
                | .literal l => ESTreeName.stringLiteral l
                | _ => throw "expected an identifier"
            pure (name, Expr.str name)
      match methodKind, value with
      | none, _ =>
        let init ←
          match value with
          | none => pure .undef
          | some v =>
            linkedExprScoped cxm classScope (.fixed key) v
        members := members.push (.field static keyExpr init)
      | some kind, some (.function_ fn) =>
        match kind with
        | .constructor =>
          if c.superClass.isNone then
            ctor ← linkedFunction cxm .classCtor name false fn
          else
            derivedCtor := some (← linkedDerivedConstructor cxm name fn)
        | .method =>
          members := members.push (.method static keyExpr (← linkedFunction cxm .method (.fixed key) false fn))
        | .get =>
          members :=
            members.push (.getter static keyExpr (← linkedFunction cxm .method (.fixed ("get " ++ key)) false fn))
        | .set =>
          members :=
            members.push (.setter static keyExpr (← linkedFunction cxm .method (.fixed ("set " ++ key)) false fn))
      | some _, _ =>
        throw "expected a method function"
    for (spelling, static, getter, setter) in accessors do
      let table := Expr.var (privateTable spelling)
      let half (f : Option Func) := (f.map Expr.func).getD .undef
      if static then
        staticBrands :=
          staticBrands.push
            (privateStaticBlock (.prim (.privateSlot .addAccessor) [table, .this, half getter, half setter]))
      else
        -- Like a private method: one getter and one setter per class evaluation.
        let once (affix : String) : Option Func → Expr
          | some f => privateMethodOnce (privateMethodValue (affix ++ spelling)) f
          | none => .undef
        declarations :=
          declarations ++ [.decl .let_ (privateMethodValue ("get " ++ spelling)) .undef,
            .decl .let_ (privateMethodValue ("set " ++ spelling)) .undef]
        brands :=
          brands.push
            (.field false (.str "")
              (.prim (.privateSlot .addAccessor) [table, .this, once "get " getter, once "set " setter]))
    let ordered := brands.toList ++ staticBrands.toList ++ members.toList
    let cls ←
      match c.superClass with
      | none => pure (Expr.cls name c.id.isSome ctor ordered)
      | some parent =>
        pure (Expr.derived name c.id.isSome (← linkedExprScoped cxc classScope (.fixed "") parent) ordered derivedCtor)
    if declarations.isEmpty then
      return cls
    return .call (.func (.mk (.fixed "") .arrow false [] (declarations ++ [.ret cls]))) []
private partial def linkedBindingPattern (lower : DisplayName → ESTree.Expr → Except LoweringError Expr)
    (binder : ESTree.Identifier → Except String Name) (named : ESTree.Identifier → Name → DisplayName)
    (p : ESTree.Pattern) : Except LoweringError BindingPattern := do
  match p with
  | .identifier id =>
    return .name (← liftStringError (binder id))
  | .object props =>
    return .object (← props.toList.mapM (linkedBindingProperty lower binder named))
  | .array elements =>
    let mut items := #[]
    let mut rest := none
    for elem in elements do
      if rest.isSome then
        throw "array binding rest element must be last"
      match elem with
      | none => items := items.push none
      | some (.rest argument) => rest := some (← linkedBindingPattern lower binder named argument)
      | some e => items := items.push (some (← linkedBindingPattern lower binder named e))
    return .array items.toList rest
  | .assign left right =>
    let target ← linkedBindingPattern lower binder named left
    let name :=
      match left, target with
      | .identifier id, .name x => named id x
      | _, _ => .fixed ""
    return .defaultValue target (← lower name right)
  | other =>
    throw s!"unsupported binding pattern {patternType other}"
private partial def linkedBindingProperty (lower : DisplayName → ESTree.Expr → Except LoweringError Expr)
    (binder : ESTree.Identifier → Except String Name) (named : ESTree.Identifier → Name → DisplayName) :
    ESTree.PatternProperty → Except LoweringError (Expr × BindingPattern)
  | .rest _ => throw "unsupported object binding property"
  | .property key value _ => do
    let key ←
      match key with
      | .computed k => lower (.fixed "") k
      | key => .str <$> liftStringError (staticPropertyName key)
    return (key, ← linkedBindingPattern lower binder named value)
private partial def linkedDeclarator (lower : DisplayName → ESTree.Expr → Except LoweringError Expr)
    (binder : ESTree.Identifier → Except String Name) (named : ESTree.Identifier → Name → DisplayName)
    (kind : ESTree.VariableKind)
    (d : ESTree.VariableDeclarator) : Except LoweringError (List Name × Stmt) := do
  unless d.id matches .object _ | .array _ do
    let id ← liftStringError (patternIdentifier d.id)
    let name ← liftStringError (binder id)
    let stmt ←
      match kind, d.init with
      | .var, none => pure (.varDecl name)
      | .let_, none => pure (.decl .let_ name .undef)
      | .var, some e => .decl .var name <$> lower (named id name) e
      | .let_, some e => .decl .let_ name <$> lower (named id name) e
      | .const, none => throw "const declaration needs an initializer"
      | .const, some e => .decl .const name <$> lower (named id name) e
      | other, _ => throw s!"unsupported declaration {other.toString}"
    return ([name], stmt)
  let pattern ← linkedBindingPattern lower binder named d.id
  let some init := d.init | throw "binding pattern declaration needs an initializer"
  return (pattern.names, .bind (← liftStringError (parseDeclKind kind)) pattern (← lower (.fixed "") init))
/-- The parts of a declarator with trailing object rest: its selected bindings, the copy of the remaining
enumerable own properties of `saved`, the rest name and the initializer.
Only statically known string exclusions can use the object-spread evaluator. -/
private partial def linkedRestParts (lower : DisplayName → ESTree.Expr → Except LoweringError Expr)
    (binder : ESTree.Identifier → Except String Name) (named : ESTree.Identifier → Name → DisplayName)
    (d : ESTree.VariableDeclarator) (saved : Name) :
    Except LoweringError (BindingPattern × Expr × Name × Expr) := do
  let .object props := d.id | throw "expected an object rest declarator"
  let some (.rest tail) := props.back? | throw "expected a trailing object rest binding"
  let rest ← liftStringError (linkedPatternIdentifier binder tail)
  let bindings ← props.pop.toList.mapM (linkedBindingProperty lower binder named)
  let excluded ← bindings.mapM fun (key, _) => do
    let .str key := key | throw "unsupported computed object rest exclusion"
    let some key := key.toString? | throw "object rest exclusion contains an isolated UTF-16 surrogate"
    return key
  let some init := d.init | throw "binding pattern declaration needs an initializer"
  return (.object bindings, .obj [.spread (.var saved) excluded], rest, ← lower (.fixed "") init)
/-- A declaration with trailing object rest saves its source once, binds the
selected properties in order, then copies the remaining properties. -/
private partial def linkedRestDeclarator (lower : DisplayName → ESTree.Expr → Except LoweringError Expr)
    (binder : ESTree.Identifier → Except String Name) (named : ESTree.Identifier → Name → DisplayName)
    (kind : ESTree.VariableKind) (d : ESTree.VariableDeclarator) (saved : Name) :
    Except LoweringError (Array Stmt) := do
  let (selected, copy, rest, init) ← linkedRestParts lower binder named d saved
  let kind ← liftStringError (parseDeclKind kind)
  return #[.decl .const saved init, .bind kind selected (.var saved), .decl kind rest copy]
/-- `linkedRestDeclarator` as the one statement a module unit holds, whose names are module cells. A
null-prototype object carries the source, and its getter makes the copy once the selected properties are bound:
`{ source: { …selected }, rest } = (saved => ({ __proto__: null, source: saved, get rest() { … } }))(init)`. -/
private partial def linkedModuleRest (lower : DisplayName → ESTree.Expr → Except LoweringError Expr)
    (binder : ESTree.Identifier → Except String Name) (named : ESTree.Identifier → Name → DisplayName)
    (kind : ESTree.VariableKind) (d : ESTree.VariableDeclarator) : Except LoweringError (List Name × Stmt) := do
  let saved := ":object-rest"
  let (selected, copy, rest, init) ← linkedRestParts lower binder named d saved
  let carrier := Expr.obj [.proto .null, .init (.str "source") (.var saved),
    .getter (.str "rest") (.mk (.fixed "get rest") .method false [] [.ret copy])]
  let pattern := BindingPattern.object [(.str "source", selected), (.str "rest", .name rest)]
  return (pattern.names, .bind (← liftStringError (parseDeclKind kind)) pattern
    (.call (.func (.mk (.fixed "") .arrow false [saved] [.ret carrier])) [init]))
private partial def linkedPrefixDeclarator (lower : DisplayName → ESTree.Expr → Except LoweringError Expr)
    (kind : ESTree.VariableKind) (d : ESTree.VariableDeclarator) (index : Nat) : Except LoweringError (Array Stmt) := do
  let .object props := d.id | do
    let (_, stmt) ← linkedDeclarator lower localBinding (fun _ x => .fixed x) kind d
    return #[stmt]
  if objectRestPattern props then
    linkedRestDeclarator lower localBinding (fun _ x => .fixed x) kind d s!":derived:object:{index}"
  else do
    let (_, stmt) ← linkedDeclarator lower localBinding (fun _ x => .fixed x) kind d
    return #[stmt]
private partial def linkedBlockDeclarations (cx : Lowering) (scope : LinkedScope)
    (d : ESTree.VariableDeclaration) (start : Nat := 0) : Except LoweringError (Array Stmt) := do
  if d.declarations.isEmpty then
    throw "expected at least one declarator"
  let lower := linkedExpr cx true
  let binder := scope.varBinder d.kind
  let mut stmts := #[]
  for v in d.declarations do
    if let .object props := v.id then
      if objectRestPattern props then
        let saved := s!":object-rest:{start + stmts.size}"
        stmts := stmts ++ (← linkedRestDeclarator lower binder cx.bindingName d.kind v saved)
        continue
    let (_, stmt) ← linkedDeclarator lower binder cx.bindingName d.kind v
    stmts := stmts.push stmt
  return stmts
/-- Keep every declarator in its enclosing statement list. Linking or function
instantiation hoists its vars, and block instantiation creates its lexical bindings.
With `awaits`, the list is an async function body: an `await` statement (`awaitStatement?`) becomes a
`const` that holds the operand's value and a `Prim.await` marker. Any other `await` lowers to `Prim.awaitValue`
(`Lowering.awaits`). -/
private partial def linkedBlockBody (cx : Lowering) (scope : LinkedScope) (stmts : Array ESTree.Stmt)
    (allowFunctions := false) (awaits := false) : Except LoweringError (List Stmt) := do
  let mut result := #[]
  for stmt in stmts do
    if awaits then
      if let some (target, operand) := awaitStatement? stmt then
        let target ←
          match target with
          | .inl none => pure AwaitTarget.discard
          | .inl (some id) => AwaitTarget.assign <$> liftStringError (localBinding id)
          | .inr (kind, id) => do
            pure (AwaitTarget.declare (← liftStringError (parseDeclKind kind)) (← liftStringError (localBinding id)))
        let value := s!":await:{result.size}"
        result := result ++
          #[.decl .const value (← linkedExpr cx true (.fixed "") operand),
            .expr (.prim (.await target) [.var value])]
        continue
    match stmt with
    | .declaration (.variable d) =>
      result := result ++ (← linkedBlockDeclarations cx scope d result.size)
    | .declaration (.function_ f) =>
      if allowFunctions then
        let some id := f.id | throw "expected an identifier"
        let name ← liftStringError (localBinding id)
        result := result.push (.funDecl (← linkedFunction cx .normal (.fixed name) false f (declaration := true)))
      else
        result := result.push (← linkedStatement cx scope stmt)
    | _ =>
      result := result.push (← linkedStatement cx scope stmt)
  return result.toList
/-- Evaluate the discriminant before entering the CaseBlock. As in the lexical
for-in head, declarations after the final break supply uninitialized cells to
enterBlock. Only a reached declaration initializes its cell: an ite executes
its arm in the same environment, so tests and fallthrough see the same cells.
Once matched, skip all remaining tests but keep executing consequents. -/
private partial def linkedLexicalSwitch (cx : Lowering) (scope : LinkedScope) (discriminant : Expr)
    (cases : Array ESTree.SwitchCase) : Except LoweringError Stmt := do
  let saved := ":switch:discriminant"
  let matched := ":switch:matched"
  let mut body : Array Stmt := #[.decl .let_ matched (.bool false)]
  let mut cells : Array Stmt := #[]
  for (clause, i) in cases.toList.zipIdx do
    let select ← match clause.test with
      | some test => do
        let test ← linkedExpr cx true (.fixed "") test
        pure (Expr.logical .or (.var matched) (.binary .strictEq (.var saved) test))
      | none => do
        unless i + 1 == cases.size do
          throw "unsupported nontrailing switch default"
        pure (.bool true)
    body := body.push (.expr (.assign (.var matched) select))
    for statement in clause.consequent do
      match statement with
      | .declaration (.variable d) =>
        if d.kind != .var then
          for init in ← linkedBlockDeclarations cx scope d do
            let .decl kind name _ := init | throw "unsupported switch binding pattern"
            cells := cells.push (.decl kind name .undef)
            body := body.push (.ite (.var matched) init (.block []))
          continue
      | .declaration (.class_ _) | .declaration (.function_ _) =>
        throw "unsupported switch lexical declaration"
      | _ => pure ()
      body := body.push (.ite (.var matched) (← linkedStatement cx scope statement) (.block []))
  return .block [.decl .const saved discriminant, .breakScope (.block (body.push .brk ++ cells).toList)]
/-- Select a case against the saved discriminant. A selected branch contains
the following consequents up to an unconditional exit, not their tests.
Direct lexical declarations need a shared environment across branches. -/
private partial def linkedSwitch (cx : Lowering) (scope : LinkedScope) (discriminant : ESTree.Expr)
    (cases : Array ESTree.SwitchCase) : Except LoweringError Stmt := do
  let lower := linkedExpr cx true (.fixed "")
  let discriminant ← lower discriminant
  if cases.any (fun c => c.consequent.any fun
      | .declaration (.variable d) => d.kind != .var
      | _ => false) then
    return ← linkedLexicalSwitch cx scope discriminant cases
  let saved := ":switch:discriminant"
  let mut dispatch := Stmt.block []
  let mut following : Option (List Stmt) := none
  for clause in cases.toList.reverse do
    if clause.test.isNone && following.isSome then
      throw "unsupported nontrailing switch default"
    let statements := clause.consequent
    let mut body := #[]
    for statement in statements do
      match statement with
      | .declaration (.variable d) =>
        unless d.kind == .var do
          throw "unsupported switch lexical declaration"
      | .declaration (.class_ _) | .declaration (.function_ _) =>
        throw "unsupported switch lexical declaration"
      | _ => pure ()
      body := body.push (← linkedStatement cx scope statement)
    let branch :=
      body.toList ++ (if statements.back?.any endsSwitchCase then [] else following.getD [])
    dispatch ←
      match clause.test with
      | none => pure (.block branch)
      | some test => do
          pure (.ite (.binary .strictEq (.var saved) (← lower test)) (.block branch) dispatch)
    following := some branch
  return .block [.decl .const saved discriminant, .breakScope dispatch]
private partial def linkedStatement (cx : Lowering) (scope : LinkedScope) (s : ESTree.Stmt) :
    Except LoweringError Stmt := do
  let nested := scope != .module
  let compound :=
    match s with
    | .block _ | .labeled .. | .if_ .. | .try_ .. | .for_ .. | .forOf .. | .forIn .. | .while_ .. | .doWhile ..
    | .switch .. => true
    | _ => false
  if nested || compound then
    let blockScope := if nested then scope else LinkedScope.moduleBlock
    match s with
    | .block body =>
      return .block (← linkedBlockBody cx blockScope body)
    | .labeled labelId body =>
      let label ← liftStringError (ESTreeName.identifier labelId)
      let lowered ← linkedStatement cx blockScope body
      let lowered ← if labelIsLoop body then liftStringError (attachLabelContinue label lowered) else pure lowered
      return .labelScope label lowered
    | .declaration (.class_ c) =>
      let some id := c.id | throw "expected an identifier"
      let name ← liftStringError (localBinding id)
      let classScope : LinkedExprScope := ⟨scope == .function, false⟩
      return .decl .let_ name (← linkedClassScoped cx classScope (.fixed name) c)
    | .empty =>
      return .block []
    | .if_ test consequent alternate =>
      let test ← linkedExpr cx true (.fixed "") test
      let consequent ← linkedStatement cx blockScope consequent
      let elseBranch ←
        match alternate with
        | none => pure (.block [])
        | some alternate => linkedStatement cx blockScope alternate
      return .ite test consequent elseBranch
    | .switch discriminant cases =>
      return ← linkedSwitch cx blockScope discriminant cases
    | .declaration (.variable d) =>
      -- An unbraced branch can declare vars, which already belong to the enclosing module or function.
      unless d.kind == .var do
        throw "expected a var declaration in statement position"
      return .block (← linkedBlockDeclarations cx scope d).toList
    | .while_ test body =>
      let test ← linkedExpr cx true (.fixed "") test
      let body ← linkedStatement cx blockScope body
      return .loop [] test .undef body false
    | .doWhile body test =>
      let test ← linkedExpr cx true (.fixed "") test
      let body ← linkedStatement cx blockScope body
      return .loop [] test .undef body true
    | .forIn left right body =>
      let value ← linkedExpr cx true (.fixed "") right
      let source := ":for-in:source"
      let table := ":for-in:keys"
      let index := ":for-in:index"
      let key := Expr.get (.var table) (.var index)
      let (head, bindKey) ← match left with
        | .variable declaration =>
          let kind ←
            match declaration.kind with
            | .var => pure DeclKind.var
            | .let_ => pure .let_
            | .const => pure .const
            | _ => throw "unsupported for-in declaration"
          let #[d] := declaration.declarations | throw "expected one for-in binding"
          unless d.init.isNone do
            throw "expected an uninitialized for-in declarator"
          let name ← liftStringError (patternIdentifier d.id >>= scope.varBinder declaration.kind)
          -- The lexical binding shadows an outer name while evaluating the RHS.
          let head := if kind == .var then [.decl .const source value]
            else [.decl .let_ source .undef,
              .breakScope (.block [.expr (.assign (.var source) value), .brk, .decl .let_ name .undef])]
          pure (head, .decl kind name key)
        | .pattern (.identifier id) =>
          let target ← linkedIdentifierTarget cx ⟨true, false⟩ id
          pure ([.decl .const source value], .expr (.assign target key))
        | .pattern _ => throw "unsupported for-in assignment target"
      let body ← linkedStatement cx blockScope body
      let nextKey := Expr.seq (.prim .checkForInKeys [.var source, .var table])
        (.binary .lt (.var index) (.get (.var table) (.str "length")))
      return .block (head ++
        [.decl .const table (.prim .forInKeys [.var source]), .decl .let_ index (.num 0),
          .loop [] nextKey (.update (.var index) true false) (.block [bindKey, body]) false])
    | .for_ init test update body =>
      let lower := linkedExpr cx true (.fixed "")
      let initializer ←
        match init with
        | none => pure []
        -- All declarations share the header scope. Fresh let cells are copied together for each iteration.
        | some (.variable d) => pure (← linkedBlockDeclarations cx scope d).toList
        | some (.expr e) => pure [.expr (← lower e)]
      let test ←
        match test with
        | none => pure (.bool true)
        | some test => lower test
      let update ←
        match update with
        | none => pure .undef
        | some update => lower update
      return .loop initializer test update (← linkedStatement cx blockScope body) false
    | .forOf await left right body =>
      if await then
        throw "unsupported for-await-of"
      let lower := linkedExpr cx true
      let source ← lower (.fixed "") right
      let body ← linkedStatement cx blockScope body
      match left with
      | .pattern p =>
        let target ← linkedTarget cx ⟨true, false⟩ (lower (.fixed "")) p
        let slot := ":for-of"
        return .forOf .const (.name slot) source (.block [.expr (.assign target (.var slot)), body])
      | .variable declaration =>
        let #[d] := declaration.declarations | throw "expected one for-of binding declarator"
        unless d.init.isNone do
          throw "expected a for-of binding without an initializer"
        let pattern ← linkedBindingPattern lower (scope.varBinder declaration.kind) cx.bindingName d.id
        return .forOf (← liftStringError (parseDeclKind declaration.kind)) pattern source body
    | .break_ target =>
      match target with
      | none => return .brk
      | some label => return .breakTo (← liftStringError (ESTreeName.identifier label))
    | .continue_ target =>
      match target with
      | none => return .cont
      | some label => return .continueTo (← liftStringError (ESTreeName.identifier label))
    | .try_ block handler finalizer =>
      let body := Stmt.block (← linkedBlockBody cx blockScope block)
      if handler.isNone && finalizer.isNone then
        throw "expected catch or finally"
      let protectedBody ←
        match handler with
        | none => pure body
        | some handler => do
          let name ←
            match handler.param with
            | none => pure none
            | some param => some <$> liftStringError (patternIdentifier param >>= localBinding)
          pure (.tryCatch body name (.block (← linkedBlockBody cx blockScope handler.body)))
      match finalizer with
      | none => return protectedBody
      | some finalizer => return .tryFinally protectedBody (.block (← linkedBlockBody cx blockScope finalizer))
    | _ =>
      pure ()
  match s with
  | .declaration (.variable declaration) =>
    return .block (← linkedBlockDeclarations cx scope declaration).toList
  | .expression expression _ =>
    return .expr (← linkedExpr cx nested (.fixed "") expression)
  | .throw expression =>
    return .throw (← linkedExpr cx nested (.fixed "") expression)
  | .return_ argument =>
    unless nested do
      throw "unexpected module-level return"
    let value ←
      match argument with
      | none => pure .undef
      | some expression => linkedExpr cx true (.fixed "") expression
    return .ret value
  | other =>
    throw s!"unsupported statement {stmtType other}"
end

/-- Lower one module declaration and list its declared names in binding order.
Function declarations initialize their cells at link time. `location` is as for `Lowering.location`. -/
def linkedDeclaration (imports : List Name) (declaring : Std.HashMap Name Nat) (d : ESTree.Declaration)
    (profile : HostProfile := .empty) (location : Option ModuleInput.Location := none)
    (shared : List SharedMeta := []) : Except LoweringError (List Name × Stmt) := do
  (validateLabelTargets [] (.ofDeclaration d)).mapError LoweringError.unclassified
  let cx : Lowering := { profile, imports, declaring, location, shared }
  match d with
  | .function_ f =>
    let some id := f.id | throw "expected an identifier"
    let name ← liftStringError (moduleBinding id)
    return ([name], .funDecl (← linkedFunction cx .normal (cx.bindingName id name) false f (declaration := true)))
  | .class_ c =>
    let some id := c.id | throw "expected an identifier"
    let name ← liftStringError (moduleBinding id)
    return ([name], .decl .let_ name (← linkedClassScoped cx ⟨false, false⟩ (cx.bindingName id name) c))
  | .variable v =>
    let #[d] := v.declarations | throw "expected a single declarator"
    if let .object props := d.id then
      if objectRestPattern props then
        return ← linkedModuleRest (linkedExpr cx false) moduleBinding cx.bindingName v.kind d
    linkedDeclarator (linkedExpr cx false) moduleBinding cx.bindingName v.kind d

/-- `export default …`: the binding the module exports as `default`, and its declaration. A named
function or class keeps its binding. Otherwise the binding is `default`, a reserved word that no
source identifier can name: an anonymous function is hoisted, an anonymous class and an expression
are initialized where they stand, and an anonymous definition is named `default`. -/
def linkedDefaultExport (imports : List Name) (declaring : Std.HashMap Name Nat) (d : ESTree.DefaultExport)
    (profile : HostProfile := .empty) (location : Option ModuleInput.Location := none)
    (shared : List SharedMeta := []) : Except LoweringError (Name × Stmt) := do
  let cx : Lowering := { profile, imports, declaring, location, shared }
  match d with
  | .function_ f =>
    if f.id.isSome then
      let ([name], s) ← linkedDeclaration imports declaring (.function_ f) profile location shared
        | throw "expected one default binding"
      return (name, s)
    return ("default", .funDecl (← linkedFunction cx .normal (.fixed "default") false f (declaration := true)))
  | .class_ c =>
    if c.id.isSome then
      let ([name], s) ← linkedDeclaration imports declaring (.class_ c) profile location shared
        | throw "expected one default binding"
      return (name, s)
    return ("default", .decl .let_ "default" (← linkedClassScoped cx ⟨false, false⟩ (.fixed "default") c))
  | .expression e =>
    return ("default", .decl .const "default" (← linkedExpr cx false (.fixed "default") e))

/-- A top-level executable statement of the linked fragment. `location` is as for `Lowering.location`. -/
def linkedUnit (imports : List Name) (declaring : Std.HashMap Name Nat) (s : ESTree.Stmt)
    (profile : HostProfile := .empty) (location : Option ModuleInput.Location := none)
    (shared : List SharedMeta := []) : Except LoweringError Stmt := do
  (validateLabelTargets [] (.stmt s)).mapError LoweringError.unclassified
  if let .declaration d := s then
    return (← linkedDeclaration imports declaring d profile location shared).2
  linkedStatement { profile, imports, declaring, location, shared } .module s

def unit (item : ESTree.ModuleItem) : Except String (Option Stmt × List (Name × Name)) := do
  match item with
  | .statement .empty | .statement .debugger =>
    return (none, [])
  | .exportNamed e =>
    if e.source.isSome then
      throw "re-export from another module"
    if let some d := e.declaration then
      let .variable v := d | throw "unsupported exported declaration"
      let (x, s) ← declaration [] v
      return (some s, [(x, x)])
    let names ← e.specifiers.toList.mapM ESTreeName.exportSpecifier
    return (none, names)
  | .statement s =>
    return (some (← statementWith expr (declaration []) false s), [])
  | item =>
    throw s!"unsupported statement {(Node.ofModuleItem item).type}"

end CoreJS.FromESTree
