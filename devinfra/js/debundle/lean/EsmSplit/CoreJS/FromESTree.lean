import Std.Data.HashMap
import EsmSplit.CoreJS.ESTreeName
import EsmSplit.CoreJS.Fragment
import EsmSplit.CoreJS.HostProfile
import EsmSplit.CoreJS.ModuleInput
import EsmSplit.CoreJS.Number
import EsmSplit.CoreJS.StructuralRefusal
import EsmSplit.ESTree.Node

/-! Lower a module from the annotated ESTree used by the split checker.
Statement identities are the source ordinals Lean derives from the module body. -/

namespace CoreJS.FromESTree

open ESTree (Node)

private inductive ContextFailure where
  | importExpression
  | metaProperty
  | other (reason : String)
  deriving Repr

private def ContextFailure.reason : ContextFailure → String
  | .importExpression => "ImportExpression"
  | .metaProperty => "MetaProperty"
  | .other reason => reason

private instance : ToString ContextFailure := ⟨ContextFailure.reason⟩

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

private def isFunctionNode : Node → Bool
  | .expr (.function_ _) | .expr (.arrow _) | .stmt (.declaration (.function_ _)) => true
  | _ => false

private def isClassNode : Node → Bool
  | .expr (.class_ _) | .stmt (.declaration (.class_ _)) => true
  | _ => false

/-- Whether `p` holds of a node or of any node below it, in field-name order. -/
private partial def anyNode (p : Node → Bool) (n : Node) : Bool :=
  p n || n.children.any (anyNode p)

/-- The `s16:` literal key lists a string's code points in hexadecimal. An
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
    if profile.readsBinding x then
      return .prim (.globalRef x) []
    if profile.recordedHostValue x then
      return .host x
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

private def isAnonymousDefinition : Option ESTree.Expr → Bool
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
          throw "unsupported function or class named by a computed key"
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
    unless q.cookedWellFormed do
      throw "template text contains an isolated UTF-16 surrogate"
    let some text := q.cooked | throw "template element has no cooked text"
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
  /-- The `import.meta` keys that a host promise makes absent in every module (`HostPromise.importMetaAbsent`),
  for a module whose metadata object no code can reach otherwise (`ModuleLocation.importMetaSealed`). A read
  `import.meta.<key>` lowers to the host read `HostRef.importMeta key`, the same in every module. -/
  absent : List String := []
  /-- `this` is the derived constructor's receiver cell: inside an arrow written before the superclass call.
  Directly in the statements before it, `beforeSuper` says so. -/
  derivedThis : Bool := false

/-- The name a function or class gets from binding `id`, spelled `x`: binding-derived for a module-scope binding. -/
private def Lowering.bindingName (cx : Lowering) (id : ESTree.Identifier) (x : Name) : DisplayName :=
  if id.binding == some .module then
    match cx.declaring[x]? with
    | some unit => .binding ⟨unit, x⟩
    | none => .fixed x
  else .fixed x

/-- The context of an ordinary function's parameters and body, once its `new.target` is prepared. -/
private def Lowering.ordinaryFunction (cx : Lowering) (newTarget : Bool) : Lowering :=
  { cx with newTarget, beforeSuper := false, derivedThis := false }

/-- An arrow keeps its surroundings' `new.target`, and sees the derived receiver before a superclass call. -/
private def Lowering.arrow (cx : Lowering) : Lowering :=
  { cx with derivedThis := cx.derivedThis || cx.beforeSuper }

/-- A class body has its own `new.target` for keys, fields and static blocks. -/
private def Lowering.classBody (cx : Lowering) : Lowering :=
  { cx with newTarget := false, beforeSuper := false, derivedThis := false }

private def isNewTarget : ESTree.Expr → Bool
  | .metaProperty meta_ property => meta_.name == "new" && property.name == "target"
  | _ => false

private def isImportMeta : ESTree.Expr → Bool
  | .metaProperty meta_ property => meta_.name == "import" && property.name == "meta"
  | _ => false

private def isDirectEval : ESTree.Expr → Bool
  | .call (.identifier callee) .. => (ESTreeName.identifier callee).toOption == some "eval"
  | _ => false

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
private partial def linkedMember (privates : List String) (lower : ESTree.Expr → Except LoweringError Expr)
    (m : ESTree.MemberExpression) (allowOptional := false) : Except LoweringError (Expr × Expr) := do
  if m.optional && !allowOptional then
    throw "unsupported optional member access"
  if m.object matches .super then
    throw "unsupported super member access"
  -- Consecutive optional reads propagate undefined. A non-optional continuation
  -- would need to distinguish a skipped access from a property that returned undefined.
  let lowerBase : Except LoweringError Expr := do
    if allowOptional then
      if let .member inner := m.object then
        if inner.optional then
          let (base, key) ← linkedMember privates lower inner (allowOptional := true)
          return Expr.getOptional base key
    lower m.object
  let base ←
    lowerBase.mapError fun error =>
        match ambientSymbolMember? (.member m) with
        | some member => .unclassified s!"unsupported ambient member Symbol.{member}"
        | none => error
  return (base, ← memberKey privates lower m)

private structure LinkedExprScope where
  inFunction : Bool
  allowClassLocals : Bool
  deferFieldGlobals : Bool := false

