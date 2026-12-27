module

public import ESTree.Syntax

@[expose] public section

/-!
# Writing the annotated ESTree

The inverse of `Decode.lean`: the JSON the dumper wrote, with the folded `BlockStatement` and `ClassBody` nodes put
back. An optional field the tree leaves empty is not written.
-/

open Lean (Json JsonNumber)

namespace ESTree.Encode

def node (type : String) (fields : List (String × Json)) : Json :=
  Json.mkObj (("type", .str type) :: fields)

def opt (o : Option α) (f : α → Json) : Json :=
  match o with
  | some a => f a
  | none => .null

def arr (a : Array α) (f : α → Json) : Json :=
  .arr (a.map f)

/-- Insert `start` and `end` into an encoded node. -/
def withSpan (s : Option Span) (j : Json) : Json :=
  match s, j with
  | some ⟨start, stop⟩, .obj kvs => .obj ((kvs.insert "start" (.num start)).insert "end" (.num stop))
  | _, _ => j

def identifier (id : Identifier) : Json :=
  let resolution : List (String × Json) :=
    match id.binding with
    | none => []
    | some .module => [("k", "T")]
    | some .nested => [("k", "L")]
    | some .global => [("k", "G")]
    | some .imported => [("k", "V")]
  node "Identifier"
    ([("name", .str id.name)] ++ resolution ++ (id.binder.toList.map fun b => ("b", .num b)) ++
      (if id.declares then [("d", .num 1)] else []))

def privateName (name : String) : Json :=
  node "PrivateIdentifier" [("name", .str name)]

def literalKey : LiteralKey → String
  | .null => "null"
  | .bool b => s!"b:{b}"
  | .number n => "n:" ++ n
  | .bigint n => s!"bi:{n}"
  | .string s => "s:" ++ s
  | .illFormed points => "s16:" ++ String.intercalate "," (points.map fun cp => String.ofList (Nat.toDigits 16 cp))
  | .regex r => "r:" ++ r.pattern ++ "/" ++ r.flags

def literal (l : Literal) : Json :=
  let value : List (String × Json) :=
    match l.value with
    | none => []
    | some .null => [("value", .null)]
    | some (.bool b) => [("value", .bool b)]
    | some (.number n) => [("value", .num n)]
    | some (.string s) => [("value", .str s)]
  withSpan l.span <| node "Literal"
    ((l.key.toList.map fun k => ("lit", .str (literalKey k))) ++ (l.raw.toList.map fun r => ("raw", .str r)) ++ value ++
      (l.regex.toList.map fun r => ("regex", Json.mkObj [("pattern", .str r.pattern), ("flags", .str r.flags)])) ++
      (l.bigint.toList.map fun b => ("bigint", .str b)))

def templateElement (t : TemplateElement) : Json :=
  node "TemplateElement"
    ([("value", Json.mkObj [("raw", .str t.raw), ("cooked", opt t.cooked .str)]), ("tail", .bool t.tail)] ++
      (if t.cookedWellFormed then [] else [("cookedWellFormed", .bool false)]) ++
      (if t.rawWellFormed then [] else [("rawWellFormed", .bool false)]))

def moduleExportName : ModuleExportName → Json
  | .identifier id => identifier id
  | .string l => literal l

/-- `computed` and `key` of a property, method or member. -/
def keyFields (key : Json) (computed : Bool) : List (String × Json) :=
  [("computed", .bool computed), ("key", key)]

mutual

partial def expr : Expr → Json
  | .identifier id => identifier id
  | .literal l => literal l
  | .this_ => node "ThisExpression" []
  | .super => node "Super" []
  | .array elements => node "ArrayExpression" [("elements", arr elements fun e => opt e element)]
  | .object members => node "ObjectExpression" [("properties", arr members objectMember)]
  | .function_ f => function_ "FunctionExpression" f
  | .arrow f => function_ "ArrowFunctionExpression" f
  | .class_ c => class_ "ClassExpression" c
  | .template t => templateLiteral t
  | .taggedTemplate tag quasi => node "TaggedTemplateExpression" [("tag", expr tag), ("quasi", templateLiteral quasi)]
  | .member m => member m
  | .call callee args optional =>
    node "CallExpression" [("callee", expr callee), ("arguments", arr args element), ("optional", .bool optional)]
  | .new callee args => node "NewExpression" [("callee", expr callee), ("arguments", arr args element)]
  | .unary op argument =>
    node "UnaryExpression" [("operator", .str op.toString), ("prefix", .bool true), ("argument", expr argument)]
  | .update op prefix_ argument =>
    node "UpdateExpression"
      [("operator", .str (match op with | .increment => "++" | .decrement => "--")), ("prefix", .bool prefix_),
        ("argument", expr argument)]
  | .binary op left right =>
    node "BinaryExpression" [("left", expr left), ("operator", .str op.toString), ("right", expr right)]
  | .privateIn name right =>
    node "BinaryExpression" [("left", privateName name), ("operator", "in"), ("right", expr right)]
  | .logical op left right =>
    node "LogicalExpression" [("left", expr left), ("operator", .str op.toString), ("right", expr right)]
  | .assign op left right =>
    node "AssignmentExpression" [("operator", .str op.toString), ("left", pattern left), ("right", expr right)]
  | .conditional test consequent alternate =>
    node "ConditionalExpression" [("test", expr test), ("consequent", expr consequent), ("alternate", expr alternate)]
  | .sequence expressions => node "SequenceExpression" [("expressions", arr expressions expr)]
  | .yield argument delegate => node "YieldExpression" [("delegate", .bool delegate), ("argument", opt argument expr)]
  | .await argument => node "AwaitExpression" [("argument", expr argument)]
  | .chain expression => node "ChainExpression" [("expression", expr expression)]
  | .importCall source options => node "ImportExpression" [("source", expr source), ("options", opt options expr)]
  | .metaProperty meta_ property => node "MetaProperty" [("meta", identifier meta_), ("property", identifier property)]
  | .unknown type s _ => withSpan s (node type [])

