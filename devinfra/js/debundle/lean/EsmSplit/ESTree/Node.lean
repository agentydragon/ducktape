module

public import EsmSplit.ESTree.Syntax

@[expose] public section

/-!
# Any ESTree node, for walks that visit every node

`Node` is one JSON node of the dump, whatever its category; `children` lists the nodes directly below it. Walks that
look for one construct anywhere below a node (a direct `eval`, an `await`, `import.meta`) use these instead of a
case per node type.

Build a node with `ofExpr`, `ofPattern` or `ofModuleItem`, as `children` does, so that an identifier, a literal and
a top-level statement each have one form.

`children` lists in field-name order (`arguments` before `callee`, `alternate` before `test`), the order of the
JSON objects these walks read before the typed tree. A walk that reports its first finding keeps its answer.
-/

namespace ESTree

inductive Node where
  | identifier (id : Identifier)
  | literal (lit : Literal)
  | privateName (name : String)
  | templateElement (t : TemplateElement)
  | expr (e : Expr)
  | spread (argument : Expr)
  | property (p : Property)
  | pattern (p : Pattern)
  | patternProperty (key : PropertyKey) (value : Pattern) (shorthand : Bool)
  | classBody (members : Array ClassMember)
  | classMember (m : ClassMember)
  | stmt (s : Stmt)
  | declarator (d : VariableDeclarator)
  | switchCase (c : SwitchCase)
  | catchClause (c : CatchClause)
  | importSpecifier (s : ImportSpecifier)
  | importAttribute (a : ImportAttribute)
  | exportSpecifier (s : ExportSpecifier)
  | moduleItem (item : ModuleItem)
  deriving Inhabited

namespace Node

def ofExpr : Expr → Node
  | .identifier id => .identifier id
  | .literal l => .literal l
  | e => .expr e

def ofPattern : Pattern → Node
  | .identifier id => .identifier id
  | .member m => .expr (.member m)
  | p => .pattern p

def ofElement : Element → Node
  | .expr e => ofExpr e
  | .spread argument => .spread argument

def ofModuleExportName : ModuleExportName → Node
  | .identifier id => .identifier id
  | .string l => .literal l

def ofDeclaration (d : Declaration) : Node :=
  .stmt (.declaration d)

def ofModuleItem : ModuleItem → Node
  | .statement s => .stmt s
  | item => .moduleItem item

private def ofKey : PropertyKey → Node
  | .identifier id => .identifier id
  | .literal l => .literal l
  | .privateName name => .privateName name
  | .computed e => ofExpr e

private def ofFunction (f : Function) : Array Node :=
  let body :=
    match f.body with
    | .block stmts => Node.stmt (.block stmts)
    | .expression e => ofExpr e
  #[body] ++ (f.id.toArray.map .identifier) ++ f.params.map ofPattern

private def ofClass (c : Class) : Array Node :=
  #[Node.classBody c.body] ++ (c.id.toArray.map .identifier) ++ c.superClass.toArray.map ofExpr

private def ofVariable (d : VariableDeclaration) : Array Node :=
  d.declarations.map .declarator

private def ofOptExpr (e : Option Expr) : Array Node :=
  e.toArray.map ofExpr

private def ofStmts (s : Array Stmt) : Array Node :=
  s.map .stmt

private def ofForLeft : ForLeft → Node
  | .variable d => ofDeclaration (.variable d)
  | .pattern p => ofPattern p

private def ofAttributes (a : Array ImportAttribute) : Array Node :=
  a.map .importAttribute

private def ofMember (m : MemberExpression) : Array Node :=
  let property :=
    match m.property with
    | .identifier id => Node.identifier id
    | .privateName name => .privateName name
    | .computed e => ofExpr e
  #[ofExpr m.object, property]

private def ofDefault : DefaultExport → Node
  | .function_ f => ofDeclaration (.function_ f)
  | .class_ c => ofDeclaration (.class_ c)
  | .expression e => ofExpr e

private def patternChildren : Pattern → Array Node
  | .identifier _ => #[]
  | .object properties =>
    properties.map fun
      | .property key value shorthand => .patternProperty key value shorthand
      | .rest argument => .pattern (.rest argument)
  | .array elements => elements.filterMap (·.map ofPattern)
  | .rest argument => #[ofPattern argument]
  | .assign left right => #[ofPattern left, ofExpr right]
  | .member m => ofMember m