private def linkedIdentifierTarget (cx : Lowering) (scope : LinkedExprScope) (id : ESTree.Identifier) :
    Except LoweringError Target := do
  let .var name ←
    reference cx.imports (scope.inFunction || scope.allowClassLocals) id
        cx.profile | throw "expected a binding in linked assignment"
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

/-- An if/else can select the superclass call when both arms end with a direct call.
Keep each arm's prefix, including lexical declaration scope. -/
private def terminalSuper? (arm : ESTree.Stmt) : Option (List ESTree.Stmt × Array ESTree.Element) := do
  let statements :=
    match arm with
    | .block body => body.toList
    | _ => [arm]
  let last ← statements.getLast?
  let (earlier, call, residual) ← directSuper? last
  if residual.isNone then
    some (statements.dropLast ++ earlier, call)
  else
    none

private def conditionalSuper? (stmt : ESTree.Stmt) :
    Option (ESTree.Expr × (List ESTree.Stmt × Array ESTree.Element) × (List ESTree.Stmt × Array ESTree.Element)) := do
  let .if_ test consequent (some alternate) := stmt | none
  return (test, ← terminalSuper? consequent, ← terminalSuper? alternate)

/-- Check what a derived constructor runs before its superclass call: the prefix, superclass arguments and
their arrows, where `this` reads the constructor's receiver cell. That cell stays in its dead zone until the
superclass call returns: reading it throws a `ReferenceError`, as the unbound `this` does. Ordinary functions,
including object methods, bind their own receiver. Without `readsReceiver` (parameter defaults, which run
before the cell exists) `this` is refused. A prefix `return` is refused outside arrows. `new.target` is the
constructor's own. -/
private partial def checkBeforeSuper (allowFunctions readsReceiver : Bool) (underArrow : Bool) (n : Node) :
    Except String Unit := do
  match n with
  | .expr .this_ =>
    if readsReceiver then return
  | .expr (.function_ _) =>
    if allowFunctions then return
  | .expr e =>
    if isNewTarget e then return
  | _ => pure ()
  let kind := n.type
  if
      ["ThisExpression", "Super", "MetaProperty", "FunctionDeclaration", "ClassExpression",
              "ClassDeclaration"].contains
          kind ||
        (["ArrowFunctionExpression", "FunctionExpression"].contains kind && !allowFunctions) ||
        (kind == "ReturnStatement" && !underArrow) then
    throw s!"unsupported {kind} before super"
  if let .expr e := n then
    if isDirectEval e then
      throw "unsupported direct eval before super"
  let capturesReceiver := underArrow || n matches .expr (.arrow _)
  for child in n.children do
    checkBeforeSuper allowFunctions readsReceiver capturesReceiver child

private structure ContextQuery where
  checkPrivateNames : Bool
  wholeUnit : Bool
  moduleLocationChecked : Bool
  retainedSuperMembers : Bool
  /-- The instance private names of the enclosing classes: not context the code needs. -/
  privates : List String
  /-- See `Lowering.location`: the location reads that lower concretely there. -/
  location : Option ModuleInput.Location := none
  /-- See `Lowering.absent`. -/
  absent : List String := []
  /-- The caller lowers every function that owns a `new.target` concretely, binding the `new.target` it was invoked
  with. The world protocol does not carry one into deferred bodies. -/
  loweredNewTarget : Bool := false

/-- Where a node stands, for the `super` that `ContextQuery` admits. -/
private inductive SuperSite where
  | other
  | memberObject
  | callee

/-- Whether the nearest function boundary above is the body of a derived class's constructor. -/
private inductive CtorState where
  | none
  | derivedClassBody
  | constructorFunction
  | constructorBody
  deriving BEq

