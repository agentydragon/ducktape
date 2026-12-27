module

public import ESTree.Syntax

import Std.Data.HashMap
import Std.Data.HashSet

public section

/-!
# Lexical annotations for the experimental JavaScript frontend

The input is the parser's unannotated module. Reserve declarations before resolving uses so a
reference has the same identity before and after its declaration. A function's parameter
initializers see its parameters and the enclosing scopes. Its body also sees the declarations
in the function body, including `var` hoisted out of nested statements.

The output follows the all-imports-external mode of `estree/acorn/scope_metadata.mjs`.
-/

namespace NativeJS

open ESTree

structure ResolvedProgram where
  program : Program
  writtenImports : Array String

private inductive BindingKind where
  | lexical
  | hoisted
  | parameter
  | separateParameter
  | simpleCatchParameter
  | moduleClassSelf
  | imported
  | arguments
  deriving BEq

private structure Binding where
  kind : BindingKind
  resolution : Resolution
  serial : Nat
  /-- Number of enclosing function scopes at the binding's definition. -/
  functionDepth : Nat

private abbrev Scope := Std.HashMap String Binding

private inductive PrivateMemberKind where
  | getter
  | setter
  | complete
  deriving BEq

private abbrev PrivateScope := Std.HashMap String (Bool × PrivateMemberKind)

private structure Environment where
  scopes : List Scope
  /-- Nearest module, function body or class static block. -/
  variableScope : Scope
  /-- Number of lexical scopes between the current scope and the variable scope. -/
  variableScopeDistance : Nat := 0
  privateScopes : List PrivateScope := []

private def Environment.enter (env : Environment) (scope : Scope) : Environment :=
  { env with scopes := scope :: env.scopes, variableScopeDistance := env.variableScopeDistance + 1 }

private def Environment.enterVariables (env : Environment) (scope : Scope) : Environment :=
  { env with scopes := scope :: env.scopes, variableScope := scope, variableScopeDistance := 0 }

private def Environment.current (env : Environment) : Scope :=
  env.scopes.headD {}

private def Environment.lookup (env : Environment) (name : String) : Option Binding :=
  env.scopes.findSome? fun scope => scope[name]?

private structure Captures where
  seen : Std.HashSet String := {}
  names : Array String := #[]

private def Captures.add (captures : Captures) (name : String) : Captures :=
  if captures.seen.contains name then captures
  else ⟨captures.seen.insert name, captures.names.push name⟩

/-- Each use retains its own enclosing scopes. A var declaration can also conflict
with intervening lexical declarations even when it performs no write. -/
structure RenameSite where
  name : String
  captures : String → Bool
  writesCatch : Bool := false

private structure ResolveState where
  renameSites : Option (Array RenameSite) := none
  nextSerial : Nat := 0
  binderNumbers : Std.HashMap Nat Nat := {}
  captures : Array Captures := #[]
  written : Std.HashSet String := {}

private abbrev Resolver := StateT ResolveState (Except String)

private def reserve (scope : Scope) (resolution : Resolution) (kind : BindingKind)
    (id : Identifier) : Resolver Scope := do
  if kind != .arguments && (id.name == "arguments" || id.name == "eval") then
    throw s!"invalid binding name in JavaScript module: {id.name}"
  if let some existing := scope[id.name]? then
    if kind == .hoisted && existing.kind == .separateParameter then
      throw s!"unsupported separate parameter and body bindings: {id.name}"
    if kind == .hoisted && (existing.kind == .hoisted || existing.kind == .parameter) then
      return scope
    throw s!"duplicate binding in JavaScript scope: {id.name}"
  let state ← get
  modify fun state => { state with nextSerial := state.nextSerial + 1 }
  return scope.insert id.name ⟨kind, resolution, state.nextSerial, state.captures.size⟩

/-- Parameter expressions create a separate variable environment for the entire body.
A computed binding key can capture a parameter just like a default initializer. -/
private partial def parameterExpression : Pattern → Bool
  | .assign .. => true
  | .rest argument => parameterExpression argument
  | .object properties => properties.any fun
    | .property (.computed _) _ _ => true
    | .property _ value _ | .rest value => parameterExpression value
  | .array elements => elements.any fun element => element.any parameterExpression
  | .identifier _ | .member _ => false

