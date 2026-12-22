module

public import EsmSplit.ESTree.Node
public import Lean.Data.Json

@[expose] public section

/-!
# What each top-level statement mentions, from raw ESTree, in Lean

The scan reads the typed ESTree (`ESTree.Syntax`) and finds,
for a top-level statement, the module-scope names it declares, reads when it runs (`rawEager`), reads only inside
function bodies it creates (`rawLazy`) and assigns. It decides nothing about effects: `Effects.lean` does, by running
the statement abstractly. Several traversals are partial Lean definitions; their termination and correspondence to
JavaScript are not kernel-proved.

Soundness is by construction and monotone:

* A name is treated as local only if a *recognized* binder introduces it (parameter, `let`/`const`/
  `var`/function/class declaration, `catch`, class or function-expression name).
* Any node type not recognized goes through the generic fallback: every identifier below it is a
  reference. That can add dependencies, never remove one. `Expr.unknown` keeps those identifiers.

So adding precision (recognizing a binder) is the only way to get anything wrong.
`lowering/compare.mjs` checks it against `eslint-scope`.
-/

open Lean
open ESTree

namespace Lower

structure Acc where
  eager : Array String := #[]
  lazy : Array String := #[]
  /-- non-local names this statement assigns to (not declares) while it runs -/
  assignedEager : Array String := #[]
  /-- non-local names assigned inside the function bodies it creates, i.e. when they are called -/
  assignedLazy : Array String := #[]
  /-- node types handled by the generic fallback -/
  fallback : Array String := #[]

abbrev M :=
  StateM Acc

/-- Why a statement is outside what the model covers, if it is.

- A top-level `await` (an `await`, a `for await` or an `await using` outside every function): module evaluation is no
  longer one sequence, since a module that is imported later can run before the awaiting one finishes.
  `ModulePlan.visit` does not model that.
- A top-level `using`: its disposal runs when the module ends, which no statement stands for.
- A direct `eval`, anywhere: the code it runs reaches the bindings around it by their spelling, so a split can part it
  from a name that no statement mentions. An `eval` that is shadowed or optional is refused with it. -/
partial def outsideModelNode (inFn : Bool) (n : Node) : Option String :=
  let below (inFn : Bool) := n.children.findSome? (outsideModelNode inFn)
  match n with
  | .expr (.function_ _) | .expr (.arrow _) | .stmt (.declaration (.function_ _)) => below true
  | .expr (.await _) => if inFn then below inFn else some "a top-level `await`"
  | .stmt (.forOf true ..) => if !inFn then some "a top-level `await`" else below inFn
  | .stmt (.declaration (.variable d)) =>
    if d.kind == .awaitUsing && !inFn then some "a top-level `await`"
    else if d.kind == .using && !inFn then some "a top-level `using`" else below inFn
  | .expr (.call (.identifier { name := "eval", .. }) ..) => some "a direct `eval`"
  | _ => below inFn

def outsideModel (item : ModuleItem) : Option String :=
  outsideModelNode false (.ofModuleItem item)

/-- Names a pattern binds. -/
partial def binders : Pattern → List String
  | .identifier id => [id.name]
  | .object properties =>
    properties.toList.flatMap fun
      | .rest argument => binders argument
      | .property _ value _ => binders value
  | .array elements => elements.toList.flatMap fun e => (e.map binders).getD []
  | .assign left _ => binders left
  | .rest argument => binders argument
  | .member _ => []

def idBinders (id : Option Identifier) : List String :=
  id.toList.map (·.name)

def declaratorBinders (d : VariableDeclaration) : List String :=
  d.declarations.toList.flatMap (binders ·.id)

/-- `let`/`const`/`class`/`function` declared directly in a statement list (block scope). -/
def lexicalNames (stmts : Array Stmt) : List String :=
  stmts.toList.flatMap fun
    | .declaration (.variable d) => if d.kind == .var then [] else declaratorBinders d
    | .declaration (.function_ f) => idBinders f.id
    | .declaration (.class_ c) => idBinders c.id
    | _ => []