/-- The first node below that needs the source module or the method's context. `newTarget` and `derived` say
whether `new.target` and `this` here read the enclosing function's cells (see `Lowering`). `owned`: the nearest
function or class above, within the walked syntax, is a non-arrow function, whose `new.target` this is. Class
fields, static blocks and computed keys have no such function. -/
private partial def opaqueContext? (q : ContextQuery) (newTarget derived owned : Bool) (ctor : CtorState)
    (site : SuperSite) (n : Node) : Option ContextFailure := Id.run do
  if let .expr e := n then
    if ModuleInput.baseIndependentUrl e || q.absent.any (ModuleInput.isImportMetaKey · e) then return none
  if let (some _, .expr e) := (q.location, n) then
    if (ModuleInput.literalImportSpecifier e).isSome || ModuleInput.isImportMetaUrl e then
      return none
  match n with
  | .expr .this_ =>
    if derived then return some (.other "CoreJSDerivedReceiver")
  | .expr .super =>
    let retained := q.retainedSuperMembers && site matches .memberObject
    let enclosed := q.wholeUnit && site matches .callee && ctor == .constructorBody
    unless retained || enclosed do return some (.other "Super")
  | .expr (.importCall ..) =>
    unless q.moduleLocationChecked do return some .importExpression
  | .expr e@(.metaProperty ..) =>
    if newTarget && isNewTarget e then return some (.other "CoreJSNewTarget")
    unless (q.moduleLocationChecked && isImportMeta e) || (q.loweredNewTarget && isNewTarget e && owned) do
      return some .metaProperty
  | .privateName name =>
    if q.checkPrivateNames && !q.privates.contains name then return some (.other "PrivateIdentifier")
  | .expr e =>
    if isDirectEval e then return some (.other "direct eval")
  | _ => pure ()
  let children := n.children
  let childCtor (child : Node) (index : Nat) : CtorState :=
    match n, ctor with
    | .expr (.class_ c), _ | .stmt (.declaration (.class_ c)), _ =>
      if c.superClass.isSome && child matches .classBody _ then .derivedClassBody else .none
    | .classBody _, .derivedClassBody => .derivedClassBody
    | .classMember (.method m), .derivedClassBody =>
      if m.kind == .constructor && !m.static && !(m.key matches .computed _) && child matches .expr (.function_ _) then
        .constructorFunction
      else .none
    -- The body comes first among a function's children.
    | .expr (.function_ _), .constructorFunction => if index == 0 then .constructorBody else .none
    | _, .constructorBody => if isFunctionNode n || isClassNode n then .none else .constructorBody
    | _, _ => .none
  let owned' :=
    if isClassNode n then false
    else if isFunctionNode n && !(n matches .expr (.arrow _)) then true
    else owned
  let mut index := 0
  for child in children do
    let (newTarget', derived') :=
      if child matches .expr (.arrow _) then (newTarget, derived)
      else if isFunctionNode child || isClassNode child then (false, false)
      else (newTarget, derived)
    let site' : SuperSite :=
      match n with
      | .expr (.member _) => if index == 0 then .memberObject else .other
      | .expr (.call .super ..) => if index + 1 == children.size then .callee else .other
      | _ => .other
    if let some kind := opaqueContext? q newTarget' derived' owned' (childCtor child index) site' child then
      return some kind
    index := index + 1
  return none

/-- Detached bodies require their source module and method context. When the entire statement is
retained, a direct super call within the body of its own derived constructor retains its class.
`superMembers` admits `super.x` and `super[k]` for a caller whose lowering gives each method
its home object. Direct eval can refer to cells absent from the static capture list in either case. -/
private def needsContext (n : Node) (privates : List String) (location : Option ModuleInput.Location) (absent : List String)
    (newTarget derived : Bool)
    (checkPrivateNames wholeUnit moduleLocationChecked superMembers loweredNewTarget : Bool) : Bool :=
  let query (wholeUnit moduleLocationChecked : Bool) : ContextQuery :=
    { checkPrivateNames, wholeUnit, moduleLocationChecked, retainedSuperMembers := superMembers, privates,
      loweredNewTarget, location, absent }
  (opaqueContext? (query false false) newTarget derived false .none .other n).isSome &&
    (!wholeUnit ||
      (opaqueContext? (query true moduleLocationChecked) newTarget derived false .none .other n).isSome)

/-- `newTarget` admits `new.target` for a caller that lowers every function owning one concretely.
`location` admits the location reads that lower concretely at that module path (`Lowering.location`). -/
def needsOpaqueContext (n : Node)
    (checkPrivateNames wholeUnit moduleLocationChecked superMembers newTarget : Bool := false)
    (location : Option ModuleInput.Location := none) (absent : List String := []) : Bool :=
  needsContext n [] location absent false false checkPrivateNames wholeUnit moduleLocationChecked superMembers newTarget

/-- LinkedInput numbers each callable by its original unit and lexical site and checks emitted syntax.
The scope resolver supplies references to cells outside the retained callable. `newTarget` and `derived` say
what `new.target` and `this` read in the function, as in `opaqueContext?`. -/
private def deferredFunction (privates : List String) (location : Option ModuleInput.Location) (absent : List String)
    (newTarget derived : Bool)
    (f : ESTree.Function)
    (kind : FuncKind) (name : DisplayName) (self : Bool) (arity : Nat) (reason : String)
    (checkPrivateNames := true) (scripted := false) : Except LoweringError Func := do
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
  let query : ContextQuery :=
    { checkPrivateNames, wholeUnit := false, moduleLocationChecked := false, retainedSuperMembers := true,
      privates, location, absent }
  if let some context := opaqueContext? query newTarget derived false .none .other node then
    let refusalReason := refusal s!"syntax requires lexical or module context ({context})"
    match context with
    | .importExpression => .error (.caused .unsupportedLinkedExpressionImport refusalReason)
    | .metaProperty => .error (.caused .unsupportedLinkedExpressionMeta refusalReason)
    | .other _ => throw refusalReason
  let some captures := f.opaqueCaptures | throw (refusal "missing capture list")
  let some site := f.site | throw (refusal "missing source unit")
  let privateCells := ((privateNamesIn node).filter privates.contains).eraseDups.map privateTable
  return .opaque name kind self arity site.unit site.part (captures.toList ++ privateCells)
      (if scripted then none else some reason)

/-- Each closure reads the selected arm's actual cells. Creating it does not
evaluate its argument. A spread still attempts iteration at the original argument position. -/
private def delayedSuperArguments (arm : Nat) (args : List Expr) :
    List Name × List Stmt × List Expr :=
  let wrapped :=
    args.zipIdx.map fun (arg, i) =>
      let slot := s!":super-argument:{arm}:{i}"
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

