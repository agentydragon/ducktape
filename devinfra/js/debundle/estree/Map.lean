module

public import ESTree.Syntax

@[expose] public section

/-!
# Rebuilding an ESTree node by node

`Map.Hooks` rewrites the leaves and annotations of a tree: spans, identifiers, literals, template elements, and,
before their children, functions and the quasi of a tagged template. The walk visits children in field-name order,
as `Node.children` does, so a hook that numbers nodes numbers them as the JSON-based walks did.
-/

namespace ESTree.Map

structure Hooks (m : Type → Type) [Pure m] where
  span : Option Span → Option Span := id
  identifier : Identifier → Identifier := id
  literal : Literal → Literal := id
  /-- Runs after an expression and its children have been rebuilt. -/
  expression : Expr → Expr := id
  /-- `tagged`: the element is a quasi of a tagged template. -/
  templateElement : (tagged : Bool) → TemplateElement → TemplateElement := fun _ t => t
  /-- Runs before the function's children are rebuilt. -/
  function : Function → m Function
  /-- Runs on the quasi of a tagged template, before the quasi and the tag are rebuilt. -/
  taggedQuasi : TemplateLiteral → m TemplateLiteral
  /-- Runs on the string literal specifier of an `import()` without options, before `literal`. -/
  importSpecifier : Literal → m Literal := pure

variable {m : Type → Type} [Monad m] (h : Hooks m)

def moduleExportName : ModuleExportName → ModuleExportName
  | .identifier id => .identifier (h.identifier id)
  | .string l => .string (h.literal l)

mutual

partial def expr (e : Expr) : m Expr := h.expression <$> exprRaw e

partial def exprRaw : Expr → m Expr
  | .identifier id => pure (.identifier (h.identifier id))
  | .literal l => pure (.literal (h.literal { l with span := h.span l.span }))
  | .this_ => pure .this_
  | .super => pure .super
  | .array elements => .array <$> elements.mapM (·.mapM element)
  | .object members => .object <$> members.mapM objectMember
  | .function_ f => .function_ <$> function f
  | .arrow f => .arrow <$> function f
  | .class_ c => .class_ <$> class_ c
  | .template t => .template <$> templateLiteral false t
  | .taggedTemplate tag quasi => do
    let quasi ← templateLiteral true (← h.taggedQuasi quasi)
    return .taggedTemplate (← expr tag) quasi
  | .member mem => .member <$> member mem
  | .call callee arguments optional => do
    let arguments ← arguments.mapM element
    return .call (← expr callee) arguments optional
  | .new callee arguments => do
    let arguments ← arguments.mapM element
    return .new (← expr callee) arguments
  | .unary op argument => .unary op <$> expr argument
  | .update op pre argument => .update op pre <$> expr argument
  | .binary op left right => do
    let left ← expr left
    return .binary op left (← expr right)
  | .privateIn name right => .privateIn name <$> expr right
  | .logical op left right => do
    let left ← expr left
    return .logical op left (← expr right)
  | .assign op left right => do
    let left ← pattern left
    return .assign op left (← expr right)
  | .conditional test consequent alternate => do
    let alternate ← expr alternate
    let consequent ← expr consequent
    return .conditional (← expr test) consequent alternate
  | .sequence expressions => .sequence <$> expressions.mapM expr
  | .yield argument delegate => (.yield · delegate) <$> argument.mapM expr
  | .await argument => .await <$> expr argument
  | .chain expression => .chain <$> expr expression
  | .importCall source options => do
    let source ← match source, options with
      | .literal l, none => Expr.literal <$> h.importSpecifier l
      | _, _ => pure source
    let options ← options.mapM expr
    return .importCall (← expr source) options
  | .metaProperty meta_ property => pure (.metaProperty (h.identifier meta_) (h.identifier property))
  | .unknown type s identifiers => pure (.unknown type (h.span s) (identifiers.map h.identifier))

partial def element : Element → m Element
  | .expr e => .expr <$> expr e
  | .spread argument => .spread <$> expr argument

partial def member (mem : MemberExpression) : m MemberExpression := do
  let object ← expr mem.object
  let property ←
    match mem.property with
    | .identifier id => pure (.identifier (h.identifier id))
    | .privateName name => pure (.privateName name)
    | .computed e => .computed <$> expr e
  return { mem with object, property }

partial def propertyKey : PropertyKey → m PropertyKey
  | .identifier id => pure (.identifier (h.identifier id))
  | .literal l => pure (.literal (h.literal l))
  | .privateName name => pure (.privateName name)
  | .computed e => .computed <$> expr e

partial def objectMember : ObjectMember → m ObjectMember
  | .spread argument => .spread <$> expr argument
  | .property p => do
    let key ← propertyKey p.key
    return .property { p with span := h.span p.span, key, value := ← expr p.value }

partial def templateLiteral (tagged : Bool) (t : TemplateLiteral) : m TemplateLiteral := do
  let expressions ← t.expressions.mapM expr
  return { t with expressions, quasis := t.quasis.map (h.templateElement tagged) }

partial def function (f : Function) : m Function := do
  let f ← h.function f
  let body ←
    match f.body with
    | .block stmts => .block <$> stmts.mapM stmt
    | .expression e => .expression <$> expr e
  let params ← f.params.mapM pattern
  return { f with span := h.span f.span, id := f.id.map h.identifier, body, params }