private partial def foldPatternBindings {α : Type} (add : α → Identifier → Resolver α)
    (acc : α) : Pattern → Resolver α
  | .identifier id => add acc id
  | .rest argument | .assign argument _ => foldPatternBindings add acc argument
  | .object properties => properties.foldlM (init := acc) fun acc property =>
    match property with
    | .property _ value _ | .rest value => foldPatternBindings add acc value
  | .array elements => elements.foldlM (init := acc) fun acc element =>
    match element with
    | some pattern => foldPatternBindings add acc pattern
    | none => pure acc
  | .member _ => throw "member access cannot introduce a binding"

private def foldVariableBindings {α : Type} (add : α → Identifier → Resolver α)
    (acc : α) (d : VariableDeclaration) : Resolver α :=
  d.declarations.foldlM (init := acc) fun acc v => foldPatternBindings add acc v.id

private def reservePattern (resolution : Resolution) (kind : BindingKind) :
    Scope → Pattern → Resolver Scope :=
  foldPatternBindings fun scope => reserve scope resolution kind

private def reserveVariables (resolution : Resolution) (kind : BindingKind) (scope : Scope)
    (d : VariableDeclaration) : Resolver Scope :=
  foldVariableBindings (fun scope => reserve scope resolution kind) scope d

private def reserveName (resolution : Resolution) (kind : BindingKind) (scope : Scope)
    (id : Option Identifier) : Resolver Scope :=
  match id with
  | some id => reserve scope resolution kind id
  | none => pure scope

private def reserveDeclaration (resolution : Resolution) (functionKind : BindingKind)
    (scope : Scope) : Declaration → Resolver Scope
  | .variable d =>
    if d.kind == .var then pure scope
    else reserveVariables resolution .lexical scope d
  | .function_ f => reserveName resolution functionKind scope f.id
  | .class_ c => reserveName resolution .lexical scope c.id

private def reserveDirect (resolution : Resolution) (functionKind : BindingKind) (scope : Scope)
    (body : Array Stmt) : Resolver Scope :=
  body.foldlM (init := scope) fun scope stmt =>
    match stmt with
    | .declaration d => reserveDeclaration resolution functionKind scope d
    | _ => pure scope

private def reserveVar (resolution : Resolution) (scope : Scope) (d : VariableDeclaration) :
    Resolver Scope :=
  if d.kind == .var then reserveVariables resolution .hoisted scope d else pure scope