/-- Conservatively exclude suspension syntax, including in nested functions.
No call that reaches this body can require suspending its evaluation. -/
private def hasAsyncSuspension (n : Node) : Bool :=
  anyNode (fun
    | .expr (.await _) | .stmt (.forOf true ..) => true
    | _ => false) n

private def functionBodyNode : ESTree.FunctionBody → Node
  | .block stmts => .stmt (.block stmts)
  | .expression e => .ofExpr e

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
    match reference imports (scope.inFunction || scope.allowClassLocals) id profile with
    | .ok e => return e
    | .error why =>
      if scope.deferFieldGlobals && id.binding == some .global then
        return .prim (.opaqueAmbientRef (← liftStringError (ESTreeName.identifier id))) []
      .error why
  | .this_ =>
    return if cx.derivedThis || cx.beforeSuper then .var derivedReceiverName else .this
  | .member m =>
    if let some key := cx.absent.find? (ModuleInput.isImportMetaKey · e) then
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
    let lower := linkedExprScoped cx scope (.fixed "")
    let (body, property) ←
      match chained with
      | .member outer =>
        if !outer.optional then
          match outer.object with
          | base@(.call _ _ true) => pure (base, some (← memberKey cx.privates lower outer))
          | _ => pure (chained, none)
        else
          pure (chained, none)
      | _ => pure (chained, none)
    if let .call member arguments optionalCallee := body then
      let reason :=
        if optionalCallee then "unsupported optional call" else "unsupported optional chain"
      if optionalCallee && property.isNone then
        if let .identifier callee := member then
          unless [some ESTree.Resolution.module, some .nested, some .imported].contains callee.binding do
            throw reason
          let callee ← lower member
          let args ← arguments.toList.mapM (linkedArgument lower ∘ some)
          -- The identifier denotes a lexical cell. Reading it for the nullish
          -- test and again for the call executes no code; the call saves its
          -- callee before it evaluates any arguments.
          return .cond
            (.logical .or (.binary .strictEq callee .null) (.binary .strictEq callee .undef))
            .undef (.call callee args)
      let .member memberExpr := member | throw reason
      let optionalReceiver := memberExpr.optional
      if optionalCallee == optionalReceiver then
        throw reason
      if isSuperMember member then
        unless property.isNone do
          throw "unsupported continuation after an optional super call"
        return .callSuper (← memberKey cx.privates lower memberExpr)
            (← arguments.toList.mapM (linkedArgument lower ∘ some)) true
      let (base, key) ← linkedMember cx.privates lower memberExpr (allowOptional := optionalReceiver)
      let args ← arguments.toList.mapM (linkedArgument lower ∘ some)
      return if optionalCallee then .callOptionalCallee base key args property
        else .callOptionalReceiver base key args
    let .member memberExpr := body | throw "unsupported optional chain"
    if memberExpr.optional then
      let (base, key) ← linkedMember cx.privates lower memberExpr (allowOptional := true)
      return .getOptional base key
    let .member guarded := memberExpr.object | throw "unsupported optional chain"
    unless guarded.optional do
      throw "unsupported optional chain"
    let (base, key) ← linkedMember cx.privates lower guarded (allowOptional := true)
    return .getOptionalThen base key (← memberKey cx.privates lower memberExpr)
  | .assign op left rhs =>
    let lower := linkedExprScoped cx scope (.fixed "")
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
        return .callSuper (← memberKey cx.privates lower calleeMember) args false
      let (base, key) ← linkedMember cx.privates lower calleeMember
      return .callMethod base key args
    | .chain _ =>
      throw "unsupported optional chain as a template tag"
    | _ =>
      return .call (← lower callee) args
  | .template t =>
    linkedTemplate (linkedExprScoped cx scope (.fixed "")) t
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
          if profile.observesAmbient name || (profile.bindingType name).isSome then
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
      throw s!"unsupported linked binary operator {op.toString}"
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
    if ModuleInput.baseIndependentUrl e then
      -- Its `import.meta.url` contributes only the deployment origin, the same from every
      -- module (README premise), so moving the expression keeps its value.
      let #[.expr specifier, _] := arguments | throw "expected new URL(specifier, import.meta.url)"
      let constructor ←
        if profile.opaqueConstructor "URL" then pure (.prim (.opaqueConstructorRef "URL") []) else lower callee
      return .new constructor [← lower specifier, .host "import.meta.url origin"]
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
            return .unary .toString (← lower arg)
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
            false
      if ambientSymbolMember? callee == some "for" && !profile.readsBinding "Symbol" then
        -- Retain deferred arguments and their captures. Initialization stops at
        -- the opaque callee reference before it can evaluate an argument. A profile that
        -- reads the `Symbol` binding calls the member it reads (`symbolFor`).
        return .call (.prim (.opaqueAmbientMemberRef "Symbol" "for") [])
            (← args.mapM (linkedArgument lower ∘ some))
      let (base, key) ← linkedMember cx.privates lower calleeMember
      return .callMethod base key (← args.mapM (linkedArgument lower ∘ some))
    | .chain _ =>
      -- Parentheses preserve the selected property's Reference for the call.
      throw "unsupported optional chain as a call target"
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
  linkedExprScoped cx ⟨inFunction, false, false⟩ nameHint e