partial def class_ (c : Class) : m Class := do
  let body ← c.body.mapM classMember
  let superClass ← c.superClass.mapM expr
  return { c with span := h.span c.span, id := c.id.map h.identifier, body, superClass }

partial def classMember : ClassMember → m ClassMember
  | .method d => do
    let key ← propertyKey d.key
    return .method { d with span := h.span d.span, key, value := ← function d.value }
  | .property d => do
    let key ← propertyKey d.key
    return .property { d with key, value := ← d.value.mapM expr }
  | .staticBlock body => .staticBlock <$> body.mapM stmt

partial def pattern : Pattern → m Pattern
  | .identifier id => pure (.identifier (h.identifier id))
  | .object properties =>
    .object <$> properties.mapM fun
      | .property key value shorthand => do
        let key ← propertyKey key
        return .property key (← pattern value) shorthand
      | .rest argument => .rest <$> pattern argument
  | .array elements => .array <$> elements.mapM (·.mapM pattern)
  | .rest argument => .rest <$> pattern argument
  | .assign left right => do
    let left ← pattern left
    return .assign left (← expr right)
  | .member mem => .member <$> member mem

partial def variableDeclaration (d : VariableDeclaration) : m VariableDeclaration := do
  let declarations ← d.declarations.mapM fun v => do
    let id ← pattern v.id
    return { v with span := h.span v.span, id, init := ← v.init.mapM expr }
  return { d with declarations }

partial def declaration : Declaration → m Declaration
  | .variable d => .variable <$> variableDeclaration d
  | .function_ f => .function_ <$> function f
  | .class_ c => .class_ <$> class_ c

partial def stmt : Stmt → m Stmt
  | .expression e directive => (.expression · directive) <$> expr e
  | .block body => .block <$> body.mapM stmt
  | .empty => pure .empty
  | .debugger => pure .debugger
  | .declaration d => .declaration <$> declaration d
  | .return_ argument => .return_ <$> argument.mapM expr
  | .labeled label body => do
    let body ← stmt body
    return .labeled (h.identifier label) body
  | .break_ label => pure (.break_ (label.map h.identifier))
  | .continue_ label => pure (.continue_ (label.map h.identifier))
  | .if_ test consequent alternate => do
    let alternate ← alternate.mapM stmt
    let consequent ← stmt consequent
    return .if_ (← expr test) consequent alternate
  | .switch discriminant cases => do
    let cases ← cases.mapM fun c => do
      let consequent ← c.consequent.mapM stmt
      return { test := ← c.test.mapM expr, consequent }
    return .switch (← expr discriminant) cases
  | .throw argument => .throw <$> expr argument
  | .try_ block handler finalizer => do
    let block ← block.mapM stmt
    let finalizer ← finalizer.mapM (·.mapM stmt)
    let handler ← handler.mapM fun c => do
      let body ← c.body.mapM stmt
      return { param := ← c.param.mapM pattern, body }
    return .try_ block handler finalizer
  | .while_ test body => do
    let body ← stmt body
    return .while_ (← expr test) body
  | .doWhile body test => do
    let body ← stmt body
    return .doWhile body (← expr test)
  | .for_ init test update body => do
    let body ← stmt body
    let init ← init.mapM fun
      | .variable d => .variable <$> variableDeclaration d
      | .expr e => .expr <$> expr e
    let test ← test.mapM expr
    return .for_ init test (← update.mapM expr) body
  | .forIn left right body => do
    let body ← stmt body
    let left ← forLeft left
    return .forIn left (← expr right) body
  | .forOf await left right body => do
    let body ← stmt body
    let left ← forLeft left
    return .forOf await left (← expr right) body
  | .unknown type s identifiers => pure (.unknown type (h.span s) (identifiers.map h.identifier))

partial def forLeft : ForLeft → m ForLeft
  | .variable d => .variable <$> variableDeclaration d
  | .pattern p => .pattern <$> pattern p

end

def defaultExport : DefaultExport → m DefaultExport
  | .function_ f => .function_ <$> function h f
  | .class_ c => .class_ <$> class_ h c
  | .expression e => .expression <$> expr h e

def attributes (a : Array ImportAttribute) : Array ImportAttribute :=
  a.map fun a => { key := moduleExportName h a.key, value := h.literal a.value }

def moduleItem : ModuleItem → m ModuleItem
  | .statement s => .statement <$> stmt h s
  | .import_ d =>
    pure <| .import_ {
      attributes := attributes h d.attributes, source := h.literal d.source,
      specifiers := d.specifiers.map fun
        | .default l => .default (h.identifier l)
        | .namespace l => .namespace (h.identifier l)
        | .named imported l => .named (moduleExportName h imported) (h.identifier l) }
  | .exportNamed d => do
    let declaration ← d.declaration.mapM (declaration h)
    return .exportNamed {
      attributes := attributes h d.attributes, declaration, source := d.source.map h.literal,
      specifiers := d.specifiers.map fun s =>
        { exported := moduleExportName h s.exported, local_ := moduleExportName h s.local_ } }
  | .exportDefault d => .exportDefault <$> defaultExport h d
  | .exportAll d =>
    pure <| .exportAll {
      attributes := attributes h d.attributes, exported := d.exported.map (moduleExportName h),
      source := h.literal d.source }

end ESTree.Map

end