/-- `var` names hoisted to the enclosing function: through blocks, not through functions. -/
partial def varNames : Stmt → List String
  | .declaration (.variable d) => if d.kind == .var then declaratorBinders d else []
  | .block body => body.toList.flatMap varNames
  | .if_ _ consequent alternate => varNames consequent ++ (alternate.map varNames).getD []
  | .for_ init _ _ body =>
    (match init with | some (.variable d) => varNames (.declaration (.variable d)) | _ => []) ++ varNames body
  | .forIn left _ body | .forOf _ left _ body =>
    (match left with | .variable d => varNames (.declaration (.variable d)) | .pattern _ => []) ++ varNames body
  | .while_ _ body | .doWhile body _ | .labeled _ body => varNames body
  | .try_ block handler finalizer =>
    varNames (.block block) ++ (handler.map (varNames <| .block ·.body)).getD [] ++
      (finalizer.map (varNames <| .block ·)).getD []
  | .switch _ cases => cases.toList.flatMap fun c => c.consequent.toList.flatMap varNames
  | _ => []

def ref (bound : List String) (inFn : Bool) (n : String) : M Unit :=
  unless bound.contains n do
    modify fun s =>
        if inFn then { s with lazy := s.lazy.push n } else { s with eager := s.eager.push n }

def noteFallback (t : String) : M Unit :=
  modify fun s => { s with fallback := s.fallback.push t }

/-- An assignment to a non-local name is recorded. -/
def assignName (bound : List String) (inFn : Bool) (n : String) : M Unit := do
  unless bound.contains n do
    modify fun s =>
        if inFn then { s with assignedLazy := s.assignedLazy.push n }
        else { s with assignedEager := s.assignedEager.push n }
  ref bound inFn n

mutual
/-- Visit an expression. `bound`: names bound locally. `inFn`: inside a function body (reads are lazy). -/
partial def visitExpr (bound : List String) (inFn : Bool) (e : Expr) : M Unit := do
  match e with
  | .identifier id => ref bound inFn id.name
  | .literal _ | .this_ | .super => pure ()
  | .privateIn _ right => visitExpr bound inFn right
  | .array elements =>
    for el in elements do
      if let some el := el then visitElement bound inFn el
  | .object members =>
    for m in members do
      match m with
      | .property p =>
        if let .computed k := p.key then visitExpr bound inFn k
        visitExpr bound inFn p.value
      | .spread argument => visitExpr bound inFn argument
  | .await argument | .unary _ argument | .chain argument => visitExpr bound inFn argument
  | .yield argument _ => if let some a := argument then visitExpr bound inFn a
  | .binary _ left right | .logical _ left right =>
    visitExpr bound inFn left
    visitExpr bound inFn right
  | .conditional test consequent alternate =>
    visitExpr bound inFn test
    visitExpr bound inFn consequent
    visitExpr bound inFn alternate
  | .assign _ left right =>
    target bound inFn left
    visitExpr bound inFn right
  | .update _ _ argument => targetExpr bound inFn argument
  | .call callee arguments _ | .new callee arguments =>
    visitExpr bound inFn callee
    for a in arguments do
      visitElement bound inFn a
  | .member m => visitMember bound inFn m
  | .sequence expressions =>
    for x in expressions do
      visitExpr bound inFn x
  | .template t =>
    for x in t.expressions do
      visitExpr bound inFn x
  | .taggedTemplate tag quasi =>
    visitExpr bound inFn tag
    for x in quasi.expressions do
      visitExpr bound inFn x
  | .importCall source options =>
    visitExpr bound inFn source
    if let some o := options then visitExpr bound inFn o
  | .function_ f => visitFn bound (idBinders f.id) f
  | .arrow f => visitFn bound [] f
  | .class_ c => visitClass bound inFn c
  | .metaProperty .. | .unknown .. => fallback bound inFn (.expr e)
partial def visitElement (bound : List String) (inFn : Bool) : Element → M Unit
  | .expr e | .spread e => visitExpr bound inFn e