private partial def linkedFunction (cx : Lowering) (kind : FuncKind) (name : DisplayName) (self : Bool)
    (f : ESTree.Function) (declaration := false) : Except LoweringError Func := do
  match ← linkedFunctionParts cx kind name self f declaration with
  | .complete fn =>
    return fn
  | .objectBindings slots initializers body =>
    return .mk name kind self slots (initializers ++ body)
  | .defaults slots arity initializers body =>
    return .withDefaults name kind self slots arity (initializers ++ [.block body])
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
    needsContext node cx.privates cx.location cx.absent (inner prepared).newTarget (inner prepared).derivedThis true false false false false
  let async := f.async
  let parameters := f.params
  let tags := parameters.map patternType
  let arity :=
    (tags.toList.takeWhile fun t => t != "AssignmentPattern" && t != "RestElement").length
  let generator := f.generator
  if cx.profile == .nodeRecording && f.site.any (·.scripted) then
    if async || generator || needsContext prepared then
      throw "scripted callable requires unsupported invocation or lexical context"
    return .complete (← deferredFunction cx.privates cx.location cx.absent (inner prepared).newTarget (inner prepared).derivedThis f kind name self arity "scripted callable" (scripted := true))
  if generator then
    if async then
      return .complete
          (←
            deferredFunction cx.privates cx.location cx.absent (inner prepared).newTarget (inner prepared).derivedThis f .asyncGenerator name self arity
                "async generator invocation requires asynchronous suspension semantics")
    return .complete
        (← deferredFunction cx.privates cx.location cx.absent (inner prepared).newTarget (inner prepared).derivedThis f .generator name self arity "generator invocation requires suspension semantics")
  if async then
    let asyncKind := if arrow then FuncKind.asyncArrow else FuncKind.asyncFn
    if (arrow || (kind == .normal && declaration)) && tags.all (· == "Identifier") && !needsContext prepared then
      if !hasAsyncSuspension (functionBodyNode f.body) then
        let params ← parameters.toList.mapM fun param => do
          let id ← liftStringError (patternIdentifier param)
          liftStringError (localBinding id)
        if params.Nodup then
          let lowered :=
            match f.body with
            | .block stmts => linkedBlockBody (inner prepared) .function stmts (allowFunctions := true)
            | .expression e =>
              if arrow then (linkedExpr (inner prepared) true (.fixed "") e).map fun result => [.ret result]
              else .error (.unclassified "expected an async function body block")
          if let .ok stmts := lowered then
            let functions := (funDecls stmts).map Func.name
            if functions.Nodup &&
                !functions.any (fun x => params.contains x || (varNamesOf stmts).contains x) then
              return .complete (.mk name asyncKind self params stmts)
    return .complete (← deferredFunction cx.privates cx.location cx.absent (inner prepared).newTarget (inner prepared).derivedThis f asyncKind name self arity "async invocation requires Promise semantics")
  -- An ordinary function reads its own `new.target` from here on.
  let cxf := inner true
  let deferPattern := deferredFunction cx.privates cx.location cx.absent (inner true).newTarget (inner true).derivedThis f kind name self arity (checkPrivateNames := true)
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
          deferredFunction cx.privates cx.location cx.absent (inner true).newTarget (inner true).derivedThis f kind name self arity reason.reason (checkPrivateNames :=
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
    if bodyVars.any reads.contains then
      throw "body var overlaps default parameters or their references"
    return .defaults slots.toList arity initializers.toList stmts
  -- Static keys and identifier targets have no parameter expressions. The reads
  -- run before the body, using the same mutable cells as any body var redeclarations.
  if let some restName := rest then
    return .complete (.withRest name kind self slots.toList restName (initializers.toList ++ stmts))
  if initializers.isEmpty then
    return .complete (.mk name kind self slots.toList stmts)
  return .objectBindings slots.toList initializers.toList stmts
/-- `cx` is the constructor's context with `beforeSuper` set. -/
private partial def linkedBeforeSuper (cx : Lowering) (statements : List ESTree.Stmt) :
    Except LoweringError (List Stmt) := do
  let mut before := #[]
  for stmt in statements do
    match stmt with
    | .declaration (.variable d) =>
      liftStringError (checkBeforeSuper true true false (.stmt stmt))
      for v in d.declarations do
        before := before ++ (← linkedPrefixDeclarator (linkedExpr cx true) d.kind v before.size)
    | .expression e _ =>
      liftStringError (checkBeforeSuper true true false (.ofExpr e))
      before := before.push (.expr (← linkedExpr cx true (.fixed "") e))
    | _ =>
      -- Any other statement runs to completion or throws before the superclass call; a
      -- non-normal completion makes the derived constructor's evaluation unknown.
      liftStringError (checkBeforeSuper true true false (.stmt stmt))
      before := before.push (← linkedStatement cx .function stmt)
  return before.toList
private partial def linkedSuperArguments (cx : Lowering) (rawArgs : Array ESTree.Element) :
    Except LoweringError (List Expr) :=
  rawArgs.toList.mapM fun arg => do
    liftStringError (checkBeforeSuper true true false (.ofElement arg))
    linkedArgument (linkedExpr cx true (.fixed "")) (some arg)
private partial def linkedSuperArm (cx : Lowering) (arm : Nat) (statements : List ESTree.Stmt)
    (args : Array ESTree.Element) : Except LoweringError (List Name × Stmt × List Expr) := do
  let before ← linkedBeforeSuper cx statements
  let args ← linkedSuperArguments cx args
  let (slots, assign, delayed) := delayedSuperArguments arm args
  return (slots, .block (before ++ assign), delayed)
/-- Split a derived constructor around the superclass call. The prefix and
the remaining function body run with the same parameter and local cells. -/
private partial def linkedDerivedConstructor (cx : Lowering) (name : DisplayName) (fn : ESTree.Function) :
    Except LoweringError (List Stmt × SuperCall × Func) := do
  let cxs := { cx.ordinaryFunction true with beforeSuper := true }
  for param in fn.params do
    let (target, fallback) := splitBindingDefault param
    if let some e := fallback then
      liftStringError (checkBeforeSuper false false false (.ofExpr e))
    match target with
    | .object props =>
      for (_, propertyDefault) in ← liftStringError (objectParameterBindings props) do
        if let some e := propertyDefault then
          liftStringError (checkBeforeSuper false false false (.ofExpr e))
    | .rest argument =>
      discard <| liftStringError (patternIdentifier argument >>= localBinding)
    | _ =>
      discard <| liftStringError (patternIdentifier target >>= localBinding)
  let .block statements := fn.body | throw "expected a constructor body block"
  let (prefixStmts, remaining) :=
    statements.toList.span fun stmt => (directSuper? stmt).isNone && (conditionalSuper? stmt).isNone
  let first :: tail := remaining | throw "expected a direct super call"
  let (before, args, stmts) ←
    if let some (commaPrefix, rawArgs, rest) := directSuper? first then
      do
        let before ← linkedBeforeSuper cxs (prefixStmts ++ commaPrefix)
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
        pure (before, args, rest.toList ++ tail)
    else if let some (test, (yesPrefix, yesCall), (noPrefix, noCall)) :=
      conditionalSuper? first then
      do
        let before ← linkedBeforeSuper cxs prefixStmts
        liftStringError (checkBeforeSuper true true false (.ofExpr test))
        let test ← linkedExpr cxs true (.fixed "") test
        let (yesSlots, yes, yesArgs) ← linkedSuperArm cxs 0 yesPrefix yesCall
        let (noSlots, no, noArgs) ← linkedSuperArm cxs 1 noPrefix noCall
        let choice := ":super-branch"
        let declareSlots := (yesSlots ++ noSlots).map fun slot => Stmt.decl .let_ slot .undef
        let testChoice := Stmt.decl .const choice (.cond test (.bool true) (.bool false))
        let branch := Stmt.ite (.var choice) yes no
        pure
            (before ++ declareSlots ++ [testChoice, branch],
              SuperCall.conditional choice yesArgs noArgs, tail)
    else
      throw "expected a direct super call"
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
    return (initializers ++ before, args, .mk name .classCtor false slots body)
  | .complete body =>
    -- An opaque body may depend on the derived constructor's home object or new.target.
    if let some (_, _, _, why) := body.opaqueBody then
      throw (why.getD "unsupported derived constructor body")
    checkFunctionOverlap body.body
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
    return (initializers ++ before, args, .withDefaults name .classCtor false slots arity body)
  /-- Class elements with default or explicit derived constructors. -/
  private partial def linkedClassScoped (cx : Lowering) (scope : LinkedExprScope) (hint : DisplayName)
      (c : ESTree.Class) (deferInstanceGlobals := false) : Except LoweringError Expr := do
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
            linkedExprScoped cxm
              { classScope with deferFieldGlobals := deferInstanceGlobals && !static } (.fixed key) v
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
/-- A declaration with trailing object rest saves its source once, binds the
selected properties in order, then copies the remaining enumerable own properties.
Only statically known string exclusions can use the object-spread evaluator. -/
private partial def linkedRestDeclarator (lower : DisplayName → ESTree.Expr → Except LoweringError Expr)
    (binder : ESTree.Identifier → Except String Name) (named : ESTree.Identifier → Name → DisplayName)
    (kind : ESTree.VariableKind) (d : ESTree.VariableDeclarator) (saved : Name) :
    Except LoweringError (Array Stmt) := do
  let .object props := d.id | throw "expected an object rest declarator"
  let some (.rest tail) := props.back? | throw "expected a trailing object rest binding"
  let rest ← liftStringError (linkedPatternIdentifier binder tail)
  let bindings ← props.pop.toList.mapM (linkedBindingProperty lower binder named)
  let excluded ← bindings.mapM fun (key, _) => do
    let .str key := key | throw "unsupported computed object rest exclusion"
    let some key := key.toString? | throw "object rest exclusion contains an isolated UTF-16 surrogate"
    return key
  let some init := d.init | throw "binding pattern declaration needs an initializer"
  let kind ← liftStringError (parseDeclKind kind)
  return #[.decl .const saved (← lower (.fixed "") init), .bind kind (.object bindings) (.var saved),
      .decl kind rest (.obj [.spread (.var saved) excluded])]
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
instantiation hoists its vars, and block instantiation creates its lexical bindings. -/
private partial def linkedBlockBody (cx : Lowering) (scope : LinkedScope) (stmts : Array ESTree.Stmt)
    (allowFunctions := false) : Except LoweringError (List Stmt) := do
  let mut result := #[]
  for stmt in stmts do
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
/-- Select a case against the saved discriminant. A selected branch contains
the following consequents up to an unconditional exit, not their tests.
The existing statement-list evaluator advances only on normal completion.
Direct case lexical declarations still need the shared switch scope, so this
fragment accepts only vars and ordinary statements (including nested blocks). -/
private partial def linkedSwitch (cx : Lowering) (scope : LinkedScope) (discriminant : ESTree.Expr)
    (cases : Array ESTree.SwitchCase) : Except LoweringError Stmt := do
  let lower := linkedExpr cx true (.fixed "")
  let discriminant ← lower discriminant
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
      let classScope : LinkedExprScope := ⟨scope == .function, false, false⟩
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
          let target ← linkedIdentifierTarget cx ⟨true, false, false⟩ id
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
        let target ← linkedTarget cx ⟨true, false, false⟩ (lower (.fixed "")) p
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