private def exprChildren : Expr → Array Node
  | .identifier _ | .literal _ => #[]
  | .this_ | .super => #[]
  | .array elements => elements.filterMap (·.map ofElement)
  | .object members =>
    members.map fun
      | .property p => .property p
      | .spread argument => .spread argument
  | .function_ f | .arrow f => ofFunction f
  | .class_ c => ofClass c
  | .template t => t.expressions.map ofExpr ++ t.quasis.map .templateElement
  | .taggedTemplate tag quasi => #[.expr (.template quasi), ofExpr tag]
  | .member m => ofMember m
  | .call callee arguments _ | .new callee arguments => arguments.map ofElement ++ #[ofExpr callee]
  | .unary _ argument | .update _ _ argument | .await argument => #[ofExpr argument]
  | .binary _ left right | .logical _ left right => #[ofExpr left, ofExpr right]
  | .privateIn name right => #[.privateName name, ofExpr right]
  | .assign _ left right => #[ofPattern left, ofExpr right]
  | .conditional test consequent alternate => #[ofExpr alternate, ofExpr consequent, ofExpr test]
  | .sequence expressions => expressions.map ofExpr
  | .yield argument _ => ofOptExpr argument
  | .chain expression => #[ofExpr expression]
  | .importCall source options => ofOptExpr options ++ #[ofExpr source]
  | .metaProperty meta_ name => #[.identifier meta_, .identifier name]
  | .unknown _ _ identifiers => identifiers.map .identifier

private def stmtChildren : Stmt → Array Node
  | .expression e _ => #[ofExpr e]
  | .block body => ofStmts body
  | .empty | .debugger => #[]
  | .declaration (.variable d) => ofVariable d
  | .declaration (.function_ f) => ofFunction f
  | .declaration (.class_ c) => ofClass c
  | .return_ argument => ofOptExpr argument
  | .labeled label body => #[.stmt body, .identifier label]
  | .break_ label | .continue_ label => label.toArray.map .identifier
  | .if_ test consequent alternate => (alternate.toArray.map .stmt) ++ #[Node.stmt consequent, ofExpr test]
  | .switch discriminant cases => cases.map .switchCase ++ #[ofExpr discriminant]
  | .throw argument => #[ofExpr argument]
  | .try_ block handler finalizer =>
    #[Node.stmt (.block block)] ++ (finalizer.toArray.map (.stmt ∘ .block)) ++ handler.toArray.map .catchClause
  | .while_ test body | .doWhile body test => #[.stmt body, ofExpr test]
  | .for_ init test update body =>
    #[Node.stmt body] ++
      (init.toArray.map fun | .variable d => ofDeclaration (.variable d) | .expr e => ofExpr e) ++
      ofOptExpr test ++ ofOptExpr update
  | .forIn left right body | .forOf _ left right body => #[.stmt body, ofForLeft left, ofExpr right]
  | .unknown _ _ identifiers => identifiers.map .identifier

/-- The nodes directly below, in field-name order. -/
def children : Node → Array Node
  | .identifier _ | .literal _ | .privateName _ | .templateElement _ => #[]
  | .spread argument => #[ofExpr argument]
  | .property p => #[ofKey p.key, ofExpr p.value]
  | .patternProperty key value _ => #[ofKey key, ofPattern value]
  | .classBody members => members.map .classMember
  | .classMember (.method m) => #[ofKey m.key, .expr (.function_ m.value)]
  | .classMember (.property p) => #[ofKey p.key] ++ ofOptExpr p.value
  | .classMember (.staticBlock body) => ofStmts body
  | .declarator d => #[ofPattern d.id] ++ ofOptExpr d.init
  | .switchCase c => ofStmts c.consequent ++ ofOptExpr c.test
  | .catchClause c => #[Node.stmt (.block c.body)] ++ c.param.toArray.map ofPattern
  | .importSpecifier (.default l) | .importSpecifier (.namespace l) => #[.identifier l]
  | .importSpecifier (.named imported l) => #[ofModuleExportName imported, .identifier l]
  | .importAttribute a => #[ofModuleExportName a.key, .literal a.value]
  | .exportSpecifier s => #[ofModuleExportName s.exported, ofModuleExportName s.local_]
  | .moduleItem (.statement s) => stmtChildren s
  | .moduleItem (.import_ d) => ofAttributes d.attributes ++ #[Node.literal d.source] ++ d.specifiers.map .importSpecifier
  | .moduleItem (.exportNamed d) =>
    ofAttributes d.attributes ++ (d.declaration.toArray.map ofDeclaration) ++ (d.source.toArray.map .literal) ++
      d.specifiers.map .exportSpecifier
  | .moduleItem (.exportDefault d) => #[ofDefault d]
  | .moduleItem (.exportAll d) =>
    ofAttributes d.attributes ++ (d.exported.toArray.map ofModuleExportName) ++ #[Node.literal d.source]
  | .pattern p => patternChildren p
  | .expr e => exprChildren e
  | .stmt s => stmtChildren s