partial def visitMember (bound : List String) (inFn : Bool) (m : MemberExpression) : M Unit := do
  visitExpr bound inFn m.object
  if let .computed p := m.property then visitExpr bound inFn p
/-- Visit a statement. -/
partial def visitStmt (bound : List String) (inFn : Bool) (s : Stmt) : M Unit := do
  match s with
  | .empty | .debugger | .break_ _ | .continue_ _ => pure ()
  | .expression e _ | .throw e => visitExpr bound inFn e
  | .return_ argument => if let some a := argument then visitExpr bound inFn a
  | .if_ test consequent alternate =>
    visitExpr bound inFn test
    visitStmt bound inFn consequent
    if let some a := alternate then visitStmt bound inFn a
  | .declaration d => visitDeclaration bound inFn d
  | .block body => visitBlock bound inFn body
  | .for_ init test update body =>
    let b := (match init with | some (.variable d) => lexicalNames #[.declaration (.variable d)] | _ => []) ++ bound
    match init with
    | some (.variable d) => visitDeclaration b inFn (.variable d)
    | some (.expr e) => visitExpr b inFn e
    | none => pure ()
    if let some t := test then visitExpr b inFn t
    if let some u := update then visitExpr b inFn u
    visitStmt b inFn body
  | .forIn left right body | .forOf _ left right body =>
    let b := (match left with | .variable d => lexicalNames #[.declaration (.variable d)] | .pattern _ => []) ++ bound
    match left with
    | .variable d => visitDeclaration b inFn (.variable d)
    | .pattern p => target b inFn p
    visitExpr b inFn right
    visitStmt b inFn body
  | .while_ test body | .doWhile body test =>
    visitExpr bound inFn test
    visitStmt bound inFn body
  | .labeled _ body => visitStmt bound inFn body
  | .try_ block handler finalizer =>
    visitBlock bound inFn block
    if let some h := handler then
      let b := (h.param.map binders).getD [] ++ bound
      if let some p := h.param then visitPat b inFn p
      visitBlock b inFn h.body
    if let some f := finalizer then visitBlock bound inFn f
  | .switch discriminant cases =>
    visitExpr bound inFn discriminant
    let b := lexicalNames (cases.flatMap (·.consequent)) ++ bound
    for c in cases do
      if let some t := c.test then visitExpr b inFn t
      for x in c.consequent do
        visitStmt b inFn x
  | .unknown .. => fallback bound inFn (.stmt s)
partial def visitBlock (bound : List String) (inFn : Bool) (stmts : Array Stmt) : M Unit := do
  let b := lexicalNames stmts ++ bound
  for s in stmts do
    visitStmt b inFn s
partial def visitDeclaration (bound : List String) (inFn : Bool) : Declaration → M Unit
  | .variable d => do
    for v in d.declarations do
      visitPat bound inFn v.id
      if let some i := v.init then visitExpr bound inFn i
  | .function_ f => visitFn bound [] f
  | .class_ c => visitClass bound inFn c
/-- Expression parts of a binding pattern: defaults and computed keys. -/
partial def visitPat (bound : List String) (inFn : Bool) : Pattern → M Unit
  | .identifier _ => pure ()
  | .object properties => do
    for q in properties do
      match q with
      | .rest argument => visitPat bound inFn argument
      | .property key value _ =>
        if let .computed k := key then visitExpr bound inFn k
        visitPat bound inFn value
  | .array elements => do
    for e in elements do
      if let some e := e then visitPat bound inFn e
  | .assign left right => do
    visitPat bound inFn left
    visitExpr bound inFn right
  | .rest argument => visitPat bound inFn argument
  | .member m => visitMember bound inFn m
/-- Assignment target: a write to a non-local name is recorded. -/
partial def target (bound : List String) (inFn : Bool) : Pattern → M Unit
  | .identifier id => assignName bound inFn id.name
  | .object properties => do
    for q in properties do
      match q with
      | .rest argument => target bound inFn argument
      | .property key value _ =>
        if let .computed k := key then visitExpr bound inFn k
        target bound inFn value
  | .array elements => do
    for e in elements do
      if let some e := e then target bound inFn e
  | .assign left right => do
    target bound inFn left
    visitExpr bound inFn right
  | .rest argument => target bound inFn argument
  | .member m => visitMember bound inFn m
/-- The argument of `++`/`--`. -/
partial def targetExpr (bound : List String) (inFn : Bool) : Expr → M Unit
  | .identifier id => assignName bound inFn id.name
  | e => visitExpr bound inFn e
/-- Function bodies run when called, so everything inside is lazy. Parameter defaults cannot see
the body's own declarations. `self`: the name a function expression binds for itself. -/
partial def visitFn (bound : List String) (self : List String) (f : Function) : M Unit := do
  let outer := (f.params.toList.flatMap binders) ++ self ++ bound
  for p in f.params do
    visitPat outer true p
  match f.body with
  | .block stmts =>
    let inner := (stmts.toList.flatMap varNames) ++ lexicalNames stmts ++ outer
    for s in stmts do
      visitStmt inner true s
  | .expression e => visitExpr outer true e
/-- `extends`, computed keys and static initializers run at definition; methods and instance
field initializers run later. -/
partial def visitClass (bound : List String) (inFn : Bool) (c : Class) : M Unit := do
  if let some s := c.superClass then visitExpr bound inFn s
  let inner := idBinders c.id ++ bound
  for m in c.body do
    match m with
    | .method d =>
      if let .computed k := d.key then visitExpr inner inFn k
      visitFn inner [] d.value
    | .property d =>
      if let .computed k := d.key then visitExpr inner inFn k
      if let some v := d.value then visitExpr inner (if d.static then inFn else true) v
    | .staticBlock body => visitBlock inner inFn body
/-- A module-level statement. -/
partial def visitItem (bound : List String) (inFn : Bool) (item : ModuleItem) : M Unit := do
  match item with
  | .statement s => visitStmt bound inFn s
  | .exportNamed d =>
    if let some decl := d.declaration then visitDeclaration bound inFn decl
    if d.source.isNone then
      for s in d.specifiers do
        if let .identifier id := s.local_ then ref bound inFn id.name
  | .exportDefault (.function_ f) => visitFn bound [] f
  | .exportDefault (.class_ c) => visitClass bound inFn c
  | .exportDefault (.expression e) => visitExpr bound inFn e
  | .exportAll _ => pure ()
  | .import_ _ => fallback bound inFn (.moduleItem item)
/-- The generic fallback: every identifier below the node is a reference, except inside the node types `visitNode`
understands. -/
partial def fallback (bound : List String) (inFn : Bool) (n : Node) : M Unit := do
  noteFallback n.type
  for c in n.children do
    visitNode bound inFn c
/-- A node below one that the fallback handles. -/
partial def visitNode (bound : List String) (inFn : Bool) : Node → M Unit
  | .identifier id => ref bound inFn id.name
  | .literal _ | .privateName _ | .templateElement _ => pure ()
  | .expr e => visitExpr bound inFn e
  | .stmt s => visitStmt bound inFn s
  | .spread argument => visitExpr bound inFn argument
  | .property p => do
    if let .computed k := p.key then visitExpr bound inFn k
    visitExpr bound inFn p.value
  | .patternProperty key value _ => do
    if let .computed k := key then visitExpr bound inFn k
    visitNode bound inFn (.ofPattern value)
  | .moduleItem item => visitItem bound inFn item
  | n => fallback bound inFn n
end

/-! ## Top-level statements -/

def declarationDefs : Declaration → List String
  | .function_ f => idBinders f.id
  | .class_ c => idBinders c.id
  | .variable d => declaratorBinders d

def topDefs : ModuleItem → List String
  | .statement (.declaration d) => declarationDefs d
  | .exportNamed d => (d.declaration.map declarationDefs).getD []
  | .exportDefault (.function_ f) => idBinders f.id
  | .exportDefault (.class_ c) => idBinders c.id
  | .exportDefault (.expression _) => []
  -- a `var` inside a block, loop or `try` at the top level still declares a module-scope binding
  | .statement s => varNames s
  | .import_ _ | .exportAll _ => []

/-- The name in an `import` or `export` specifier: an identifier, or a string literal (its `lit` is `s:` and the value). -/
def specName : ModuleExportName → String
  | .identifier id => id.name
  | .string l => l.string?.getD ""

/-- An expression default export initializes its own unnameable binding in source order. -/
def isDefaultExpression : ModuleItem → Bool
  | .exportDefault (.expression _) => true
  | _ => false

/-- Local bindings an `export` statement exposes. Another module may observe them while this one evaluates (a cycle). -/
def exportedBindings : ModuleItem → List String
  | .exportNamed d =>
    match d.declaration with
    | some decl => declarationDefs decl
    | none => d.specifiers.toList.filterMap fun sp =>
      match sp.local_ with
      | .identifier id => some id.name
      | .string _ => none
  | .exportDefault (.expression (.identifier id)) => [id.name]
  | .exportDefault (.expression _) => []
  | .exportDefault (.function_ f) => idBinders f.id
  | .exportDefault (.class_ c) => idBinders c.id
  | _ => []

def isHoisted : ModuleItem → Bool
  | .statement (.declaration (.function_ _)) | .exportNamed { declaration := some (.function_ _), .. }
  | .exportDefault (.function_ _) => true
  | _ => false

structure Top where
  defs : List String
  rawEager : Array String
  rawLazy : Array String
  assignedEager : Array String
  assignedLazy : Array String
  fallback : Array String
  hoisted : Bool

def analyzeTop (s : ModuleItem) : Top :=
  let acc := (visitItem [] false s).run {} |>.2
  { defs := topDefs s, rawEager := acc.eager, rawLazy := acc.lazy,
    assignedEager := acc.assignedEager, assignedLazy := acc.assignedLazy, fallback := acc.fallback,
    hoisted := isHoisted s }

/-- What the checker needs from one statement (`EsmSplit.UnitSummary` without the source text). -/
structure Footprint where
  defs : List String
  eager : List String
  lazy : List String
  /-- names the statement reads through functions it runs without mentioning them: see `EsmSplit.UnitSummary.deps` -/
  deps : List String
  hoisted : Bool
  /-- touches the world: see `EsmSplit.UnitSummary.effect` -/
  effect : Bool
  /-- names the statement may assign when it runs, including through the functions it may call -/
  writes : List String
  /-- names that the code of the statement assigns, while it runs or in function bodies it creates -/
  assigns : List String
  fallback : List String
  rawEager : List String
  rawLazy : List String

def Footprint.toJson (f : Footprint) : Json :=
  Json.mkObj
    [("defs", Lean.toJson f.defs), ("eager", Lean.toJson f.eager), ("lazy", Lean.toJson f.lazy),
      ("deps", Lean.toJson f.deps), ("hoisted", Lean.toJson f.hoisted),
      ("effect", Lean.toJson f.effect), ("writes", Lean.toJson f.writes),
      ("assigns", Lean.toJson f.assigns), ("fallback", Lean.toJson f.fallback),
      ("rawEager", Lean.toJson f.rawEager), ("rawLazy", Lean.toJson f.rawLazy)]

def Footprint.ofJson (j : Json) : Except String Footprint := do
  let get {α} [Lean.FromJson α] (k : String) : Except String α := do
    let v ← j.getObjVal? k
    Lean.fromJson? v
  return { defs := ← get "defs", eager := ← get "eager", lazy := ← get "lazy", deps := ← get "deps",
           hoisted := ← get "hoisted", effect := ← get "effect", writes := ← get "writes",
           assigns := ← get "assigns", fallback := ← get "fallback", rawEager := ← get "rawEager",
           rawLazy := ← get "rawLazy" }

end Lower

end