/-- Pieces of an ordinary async declaration at a single discarded primitive
await. The combined function body is used for one scope instantiation. -/
structure PrimitiveAwaitParts where
  scope : Func
  before : List Stmt
  operand : Expr
  after : List Stmt

private def discardedAwait? : ESTree.Stmt → Option ESTree.Expr
  | .expression (.await argument) _ => some argument
  | _ => none

/-- The context of a model-only cut: the empty host profile, no imports. -/
private def cutLowering : Lowering :=
  { profile := .empty, imports := [], declaring := {} }

/-- A model-only cut, for a top-level expression statement within the async
body. The ordinary linked lowerer still retains the original deferred closure. -/
def primitiveAwaitParts (s : ESTree.Stmt) : Except String PrimitiveAwaitParts := do
  let .declaration (.function_ f) := s | throw "await cut requires an ordinary async declaration"
  unless f.async && !f.generator && !needsOpaqueContext (.stmt s) (checkPrivateNames := true) do
    throw "await cut requires an ordinary async declaration"
  let some id := f.id | throw "expected an identifier"
  let name ← moduleBinding id
  let params ← f.params.toList.mapM (patternIdentifier · >>= localBinding)
  unless params.Nodup do
    throw "duplicate async parameter"
  let .block stmts := f.body | throw "expected an async body block"
  let stmts := stmts.toList
  let lead := stmts.takeWhile fun s => (discardedAwait? s).isNone
  let cut :: tail := stmts.drop lead.length | throw "expected a discarded await"
  let some operand := discardedAwait? cut | throw "expected a discarded await"
  if (lead.map Node.stmt ++ Node.ofExpr operand :: tail.map Node.stmt).any hasAsyncSuspension then
    throw "only one discarded await is supported"
  let lower (ss : List ESTree.Stmt) :=
    (linkedBlockBody cutLowering .function ss.toArray (allowFunctions := true)).mapError LoweringError.reason
  let before ← lower lead
  let after ← lower tail
  let operand ← (linkedExpr cutLowering true (.fixed "") operand).mapError LoweringError.reason
  let combined := before ++ .expr operand :: after
  let functions := (funDecls combined).map Func.name
  unless
    functions.Nodup &&
      !functions.any (fun x => params.contains x || (varNamesOf combined).contains x) do
    throw "async function declaration overlaps another binding"
  return ⟨.mk (.fixed name) .asyncFn false params combined, before, operand, after⟩