/-- The ESTree type name. -/
def type : Node → String
  | .identifier _ => "Identifier"
  | .literal _ => "Literal"
  | .privateName _ => "PrivateIdentifier"
  | .templateElement _ => "TemplateElement"
  | .spread _ => "SpreadElement"
  | .property _ | .patternProperty .. => "Property"
  | .classBody _ => "ClassBody"
  | .classMember (.method _) => "MethodDefinition"
  | .classMember (.property _) => "PropertyDefinition"
  | .classMember (.staticBlock _) => "StaticBlock"
  | .declarator _ => "VariableDeclarator"
  | .switchCase _ => "SwitchCase"
  | .catchClause _ => "CatchClause"
  | .importSpecifier (.default _) => "ImportDefaultSpecifier"
  | .importSpecifier (.namespace _) => "ImportNamespaceSpecifier"
  | .importSpecifier (.named ..) => "ImportSpecifier"
  | .importAttribute _ => "ImportAttribute"
  | .exportSpecifier _ => "ExportSpecifier"
  | .moduleItem (.statement s) => (Node.stmt s).type
  | .moduleItem (.import_ _) => "ImportDeclaration"
  | .moduleItem (.exportNamed _) => "ExportNamedDeclaration"
  | .moduleItem (.exportDefault _) => "ExportDefaultDeclaration"
  | .moduleItem (.exportAll _) => "ExportAllDeclaration"
  | .pattern p =>
    match p with
    | .identifier _ => "Identifier"
    | .object _ => "ObjectPattern"
    | .array _ => "ArrayPattern"
    | .rest _ => "RestElement"
    | .assign .. => "AssignmentPattern"
    | .member _ => "MemberExpression"
  | .expr e =>
    match e with
    | .identifier _ => "Identifier"
    | .literal _ => "Literal"
    | .this_ => "ThisExpression"
    | .super => "Super"
    | .array _ => "ArrayExpression"
    | .object _ => "ObjectExpression"
    | .function_ _ => "FunctionExpression"
    | .arrow _ => "ArrowFunctionExpression"
    | .class_ _ => "ClassExpression"
    | .template _ => "TemplateLiteral"
    | .taggedTemplate .. => "TaggedTemplateExpression"
    | .member _ => "MemberExpression"
    | .call .. => "CallExpression"
    | .new .. => "NewExpression"
    | .unary .. => "UnaryExpression"
    | .update .. => "UpdateExpression"
    | .binary .. | .privateIn .. => "BinaryExpression"
    | .logical .. => "LogicalExpression"
    | .assign .. => "AssignmentExpression"
    | .conditional .. => "ConditionalExpression"
    | .sequence _ => "SequenceExpression"
    | .yield .. => "YieldExpression"
    | .await _ => "AwaitExpression"
    | .chain _ => "ChainExpression"
    | .importCall .. => "ImportExpression"
    | .metaProperty .. => "MetaProperty"
    | .unknown type .. => type
  | .stmt s =>
    match s with
    | .expression .. => "ExpressionStatement"
    | .block _ => "BlockStatement"
    | .empty => "EmptyStatement"
    | .debugger => "DebuggerStatement"
    | .declaration (.variable _) => "VariableDeclaration"
    | .declaration (.function_ _) => "FunctionDeclaration"
    | .declaration (.class_ _) => "ClassDeclaration"
    | .return_ _ => "ReturnStatement"
    | .labeled .. => "LabeledStatement"
    | .break_ _ => "BreakStatement"
    | .continue_ _ => "ContinueStatement"
    | .if_ .. => "IfStatement"
    | .switch .. => "SwitchStatement"
    | .throw _ => "ThrowStatement"
    | .try_ .. => "TryStatement"
    | .while_ .. => "WhileStatement"
    | .doWhile .. => "DoWhileStatement"
    | .for_ .. => "ForStatement"
    | .forIn .. => "ForInStatement"
    | .forOf .. => "ForOfStatement"
    | .unknown type .. => type

end Node

end ESTree

end