/-- Collect `var` in the current variable scope, through the intervening lexical scopes. -/
private partial def reserveHoisted (resolution : Resolution) (scope : Scope) :
    Stmt → Resolver Scope
  | .declaration (.variable d) => reserveVar resolution scope d
  | .block body => body.foldlM (reserveHoisted resolution) scope
  | .labeled _ body | .while_ _ body | .doWhile body _ => reserveHoisted resolution scope body
  | .if_ _ consequent alternate => do
    let scope ← reserveHoisted resolution scope consequent
    match alternate with
    | some stmt => reserveHoisted resolution scope stmt
    | none => pure scope
  | .switch _ cases => cases.foldlM (init := scope) fun scope c =>
    c.consequent.foldlM (reserveHoisted resolution) scope
  | .try_ block handler finalizer => do
    let scope ← block.foldlM (reserveHoisted resolution) scope
    let scope ← (handler.map (·.body)).getD #[] |>.foldlM (reserveHoisted resolution) scope
    (finalizer.getD #[]).foldlM (reserveHoisted resolution) scope
  | .for_ init _ _ body => do
    let scope ← match init with
      | some (.variable d) => reserveVar resolution scope d
      | _ => pure scope
    reserveHoisted resolution scope body
  | .forIn left _ body | .forOf _ left _ body => do
    let scope ← match left with
      | .variable d => reserveVar resolution scope d
      | .pattern _ => pure scope
    reserveHoisted resolution scope body
  | .expression .. | .empty | .debugger | .declaration (.function_ _) |
    .declaration (.class_ _) | .return_ _ | .break_ _ | .continue_ _ | .throw _ => pure scope
  | .unknown type .. => throw s!"cannot resolve statement of type {type}"

private def variableBodyScope (kind : BindingKind) (initial : Scope) (body : Array Stmt) :
    Resolver Scope := do
  let scope ← reserveDirect .nested kind initial body
  body.foldlM (reserveHoisted .nested) scope

private def importLocalName : ImportSpecifier → Identifier
  | .default id | .namespace id | .named _ id => id

private abbrev ExportNames := Std.HashSet String

private def addExport (exports : ExportNames) (name : String) : Resolver ExportNames := do
  if exports.contains name then throw s!"duplicate exported name: {name}"
  return exports.insert name

private def addExportName (exports : ExportNames) : ModuleExportName → Resolver ExportNames
  | .identifier id => addExport exports id.name
  | .string lit => do
    let some name := lit.string? | throw "exported name must be a well-formed string"
    addExport exports name

private def declarationExports (exports : ExportNames) : Declaration → Resolver ExportNames
  | .variable d => foldVariableBindings (fun exports id => addExport exports id.name) exports d
  | .function_ f =>
    match f.id with
    | some id => addExport exports id.name
    | none => pure exports
  | .class_ c =>
    match c.id with
    | some id => addExport exports id.name
    | none => pure exports

private def checkExports (body : Array TopLevel) : Resolver Unit := do
  let _ ← body.foldlM (init := {}) fun exports top =>
    match top.item with
    | .exportDefault _ => addExport exports "default"
    | .exportAll { exported := some name, .. } => addExportName exports name
    | .exportNamed d => do
      let exports ← match d.declaration with
        | some declaration => declarationExports exports declaration
        | none => pure exports
      d.specifiers.foldlM (init := exports) fun exports spec => addExportName exports spec.exported
    | .exportAll _ | .import_ _ | .statement _ => pure exports

private def moduleScope (body : Array TopLevel) : Resolver Scope := do
  let scope ← body.foldlM (init := {}) fun scope top =>
    match top.item with
    | .statement (.declaration d) => reserveDeclaration .module .lexical scope d
    | .import_ d => d.specifiers.foldlM (init := scope) fun scope spec =>
      reserve scope .imported .imported (importLocalName spec)
    | .exportNamed { declaration := some d, .. } => reserveDeclaration .module .lexical scope d
    | .exportDefault (.function_ f) => reserveName .module .lexical scope f.id
    | .exportDefault (.class_ c) => reserveName .module .lexical scope c.id
    | _ => pure scope
  body.foldlM (init := scope) fun scope top =>
    match top.item with
    | .statement stmt => reserveHoisted .module scope stmt
    | .exportNamed { declaration := some (.variable d), .. } => reserveVar .module scope d
    | _ => pure scope

private def annotate (id : Identifier) (binding : Binding) (declaration : Bool) :
    Resolver Identifier := do
  let binder ← if binding.resolution == .nested then do
    let state ← get
    if let some number := state.binderNumbers[binding.serial]? then
      pure (some number)
    else
      let number := state.binderNumbers.size
      modify fun state => { state with binderNumbers := state.binderNumbers.insert binding.serial number }
      pure (some number)
    else pure none
  return { id with
    binding := some binding.resolution, binder, declares := declaration && binding.resolution == .module }

private def declare (scope : Scope) (id : Identifier) : Resolver Identifier :=
  match scope[id.name]? with
  | some binding => annotate id binding true
  | none => throw s!"missing declaration in JavaScript scope: {id.name}"

private def recordSite (site : RenameSite) : Resolver Unit :=
  modify fun state => { state with renameSites := state.renameSites.map (·.push site) }

private def declareVar (env : Environment) (writes : Bool) (id : Identifier) : Resolver Identifier := do
  for scope in env.scopes.take env.variableScopeDistance do
    if let some binding := scope[id.name]? then
      -- JavaScript permits a var to repeat the name of a simple catch parameter.
      if binding.kind != .simpleCatchParameter then
        throw s!"var declaration conflicts with lexical binding: {id.name}"
  let declared ← declare env.variableScope id
  if declared.declares && env.variableScopeDistance > 0 && (← get).renameSites.isSome then
    let scopes := env.scopes.take env.variableScopeDistance
    recordSite {
      name := id.name
      captures := fun dest => scopes.any fun scope =>
        scope[dest]?.any fun b => writes || b.kind != .simpleCatchParameter
      writesCatch := writes && scopes.any (·.contains id.name) }
  return declared

private def reference (env : Environment) (write : Bool) (id : Identifier) :
    Resolver Identifier := do
  if write && (id.name == "arguments" || id.name == "eval") then
    throw s!"invalid assignment target in JavaScript module: {id.name}"
  match env.lookup id.name with
  | none => return { id with binding := some .global, binder := none, declares := false }
  | some binding =>
    if (binding.resolution == .module || binding.kind == .moduleClassSelf) && (← get).renameSites.isSome then
      recordSite { name := id.name, captures := fun dest => (env.lookup dest).any (·.resolution == .nested) }
    modify fun state =>
      let captures := (List.range' binding.functionDepth (state.captures.size - binding.functionDepth)).foldl
        (fun captures i => captures.modify i (·.add id.name)) state.captures
      let written := if write && binding.resolution == .imported then state.written.insert id.name
        else state.written
      { state with captures, written }
    annotate id binding false

private def checkPrivateName (env : Environment) (name : String) : Resolver Unit :=
  unless env.privateScopes.any (·.contains name) do
    throw s!"private name #{name} is not declared in an enclosing class"

private def reservePrivate (scope : PrivateScope) (key : PropertyKey) (static : Bool)
    (kind : PrivateMemberKind) : Resolver PrivateScope := do
  let .privateName name := key | return scope
  if name == "constructor" then throw "a class cannot declare the private name #constructor"
  if let some (oldStatic, oldKind) := scope[name]? then
    let accessorPair := (oldKind == .getter && kind == .setter) || (oldKind == .setter && kind == .getter)
    if oldStatic != static || !accessorPair then
      throw s!"duplicate private name in JavaScript class: #{name}"
    return scope.insert name (static, .complete)
  return scope.insert name (static, kind)

private def classPrivateScope (body : Array ClassMember) : Resolver PrivateScope :=
  body.foldlM (init := {}) fun scope member =>
    match member with
    | .property p => reservePrivate scope p.key p.static .complete
    | .method m =>
      let kind := match m.kind with
        | .get => .getter
        | .set => .setter
        | .method | .constructor => .complete
      reservePrivate scope m.key m.static kind
    | .staticBlock _ => pure scope

private inductive PatternRole where
  | declaration (scope : Scope)
  | varDeclaration (writes : Bool)
  | assignment

private inductive FunctionRole where
  | declaration
  | expression
  | arrow
  deriving BEq

private def Property.isProtoSetter (p : Property) : Bool :=
  !p.shorthand && !p.method && p.kind == .init &&
    match p.key with
    | .identifier id => id.name == "__proto__"
    | .literal lit => lit.string? == some "__proto__"
    | .privateName _ | .computed _ => false

private def checkProtoSetters (members : Array ObjectMember) : Resolver Unit := do
  let mut seen := false
  for m in members do
    let .property p := m | continue
    if Property.isProtoSetter p then
      if seen then throw "duplicate __proto__ setter in object literal"
      seen := true

mutual

private partial def expr (env : Environment) : Expr → Resolver Expr
  | .identifier id => .identifier <$> reference env false id
  | .literal l => pure (.literal l)
  | .this_ => pure .this_
  | .super => pure .super
  | .array elements => .array <$> elements.mapM (·.mapM (element env))
  | .object members => do
    checkProtoSetters members
    .object <$> members.mapM (objectMember env)
  | .function_ f => .function_ <$> function env .expression f
  | .arrow f => .arrow <$> function env .arrow f
  | .class_ c => .class_ <$> class_ env false c
  | .template t => .template <$> templateLiteral env t
  | .taggedTemplate tag quasi => do
    let tag ← expr env tag
    return .taggedTemplate tag (← templateLiteral env quasi)
  | .member m => .member <$> member env m
  | .call (.identifier { name := "eval", .. }) .. =>
    throw "scope resolution does not support direct `eval`"
  | .call callee arguments optional => do
    let callee ← expr env callee
    return .call callee (← arguments.mapM (element env)) optional
  | .new callee arguments => do
    let callee ← expr env callee
    return .new callee (← arguments.mapM (element env))
  | .unary .delete (.identifier _) => throw "delete of an identifier is invalid in a JavaScript module"
  | .unary .delete (.member { property := .privateName _, .. }) |
    .unary .delete (.chain (.member { property := .privateName _, .. })) =>
    throw "delete of a private name is invalid in a JavaScript module"
  | .unary op argument => .unary op <$> expr env argument
  | .update op prefix_ argument => do
    let argument ← match argument with
      | .identifier id => .identifier <$> reference env true id
      | .member m => .member <$> member env m
      | _ => throw "expected an identifier or member access as an update target"
    return .update op prefix_ argument
  | .binary op left right => do
    let left ← expr env left
    return .binary op left (← expr env right)
  | .privateIn name right => do
    checkPrivateName env name
    return .privateIn name (← expr env right)
  | .logical op left right => do
    let left ← expr env left
    return .logical op left (← expr env right)
  | .assign op left right => do
    if op != .assign then
      match left with
      | .identifier _ | .member _ => pure ()
      | _ => throw "expected an identifier or member access as a compound assignment target"
    let left ← pattern env .assignment left
    return .assign op left (← expr env right)
  | .conditional test consequent alternate => do
    let test ← expr env test
    let consequent ← expr env consequent
    return .conditional test consequent (← expr env alternate)
  | .sequence expressions => .sequence <$> expressions.mapM (expr env)
  | .yield argument delegate => (.yield · delegate) <$> argument.mapM (expr env)
  | .await argument => .await <$> expr env argument
  | .chain expression => .chain <$> expr env expression
  | .importCall source options => do
    let source ← expr env source
    return .importCall source (← options.mapM (expr env))
  | .metaProperty meta_ property => pure (.metaProperty meta_ property)
  | .unknown type .. => throw s!"cannot resolve expression of type {type}"

private partial def element (env : Environment) : Element → Resolver Element
  | .expr e => .expr <$> expr env e
  | .spread e => .spread <$> expr env e

private partial def member (env : Environment) (m : MemberExpression) :
    Resolver MemberExpression := do
  let object ← expr env m.object
  let property ← match m.property with
    | .computed e => .computed <$> expr env e
    | .privateName name => do
      if let .super := object then throw "super cannot access a private name"
      checkPrivateName env name
      pure (.privateName name)
    | .identifier id => pure (.identifier id)
  return { m with object, property }

private partial def propertyKey (env : Environment) (classMember : Bool) : PropertyKey → Resolver PropertyKey
  | .computed e => .computed <$> expr env e
  | .privateName name =>
    if classMember then pure (.privateName name)
    else throw "a private name can only be declared as a class member"
  | key => pure key

private partial def objectMember (env : Environment) : ObjectMember → Resolver ObjectMember
  | .spread e => .spread <$> expr env e
  | .property p => do
    if p.shorthand then
      if let .assign .. := p.value then
        throw "a shorthand property default requires a destructuring pattern"
    let key ← propertyKey env false p.key
    return .property { p with key, value := ← expr env p.value }

private partial def templateLiteral (env : Environment) (t : TemplateLiteral) :
    Resolver TemplateLiteral := do
  return { t with expressions := ← t.expressions.mapM (expr env) }

private partial def function (env : Environment) (role : FunctionRole) (f : Function) :
    Resolver Function := do
  -- The named function expression's self binding is in a separate enclosing scope.
  -- Its function body captures this binding unless a local declaration shadows it.
  let (env, id) ← match role, f.id with
    | .expression, some id => do
      let scope ← reserve {} .nested .lexical id
      pure (env.enter scope, some (← declare scope id))
    | .declaration, some id => pure (env, some (← declare env.current id))
    | .arrow, some _ => throw "arrow function cannot declare a name"
    | _, none => pure (env, none)
  modify fun state => { state with captures := state.captures.push {} }
  let paramsScope ← if role == .arrow then pure {}
    else reserve {} .nested .arguments { name := "arguments" }
  let kind := if f.params.any parameterExpression then BindingKind.separateParameter else .parameter
  let paramsScope ← f.params.foldlM (reservePattern .nested kind) paramsScope
  let paramsEnv := env.enterVariables paramsScope
  let params ← f.params.mapM (pattern paramsEnv (.declaration paramsScope))
  let body ← match f.body with
    | .expression e => .expression <$> expr paramsEnv e
    | .block body => do
      let bodyScope ← variableBodyScope .hoisted paramsScope body
      .block <$> body.mapM (stmt (env.enterVariables bodyScope))
  let captures := (← get).captures
  let some current := captures.back? | throw "missing JavaScript function capture frame"
  modify fun state => { state with captures := state.captures.pop }
  return { f with id, params, body, opaqueCaptures := some current.names }

private partial def class_ (env : Environment) (isDeclaration : Bool) (c : Class) :
    Resolver Class := do
  let kind := if isDeclaration && env.scopes.length == 1 then BindingKind.moduleClassSelf else .lexical
  let scope ← reserveName .nested kind {} c.id
  let id ← c.id.mapM (declare (if isDeclaration then env.current else scope))
  let env := env.enter scope
  let superClass ← c.superClass.mapM (expr env)
  let privateScope ← classPrivateScope c.body
  let env := { env with privateScopes := privateScope :: env.privateScopes }
  let body ← c.body.mapM (classMember env)
  return { c with id, superClass, body }

private partial def classMember (env : Environment) : ClassMember → Resolver ClassMember
  | .method m => do
    let key ← propertyKey env true m.key
    return .method { m with key, value := ← function env .expression m.value }
  | .property p => do
    let key ← propertyKey env true p.key
    return .property { p with key, value := ← p.value.mapM (expr env) }
  | .staticBlock body => do
    let scope ← variableBodyScope .lexical {} body
    .staticBlock <$> body.mapM (stmt (env.enterVariables scope))

private partial def pattern (env : Environment) (role : PatternRole) : Pattern → Resolver Pattern
  | .identifier id => .identifier <$> match role with
    | .declaration scope => declare scope id
    | .varDeclaration writes => declareVar env writes id
    | .assignment => reference env true id
  | .object properties => .object <$> properties.mapM fun
    | .property key value shorthand => do
      let key ← propertyKey env false key
      return .property key (← pattern env role value) shorthand
    | .rest argument => .rest <$> pattern env role argument
  | .array elements => .array <$> elements.mapM (·.mapM (pattern env role))
  | .rest argument => .rest <$> pattern env role argument
  | .assign left right => do
    let left ← pattern env role left
    return .assign left (← expr env right)
  | .member m => match role with
    | .declaration _ | .varDeclaration _ => throw "member access cannot introduce a binding"
    | .assignment => .member <$> member env m

private partial def variableDeclaration (env : Environment) (d : VariableDeclaration)
    (iteration := false) : Resolver VariableDeclaration := do
  let declarations ← d.declarations.mapM fun v => do
    let role := if d.kind == .var then .varDeclaration (iteration || v.init.isSome) else .declaration env.current
    let id ← pattern env role v.id
    return { v with id, init := ← v.init.mapM (expr env) }
  return { d with declarations }

private partial def declaration (env : Environment) : Declaration → Resolver Declaration
  | .variable d => .variable <$> variableDeclaration env d
  | .function_ f => .function_ <$> function env .declaration f
  | .class_ c => .class_ <$> class_ env true c

private partial def block (env : Environment) (body : Array Stmt) : Resolver (Array Stmt) := do
  let scope ← reserveDirect .nested .lexical {} body
  body.mapM (stmt (env.enter scope))

private partial def stmt (env : Environment) : Stmt → Resolver Stmt
  | .expression e directive => (.expression · directive) <$> expr env e
  | .block body => .block <$> block env body
  | .empty => pure .empty
  | .debugger => pure .debugger
  | .declaration d => .declaration <$> declaration env d
  | .return_ argument => .return_ <$> argument.mapM (expr env)
  | .labeled label body => .labeled label <$> stmt env body
  | .break_ label => pure (.break_ label)
  | .continue_ label => pure (.continue_ label)
  | .if_ test consequent alternate => do
    let test ← expr env test
    let consequent ← stmt env consequent
    return .if_ test consequent (← alternate.mapM (stmt env))
  | .switch discriminant cases => do
    let discriminant ← expr env discriminant
    let scope ← cases.foldlM (init := {}) fun scope c => reserveDirect .nested .lexical scope c.consequent
    let env := env.enter scope
    let cases ← cases.mapM fun c => do
      let test ← c.test.mapM (expr env)
      return { test, consequent := ← c.consequent.mapM (stmt env) }
    return .switch discriminant cases
  | .throw argument => .throw <$> expr env argument
  | .try_ body handler finalizer => do
    let body ← block env body
    let handler ← handler.mapM fun c => do
      let scope ← match c.param with
        | some (.identifier id) => reserve {} .nested .simpleCatchParameter id
        | some p => reservePattern .nested .lexical {} p
        | none => pure {}
      let env := env.enter scope
      let param ← c.param.mapM (pattern env (.declaration scope))
      let bodyScope ← reserveDirect .nested .lexical {} c.body
      for (name, _) in bodyScope.toList do
        if scope.contains name then throw s!"catch parameter redeclared in catch body: {name}"
      return { param, body := ← c.body.mapM (stmt (env.enter bodyScope)) }
    return .try_ body handler (← finalizer.mapM (block env))
  | .while_ test body => do
    let test ← expr env test
    return .while_ test (← stmt env body)
  | .doWhile body test => do
    let body ← stmt env body
    return .doWhile body (← expr env test)
  | .for_ init test update body => do
    let env ← match init with
      | some (.variable d) => loopEnvironment env d
      | _ => pure env
    let init ← init.mapM fun
      | .variable d => .variable <$> variableDeclaration env d
      | .expr e => .expr <$> expr env e
    let test ← test.mapM (expr env)
    let update ← update.mapM (expr env)
    return .for_ init test update (← stmt env body)
  | .forIn left right body => forIteration env .forIn left right body
  | .forOf await left right body => forIteration env (.forOf await) left right body
  | .unknown type .. => throw s!"cannot resolve statement of type {type}"

private partial def loopEnvironment (env : Environment) (d : VariableDeclaration) :
    Resolver Environment := do
  if d.kind == .var then return env
  return env.enter (← reserveVariables .nested .lexical {} d)

private partial def forIteration (env : Environment) (build : ForLeft → Expr → Stmt → Stmt)
    (left : ForLeft) (right : Expr) (body : Stmt) : Resolver Stmt := do
  let (env, left) ← match left with
    | .variable d => do
      let env ← loopEnvironment env d
      pure (env, .variable (← variableDeclaration env d true))
    | .pattern p => pure (env, .pattern (← pattern env .assignment p))
  let right ← expr env right
  return build left right (← stmt env body)

end

/-- The parser marks shared shorthand specifier identifiers so Acorn's annotation can be
preserved on both fields. An explicitly written alias remains an independent identifier. -/
private def finishModuleName (name : ModuleExportName) (local_ : Option Identifier) : ModuleExportName :=
  match name with
  | .identifier id =>
    if id.binding == some .global then .identifier (local_.getD { id with binding := none })
    else name
  | .string _ => name

private def moduleItem (env : Environment) : ModuleItem → Resolver ModuleItem
  | .statement s => .statement <$> stmt env s
  | .import_ d => do
    let specifiers ← d.specifiers.mapM fun
      | .default id => .default <$> declare env.current id
      | .namespace id => .namespace <$> declare env.current id
      | .named imported id => do
        let id ← declare env.current id
        return .named (finishModuleName imported (some id)) id
    return .import_ { d with specifiers }
  | .exportNamed d => do
    let declaration ← d.declaration.mapM (declaration env)
    let specifiers ← d.specifiers.mapM fun spec => do
      if d.source.isSome then
        return { spec with exported := finishModuleName spec.exported none }
      let .identifier id := spec.local_ | throw "local export must name a binding"
      if (env.lookup id.name).isNone then throw s!"export of an undefined local binding: {id.name}"
      let local_ ← reference env false id
      return { local_ := .identifier local_, exported := finishModuleName spec.exported (some local_) }
    return .exportNamed { d with declaration, specifiers }
  | .exportDefault (.function_ f) => do
    return .exportDefault (.function_ (← function env .declaration f))
  | .exportDefault (.class_ c) => do
    return .exportDefault (.class_ (← class_ env true c))
  | .exportDefault (.expression e) => do
    return .exportDefault (.expression (← expr env e))
  | .exportAll d => pure (.exportAll d)

/-- Collect capture checks on demand, using the same scope walk as the parser.
The sites share immutable scope maps rather than copying all visible names per use. -/
def renameSites (nodes : Array TopLevel) : Except String (Array RenameSite) := do
  let action : Resolver Unit := do
    let scope ← moduleScope nodes
    let env : Environment := { scopes := [scope], variableScope := scope }
    for top in nodes do
      discard <| moduleItem env top.item
  let (_, state) ← action.run { renameSites := some #[] }
  return state.renameSites.getD #[]

/-- Resolve references in an unannotated JavaScript module. -/
def resolve (program : Program) : Except String ResolvedProgram := do
  if program.sourceType != .module then throw "native JavaScript scope resolution requires a module"
  let action : Resolver (Array TopLevel) := do
    checkExports program.body
    let scope ← moduleScope program.body
    let env : Environment := { scopes := [scope], variableScope := scope }
    program.body.mapM fun top => do
      return { top with item := ← moduleItem env top.item }
  let (body, state) ← action.run {}
  let writtenImports := body.flatMap fun top =>
    match top.item with
    | .import_ d => d.specifiers.filterMap fun spec =>
      let name := (importLocalName spec).name
      if state.written.contains name then some name else none
    | _ => #[]
  return { program := { program with body }, writtenImports }

end NativeJS

end