/-- The return-await form stores the fulfilled primitive in this internal
lexical slot. No source identifier can refer to it. -/
def methodAwaitResult : Name := ":await:method-result"

private def methodAwait? : ESTree.Stmt → Option (ESTree.Expr × Bool)
  | .expression (.await argument) _ => some (argument, false)
  | .return_ (some (.await argument)) => some (argument, true)
  | _ => none

/-- Lower one await cut of a normal method supplied by the public method
decoder. Use the empty host profile, including for the await operand. -/
def primitiveMethodAwaitParts (name : Name) (f : ESTree.Function) :
    Except String (PrimitiveAwaitParts × Option Name) := do
  unless f.async && !f.generator && !needsOpaqueContext (.expr (.function_ f)) (checkPrivateNames := true) do
    throw "await cut requires a normal async method"
  let params ← f.params.toList.mapM (patternIdentifier · >>= localBinding)
  unless params.Nodup do throw "duplicate async method parameter"
  let .block stmts := f.body | throw "expected an async method body block"
  let stmts := stmts.toList
  let lead := stmts.takeWhile fun stmt => (methodAwait? stmt).isNone
  let cut :: tail := stmts.drop lead.length | throw "expected a method await"
  let some (operand, returns) := methodAwait? cut | throw "expected a method await"
  if (lead.map Node.stmt ++ Node.ofExpr operand :: tail.map Node.stmt).any hasAsyncSuspension ||
      (returns && !tail.isEmpty) then
    throw "expected one discarded await or a final return-await"
  let lower (ss : List ESTree.Stmt) :=
    (linkedBlockBody cutLowering .function ss.toArray (allowFunctions := true)).mapError LoweringError.reason
  let before ← lower lead
  let expr ← (linkedExpr cutLowering true (.fixed "") operand).mapError
    fun error => "async method await operand: " ++ error.reason
  let after ← lower tail
  let (cutStmt, resume, result) :=
    if returns then
      (.decl .const methodAwaitResult expr, [.ret (.var methodAwaitResult)], some methodAwaitResult)
    else (.expr expr, after, none)
  let combined := before ++ cutStmt :: resume
  let functions := (funDecls combined).map Func.name
  unless functions.Nodup &&
      !functions.any (fun x => params.contains x || (varNamesOf combined).contains x) do
    throw "async method body declarations overlap another binding"
  return (⟨.mk (.fixed name) .asyncFn false params combined, before, expr, resume⟩, result)