partial def element : Element → Json
  | .expr e => expr e
  | .spread argument => node "SpreadElement" [("argument", expr argument)]

partial def member (m : MemberExpression) : Json :=
  let (property, computed) :=
    match m.property with
    | .identifier id => (identifier id, false)
    | .privateName name => (privateName name, false)
    | .computed e => (expr e, true)
  node "MemberExpression"
    [("object", expr m.object), ("property", property), ("computed", .bool computed), ("optional", .bool m.optional)]

partial def propertyKey : PropertyKey → List (String × Json)
  | .identifier id => keyFields (identifier id) false
  | .literal l => keyFields (literal l) false
  | .privateName name => keyFields (privateName name) false
  | .computed e => keyFields (expr e) true

partial def objectMember : ObjectMember → Json
  | .spread argument => node "SpreadElement" [("argument", expr argument)]
  | .property p =>
    withSpan p.span <| node "Property"
      ([("method", .bool p.method), ("shorthand", .bool p.shorthand), ("value", expr p.value),
          ("kind", .str (match p.kind with | .init => "init" | .get => "get" | .set => "set"))] ++
        propertyKey p.key)

partial def templateLiteral (t : TemplateLiteral) : Json :=
  node "TemplateLiteral" [("expressions", arr t.expressions expr), ("quasis", arr t.quasis templateElement)]

partial def function_ (type : String) (f : Function) : Json :=
  let (body, expression) :=
    match f.body with
    | .block stmts => (block stmts, false)
    | .expression e => (expr e, true)
  withSpan f.span <| node type
    ([("id", opt f.id identifier), ("expression", .bool expression), ("generator", .bool f.generator),
        ("async", .bool f.async), ("params", arr f.params pattern), ("body", body)] ++
      (f.opaqueCaptures.toList.map fun names => ("opaqueCaptures", arr names .str)))

partial def block (stmts : Array Stmt) : Json :=
  node "BlockStatement" [("body", arr stmts stmt)]

partial def class_ (type : String) (c : Class) : Json :=
  withSpan c.span <| node type
    [("id", opt c.id identifier), ("superClass", opt c.superClass expr),
      ("body", node "ClassBody" [("body", arr c.body classMember)])]

partial def classMember : ClassMember → Json
  | .method m =>
    withSpan m.span <| node "MethodDefinition"
      ([("static", .bool m.static), ("value", function_ "FunctionExpression" m.value),
          ("kind", .str (match m.kind with
            | .constructor => "constructor" | .method => "method" | .get => "get" | .set => "set"))] ++
        propertyKey m.key)
  | .property p =>
    node "PropertyDefinition" ([("static", .bool p.static), ("value", opt p.value expr)] ++ propertyKey p.key)
  | .staticBlock body => node "StaticBlock" [("body", arr body stmt)]

partial def pattern : Pattern → Json
  | .identifier id => identifier id
  | .object properties => node "ObjectPattern" [("properties", arr properties patternProperty)]
  | .array elements => node "ArrayPattern" [("elements", arr elements fun e => opt e pattern)]
  | .rest argument => node "RestElement" [("argument", pattern argument)]
  | .assign left right => node "AssignmentPattern" [("left", pattern left), ("right", expr right)]
  | .member m => member m

partial def patternProperty : PatternProperty → Json
  | .rest argument => node "RestElement" [("argument", pattern argument)]
  | .property key value shorthand =>
    node "Property"
      ([("method", .bool false), ("shorthand", .bool shorthand), ("value", pattern value), ("kind", "init")] ++
        propertyKey key)

partial def variableDeclaration (d : VariableDeclaration) : Json :=
  node "VariableDeclaration"
    [("kind", .str d.kind.toString), ("declarations", arr d.declarations fun v =>
      withSpan v.span <| node "VariableDeclarator" [("id", pattern v.id), ("init", opt v.init expr)])]

partial def declaration : Declaration → Json
  | .variable d => variableDeclaration d
  | .function_ f => function_ "FunctionDeclaration" f
  | .class_ c => class_ "ClassDeclaration" c

partial def stmt : Stmt → Json
  | .expression e directive =>
    node "ExpressionStatement" ([("expression", expr e)] ++ directive.toList.map fun d => ("directive", .str d))
  | .block body => block body
  | .empty => node "EmptyStatement" []
  | .debugger => node "DebuggerStatement" []
  | .declaration d => declaration d
  | .return_ argument => node "ReturnStatement" [("argument", opt argument expr)]
  | .labeled label body => node "LabeledStatement" [("label", identifier label), ("body", stmt body)]
  | .break_ label => node "BreakStatement" [("label", opt label identifier)]
  | .continue_ label => node "ContinueStatement" [("label", opt label identifier)]
  | .if_ test consequent alternate =>
    node "IfStatement" [("test", expr test), ("consequent", stmt consequent), ("alternate", opt alternate stmt)]
  | .switch discriminant cases =>
    node "SwitchStatement"
      [("discriminant", expr discriminant), ("cases", arr cases fun c =>
        node "SwitchCase" [("test", opt c.test expr), ("consequent", arr c.consequent stmt)])]
  | .throw argument => node "ThrowStatement" [("argument", expr argument)]
  | .try_ body handler finalizer =>
    node "TryStatement"
      [("block", block body),
        ("handler", opt handler fun h => node "CatchClause" [("param", opt h.param pattern), ("body", block h.body)]),
        ("finalizer", opt finalizer block)]
  | .while_ test body => node "WhileStatement" [("test", expr test), ("body", stmt body)]
  | .doWhile body test => node "DoWhileStatement" [("body", stmt body), ("test", expr test)]
  | .for_ init test update body =>
    node "ForStatement"
      [("init", opt init fun | .variable d => variableDeclaration d | .expr e => expr e), ("test", opt test expr),
        ("update", opt update expr), ("body", stmt body)]
  | .forIn left right body => node "ForInStatement" [("left", forLeft left), ("right", expr right), ("body", stmt body)]
  | .forOf await left right body =>
    node "ForOfStatement"
      [("await", .bool await), ("left", forLeft left), ("right", expr right), ("body", stmt body)]
  | .unknown type s _ => withSpan s (node type [])

partial def forLeft : ForLeft → Json
  | .variable d => variableDeclaration d
  | .pattern p => pattern p

end

def attributes (a : Array ImportAttribute) : Json :=
  arr a fun a => node "ImportAttribute" [("key", moduleExportName a.key), ("value", literal a.value)]

def moduleItem : ModuleItem → Json
  | .statement s => stmt s
  | .import_ d =>
    node "ImportDeclaration"
      [("specifiers", arr d.specifiers fun
          | .default l => node "ImportDefaultSpecifier" [("local", identifier l)]
          | .namespace l => node "ImportNamespaceSpecifier" [("local", identifier l)]
          | .named imported l =>
            node "ImportSpecifier" [("imported", moduleExportName imported), ("local", identifier l)]),
        ("source", literal d.source), ("attributes", attributes d.attributes)]
  | .exportNamed d =>
    node "ExportNamedDeclaration"
      [("declaration", opt d.declaration declaration),
        ("specifiers", arr d.specifiers fun s =>
          node "ExportSpecifier" [("local", moduleExportName s.local_), ("exported", moduleExportName s.exported)]),
        ("source", opt d.source literal), ("attributes", attributes d.attributes)]
  | .exportDefault d =>
    node "ExportDefaultDeclaration"
      [("declaration", match d with
        | .function_ f => function_ "FunctionDeclaration" f
        | .class_ c => class_ "ClassDeclaration" c
        | .expression e => expr e)]
  | .exportAll d =>
    node "ExportAllDeclaration"
      [("exported", opt d.exported moduleExportName), ("source", literal d.source),
        ("attributes", attributes d.attributes)]

def topLevel (t : TopLevel) : Json :=
  withSpan t.span (moduleItem t.item)

def program (p : Program) : Json :=
  node "Program"
    ([("body", arr p.body topLevel),
        ("sourceType", .str (match p.sourceType with | .module => "module" | .script => "script"))] ++
      (p.sourceText.toList.map fun t => ("sourceText", .str t)) ++
      (p.annotationVersion.toList.map fun v => ("annotationVersion", .num v)) ++
      (p.hashbang.toList.map fun h => ("hashbang", .str h)))

end ESTree.Encode

end