/-- Lower one module declaration and list its declared names in binding order.
Function declarations initialize their cells at link time. `location` is as for `Lowering.location`. -/
def linkedDeclaration (imports : List Name) (declaring : Std.HashMap Name Nat) (d : ESTree.Declaration)
    (profile : HostProfile := .empty) (location : Option ModuleInput.Location := none)
    (absent : List String := []) : Except LoweringError (List Name × Stmt) := do
  (validateLabelTargets [] (.ofDeclaration d)).mapError LoweringError.unclassified
  let cx : Lowering := { profile, imports, declaring, location, absent }
  match d with
  | .function_ f =>
    let some id := f.id | throw "expected an identifier"
    let name ← liftStringError (moduleBinding id)
    return ([name], .funDecl (← linkedFunction cx .normal (cx.bindingName id name) false f (declaration := true)))
  | .class_ c =>
    let some id := c.id | throw "expected an identifier"
    let name ← liftStringError (moduleBinding id)
    return ([name], .decl .let_ name (← linkedClassScoped cx ⟨false, false, false⟩ (cx.bindingName id name) c))
  | .variable v =>
    let #[d] := v.declarations | throw "expected a single declarator"
    linkedDeclarator (linkedExpr cx false) moduleBinding cx.bindingName v.kind d

/-- Construction-only lowering of a named base class. Keys are names, and
every member is an instance member. Ambient references in field bodies retain
their ordinary lookup position, but refuse if evaluation reaches them. This
entry is separate from the strict linked decoder. -/
def linkedDeferredInstanceClass (imports : List Name) (declaring : Std.HashMap Name Nat) (s : ESTree.Stmt) :
    Except String Stmt := do
  let .declaration (.class_ c) := s | throw "expected a class declaration"
  if c.superClass.isSome then throw "class heritage is eager"
  let some id := c.id | throw "expected an identifier"
  let name ← moduleBinding id
  for member in c.body do
    let (key, static) ←
      match member with
      | .staticBlock _ => throw "class block is eager"
      | .method m => pure (m.key, m.static)
      | .property p => pure (p.key, p.static)
    if static then throw "static class member is outside the deferred fragment"
    if key matches .computed _ then throw "computed class key is eager"
    unless key matches .identifier _ do
      throw "expected a public identifier class key"
  let cx : Lowering := { profile := .empty, imports, declaring }
  return .decl .let_ name
    (← (linkedClassScoped cx ⟨false, false, false⟩ (cx.bindingName id name) c true).mapError
      LoweringError.reason)

/-- `export default …`: the binding the module exports as `default`, and its declaration. A named
function or class keeps its binding. Otherwise the binding is `default`, a reserved word that no
source identifier can name: an anonymous function is hoisted, an anonymous class and an expression
are initialized where they stand, and an anonymous definition is named `default`. -/
def linkedDefaultExport (imports : List Name) (declaring : Std.HashMap Name Nat) (d : ESTree.DefaultExport)
    (profile : HostProfile := .empty) (location : Option ModuleInput.Location := none)
    (absent : List String := []) : Except LoweringError (Name × Stmt) := do
  let cx : Lowering := { profile, imports, declaring, location, absent }
  match d with
  | .function_ f =>
    if f.id.isSome then
      let ([name], s) ← linkedDeclaration imports declaring (.function_ f) profile location absent
        | throw "expected one default binding"
      return (name, s)
    return ("default", .funDecl (← linkedFunction cx .normal (.fixed "default") false f (declaration := true)))
  | .class_ c =>
    if c.id.isSome then
      let ([name], s) ← linkedDeclaration imports declaring (.class_ c) profile location absent
        | throw "expected one default binding"
      return (name, s)
    return ("default", .decl .let_ "default" (← linkedClassScoped cx ⟨false, false, false⟩ (.fixed "default") c))
  | .expression e =>
    return ("default", .decl .const "default" (← linkedExpr cx false (.fixed "default") e))

/-- A top-level executable statement of the linked fragment. `location` is as for `Lowering.location`. -/
def linkedUnit (imports : List Name) (declaring : Std.HashMap Name Nat) (s : ESTree.Stmt)
    (profile : HostProfile := .empty) (location : Option ModuleInput.Location := none)
    (absent : List String := []) : Except LoweringError Stmt := do
  (validateLabelTargets [] (.stmt s)).mapError LoweringError.unclassified
  if let .declaration d := s then
    return (← linkedDeclaration imports declaring d profile location absent).2
  linkedStatement { profile, imports, declaring, location, absent } .module s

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
