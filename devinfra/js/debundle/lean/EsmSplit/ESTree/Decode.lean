import EsmSplit.ESTree.Syntax

/-!
# Reading the annotated ESTree

One pass over the JSON builds the tree of `Syntax.lean`. A missing required field, a field of the wrong JSON type, an
operator or a `kind` outside ESTree, or a known node type where its parent does not allow it is an error that names
the path to the node, such as `body[3].declarations[0].init: CallExpression: missing field "callee"`. Fields the model
does not read are ignored; `test_estree_round_trip` checks that the model reads all that the dumper writes.
-/

open Lean (Json JsonNumber)

namespace ESTree.Decode

abbrev D := Except String

/-- Prefix an error from a child with the field that holds it. -/
@[inline] private def inField (key : String) (x : D α) : D α :=
  x.mapError fun e => "." ++ key ++ (if e.startsWith "[" || e.startsWith "." then e else ": " ++ e)

@[inline] private def inIndex (i : Nat) (x : D α) : D α :=
  x.mapError fun e => s!"[{i}]" ++ (if e.startsWith "[" || e.startsWith "." then e else ": " ++ e)

private def typeOf (j : Json) : D String := do
  let .obj kvs := j | throw "expected a node object"
  let some (.str t) := kvs.get? "type" | throw "missing node type"
  return t

/-- A field the producer always writes, possibly `null`. -/
@[inline] private def field (j : Json) (key : String) : D Json :=
  match j.getObjVal? key with
  | .ok v => pure v
  | .error _ => throw s!"missing field \"{key}\""

/-- A field the producer writes only sometimes. -/
@[inline] private def optional (j : Json) (key : String) : Option Json :=
  (j.getObjVal? key).toOption

private def string (j : Json) (key : String) : D String := do
  match ← field j key with
  | .str s => pure s
  | _ => throw s!"field \"{key}\" is not a string"

private def bool (j : Json) (key : String) : D Bool := do
  match ← field j key with
  | .bool b => pure b
  | _ => throw s!"field \"{key}\" is not a boolean"

private def array (j : Json) (key : String) : D (Array Json) := do
  match ← field j key with
  | .arr a => pure a
  | _ => throw s!"field \"{key}\" is not an array"

private def optString (j : Json) (key : String) : D (Option String) :=
  match optional j key with
  | none => pure none
  | some (.str s) => pure (some s)
  | some _ => throw s!"field \"{key}\" is not a string"

private def optNat (j : Json) (key : String) : D (Option Nat) :=
  match optional j key with
  | none => pure none
  | some v => (some <$> v.getNat?).mapError fun _ => s!"field \"{key}\" is not a natural number"

/-- Map an array field, naming the index of a failing element. -/
@[inline] private def elements (j : Json) (key : String) (f : Json → D α) : D (Array α) := do
  let items ← array j key
  inField key do
    let mut out := Array.mkEmpty items.size
    for h : i in [:items.size] do
      out := out.push (← inIndex i (f items[i]))
    return out

/-- A nullable child. -/
@[inline] private def nullable (j : Json) (key : String) (f : Json → D α) : D (Option α) := do
  match ← field j key with
  | .null => pure none
  | v => inField key (some <$> f v)

@[inline] private def child (j : Json) (key : String) (f : Json → D α) : D α := do
  let v ← field j key
  inField key (f v)

def span (j : Json) : D (Option Span) := do
  match ← optNat j "start", ← optNat j "end" with
  | some start, some stop => pure (some ⟨start, stop⟩)
  | none, none => pure none
  | _, _ => throw "a node has only one of \"start\" and \"end\""

def identifier (j : Json) : D Identifier := do
  let t ← typeOf j
  unless t == "Identifier" do throw s!"expected an Identifier, found {t}"
  let binding ←
    match ← optString j "k" with
    | none => pure none
    | some "T" => pure (some .module)
    | some "L" => pure (some .nested)
    | some "G" => pure (some .global)
    | some "V" => pure (some .imported)
    | some k => throw s!"Identifier: unknown resolution \"{k}\""
  let declares ←
    match optional j "d" with
    | none => pure false
    | some (1 : Nat) => pure true
    | some _ => throw "Identifier: field \"d\" is not 1"
  return { name := ← string j "name", binding, binder := ← optNat j "b", declares }

private def privateName (j : Json) : D String := do
  let t ← typeOf j
  unless t == "PrivateIdentifier" do throw s!"expected a PrivateIdentifier, found {t}"
  string j "name"

def literal (j : Json) : D Literal := do
  let t ← typeOf j
  unless t == "Literal" do throw s!"expected a Literal, found {t}"
  let value ←
    match optional j "value" with
    | none => pure none
    | some .null => pure (some .null)
    | some (.bool b) => pure (some (.bool b))
    | some (.num n) => pure (some (.number n))
    | some (.str s) => pure (some (.string s))
    | some _ => throw "Literal: field \"value\" is not a scalar"
  let key ← optString j "lit"
  if key.isNone && value.isNone then throw "Literal: neither \"lit\" nor \"value\""
  let regex ←
    match optional j "regex" with
    | none => pure none
    | some r => inField "regex" do pure (some ⟨← string r "pattern", ← string r "flags"⟩)
  return { key, raw := ← optString j "raw", value, regex, bigint := ← optString j "bigint" }

private def templateElement (j : Json) : D TemplateElement := do
  let t ← typeOf j
  unless t == "TemplateElement" do throw s!"expected a TemplateElement, found {t}"
  let value ← field j "value"
  let cooked ←
    inField "value" do
      match ← field value "cooked" with
      | .null => pure none
      | .str s => pure (some s)
      | _ => throw "field \"cooked\" is not a string"
  let flag (key : String) : D Bool :=
    match optional j key with
    | none => pure true
    | some (.bool b) => pure b
    | some _ => throw s!"field \"{key}\" is not a boolean"
  return {
    raw := ← inField "value" (string value "raw"), cooked, tail := ← bool j "tail",
    cookedWellFormed := ← flag "cookedWellFormed", rawWellFormed := ← flag "rawWellFormed" }

def unaryOperator : String → D UnaryOperator
  | "-" => pure .minus | "+" => pure .plus | "!" => pure .not | "~" => pure .bitNot
  | "typeof" => pure .typeof | "void" => pure .void | "delete" => pure .delete
  | op => throw s!"unknown unary operator {op}"

def binaryOperator : String → D BinaryOperator
  | "==" => pure .eq | "!=" => pure .ne | "===" => pure .strictEq | "!==" => pure .strictNe
  | "<" => pure .lt | "<=" => pure .le | ">" => pure .gt | ">=" => pure .ge
  | "<<" => pure .shl | ">>" => pure .shr | ">>>" => pure .ushr
  | "+" => pure .add | "-" => pure .sub | "*" => pure .mul | "/" => pure .div | "%" => pure .mod
  | "**" => pure .exp | "|" => pure .bitOr | "^" => pure .bitXor | "&" => pure .bitAnd
  | "in" => pure .in_ | "instanceof" => pure .instanceof
  | op => throw s!"unknown binary operator {op}"

def logicalOperator : String → D LogicalOperator
  | "||" => pure .or | "&&" => pure .and | "??" => pure .nullish
  | op => throw s!"unknown logical operator {op}"

def assignmentOperator (op : String) : D AssignmentOperator := do
  if op == "=" then return .assign
  let some base := op.dropSuffix? "=" | throw s!"unknown assignment operator {op}"
  let base := base.toString
  if let .ok l := logicalOperator base then return .logical l
  match binaryOperator base with
  | .ok b =>
    if [.eq, .ne, .strictEq, .strictNe, .lt, .le, .gt, .ge, .in_, .instanceof].contains b then
      throw s!"unknown assignment operator {op}"
    return .binary b
  | .error _ => throw s!"unknown assignment operator {op}"

private def variableKind : String → D VariableKind
  | "var" => pure .var | "let" => pure .let_ | "const" => pure .const
  | "using" => pure .using | "await using" => pure .awaitUsing
  | k => throw s!"unknown declaration kind {k}"

/-- A module request or a quoted import or export name. -/
private def stringLiteral (j : Json) : D Literal := do
  let l ← literal j
  if l.string?.isNone then throw "expected a string literal"
  return l

private def moduleExportName (j : Json) : D ModuleExportName := do
  match ← typeOf j with
  | "Identifier" => .identifier <$> identifier j
  | "Literal" => .string <$> stringLiteral j
  | t => throw s!"expected an Identifier or a string Literal, found {t}"

/-- Every identifier below a node, in field-name order. -/
private partial def identifiersBelow (j : Json) (acc : Array Identifier) : D (Array Identifier) := do
  match j with
  | .obj kvs =>
    if kvs.get? "type" == some (.str "Identifier") then return acc.push (← identifier j)
    kvs.foldlM (fun acc _ v => identifiersBelow v acc) acc
  | .arr items => items.foldlM (fun acc v => identifiersBelow v acc) acc
  | _ => pure acc

private def unknownParts (j : Json) : D (Option Span × Array Identifier) := do
  return (← span j, ← identifiersBelow j #[])

mutual

partial def expr (j : Json) : D Expr := do
  let t ← typeOf j
  (exprOf t j).mapError fun e => if e.startsWith "[" || e.startsWith "." then e else s!"{t}: {e}"

private partial def exprOf (t : String) (j : Json) : D Expr := do
  match t with
  | "Identifier" => .identifier <$> identifier j
  | "Literal" => .literal <$> literal j
  | "ThisExpression" => pure .this_
  | "Super" => pure .super
  | "ArrayExpression" =>
    .array <$> elements j "elements" fun e => if e == .null then pure none else some <$> element e
  | "ObjectExpression" => .object <$> elements j "properties" objectMember
  | "FunctionExpression" => .function_ <$> function_ j
  | "ArrowFunctionExpression" => .arrow <$> function_ j
  | "ClassExpression" => .class_ <$> class_ j
  | "TemplateLiteral" => .template <$> templateLiteral j
  | "TaggedTemplateExpression" =>
    return .taggedTemplate (← child j "tag" expr) (← child j "quasi" templateLiteral)
  | "MemberExpression" => .member <$> member j
  | "CallExpression" =>
    return .call (← child j "callee" expr) (← elements j "arguments" element) (← bool j "optional")
  | "NewExpression" => return .new (← child j "callee" expr) (← elements j "arguments" element)
  | "UnaryExpression" =>
    unless ← bool j "prefix" do throw "a unary operator is a prefix"
    return .unary (← string j "operator" >>= unaryOperator) (← child j "argument" expr)
  | "UpdateExpression" =>
    let op ←
      match ← string j "operator" with
      | "++" => pure UpdateOperator.increment
      | "--" => pure .decrement
      | op => throw s!"unknown update operator {op}"
    return .update op (← bool j "prefix") (← child j "argument" expr)
  | "BinaryExpression" =>
    let op ← string j "operator" >>= binaryOperator
    let left ← field j "left"
    if (← inField "left" (typeOf left)) == "PrivateIdentifier" then
      unless op == .in_ do throw "a private name is only the left operand of `in`"
      return .privateIn (← child j "left" privateName) (← child j "right" expr)
    return .binary op (← child j "left" expr) (← child j "right" expr)
  | "LogicalExpression" =>
    return .logical (← string j "operator" >>= logicalOperator) (← child j "left" expr)
      (← child j "right" expr)
  | "AssignmentExpression" =>
    return .assign (← string j "operator" >>= assignmentOperator) (← child j "left" pattern)
      (← child j "right" expr)
  | "ConditionalExpression" =>
    return .conditional (← child j "test" expr) (← child j "consequent" expr) (← child j "alternate" expr)
  | "SequenceExpression" => .sequence <$> elements j "expressions" expr
  | "YieldExpression" => return .yield (← nullable j "argument" expr) (← bool j "delegate")
  | "AwaitExpression" => .await <$> child j "argument" expr
  | "ChainExpression" => .chain <$> child j "expression" expr
  | "ImportExpression" =>
    let options ←
      match optional j "options" with
      | none | some .null => pure none
      | some o => some <$> inField "options" (expr o)
    let source ← child j "source" fun s => do
      match ← expr s with
      | .literal l => return .literal { l with span := ← span s }
      | e => return e
    return .importCall source options
  | "MetaProperty" => return .metaProperty (← child j "meta" identifier) (← child j "property" identifier)
  | "SpreadElement" | "Property" | "TemplateElement" | "PrivateIdentifier" | "ObjectPattern" | "ArrayPattern"
  | "RestElement" | "AssignmentPattern" | "ClassBody" | "MethodDefinition" | "PropertyDefinition" | "StaticBlock"
  | "VariableDeclarator" | "SwitchCase" | "CatchClause" | "Program" =>
    throw "not an expression"
  | _ =>
    if t.endsWith "Statement" || t.endsWith "Declaration" || t.endsWith "Specifier" then throw "not an expression"
    let (s, ids) ← unknownParts j
    return .unknown t s ids

private partial def element (j : Json) : D Element := do
  if (← typeOf j) == "SpreadElement" then
    return .spread (← child j "argument" expr)
  .expr <$> expr j

private partial def member (j : Json) : D MemberExpression := do
  let computed ← bool j "computed"
  let p ← field j "property"
  let property ←
    inField "property" do
      if computed then
        .computed <$> expr p
      else
        match ← typeOf p with
        | "Identifier" => .identifier <$> identifier p
        | "PrivateIdentifier" => .privateName <$> privateName p
        | t => throw s!"expected a member name, found {t}"
  return { object := ← child j "object" expr, property, optional := ← bool j "optional" }

private partial def propertyKey (j : Json) : D PropertyKey := do
  let computed ← bool j "computed"
  let k ← field j "key"
  inField "key" do
    if computed then
      .computed <$> expr k
    else
      match ← typeOf k with
      | "Identifier" => .identifier <$> identifier k
      | "Literal" => .literal <$> literal k
      | "PrivateIdentifier" => .privateName <$> privateName k
      | t => throw s!"expected a property name, found {t}"

private partial def objectMember (j : Json) : D ObjectMember := do
  match ← typeOf j with
  | "SpreadElement" => .spread <$> child j "argument" expr
  | "Property" =>
    let kind ←
      match ← string j "kind" with
      | "init" => pure PropertyKind.init
      | "get" => pure .get
      | "set" => pure .set
      | k => throw s!"Property: unknown kind {k}"
    return .property {
      span := ← span j, key := ← propertyKey j, value := ← child j "value" expr, kind,
      method := ← bool j "method", shorthand := ← bool j "shorthand" }
  | t => throw s!"expected a Property or a SpreadElement, found {t}"

private partial def templateLiteral (j : Json) : D TemplateLiteral := do
  let t ← typeOf j
  unless t == "TemplateLiteral" do throw s!"expected a TemplateLiteral, found {t}"
  return { quasis := ← elements j "quasis" templateElement, expressions := ← elements j "expressions" expr }

partial def function_ (j : Json) : D Function := do
  let expression ← bool j "expression"
  let b ← field j "body"
  let body ←
    inField "body" do
      if expression then .expression <$> expr b else .block <$> block b
  let opaqueCaptures ←
    match optional j "opaqueCaptures" with
    | none => pure none
    | some _ => some <$> elements j "opaqueCaptures" fun
      | .str s => pure s
      | _ => throw "a capture is not a name"
  return {
    span := ← span j, id := ← nullable j "id" identifier, params := ← elements j "params" pattern, body,
    generator := ← bool j "generator", async := ← bool j "async", opaqueCaptures }

/-- The statements of a `BlockStatement`. -/
private partial def block (j : Json) : D (Array Stmt) := do
  let t ← typeOf j
  unless t == "BlockStatement" do throw s!"expected a BlockStatement, found {t}"
  elements j "body" stmt

partial def class_ (j : Json) : D Class := do
  let b ← field j "body"
  let body ←
    inField "body" do
      let t ← typeOf b
      unless t == "ClassBody" do throw s!"expected a ClassBody, found {t}"
      elements b "body" classMember
  return { span := ← span j, id := ← nullable j "id" identifier, superClass := ← nullable j "superClass" expr, body }

private partial def classMember (j : Json) : D ClassMember := do
  let t ← typeOf j
  let member : D ClassMember :=
    match t with
    | "MethodDefinition" => do
      let kind ←
        match ← string j "kind" with
        | "constructor" => pure MethodKind.constructor
        | "method" => pure .method
        | "get" => pure .get
        | "set" => pure .set
        | k => throw s!"unknown method kind {k}"
      let value ←
        child j "value" fun v => do
          let vt ← typeOf v
          unless vt == "FunctionExpression" do throw s!"expected a FunctionExpression, found {vt}"
          function_ v
      return .method { span := ← span j, key := ← propertyKey j, kind, static := ← bool j "static", value }
    | "PropertyDefinition" =>
      return .property { key := ← propertyKey j, value := ← nullable j "value" expr, static := ← bool j "static" }
    | "StaticBlock" => .staticBlock <$> elements j "body" stmt
    | _ => throw "expected a class member"
  member.mapError fun e => if e.startsWith "[" || e.startsWith "." then e else s!"{t}: {e}"

partial def pattern (j : Json) : D Pattern := do
  let t ← typeOf j
  let p : D Pattern :=
    match t with
    | "Identifier" => .identifier <$> identifier j
    | "ObjectPattern" => .object <$> elements j "properties" patternProperty
    | "ArrayPattern" =>
      .array <$> elements j "elements" fun e => if e == .null then pure none else some <$> pattern e
    | "RestElement" => .rest <$> child j "argument" pattern
    | "AssignmentPattern" => return .assign (← child j "left" pattern) (← child j "right" expr)
    | "MemberExpression" => .member <$> member j
    | _ => throw "not a pattern"
  p.mapError fun e => if e.startsWith "[" || e.startsWith "." then e else s!"{t}: {e}"

private partial def patternProperty (j : Json) : D PatternProperty := do
  match ← typeOf j with
  | "RestElement" => .rest <$> child j "argument" pattern
  | "Property" =>
    unless (← string j "kind") == "init" && !(← bool j "method") do
      throw "Property: a pattern property is neither a method nor an accessor"
    return .property (← propertyKey j) (← child j "value" pattern) (← bool j "shorthand")
  | t => throw s!"expected a Property or a RestElement, found {t}"

private partial def variableDeclaration (j : Json) : D VariableDeclaration := do
  let t ← typeOf j
  unless t == "VariableDeclaration" do throw s!"expected a VariableDeclaration, found {t}"
  return {
    kind := ← string j "kind" >>= variableKind,
    declarations := ← elements j "declarations" fun d => do
      let dt ← typeOf d
      unless dt == "VariableDeclarator" do throw s!"expected a VariableDeclarator, found {dt}"
      return { span := ← span d, id := ← child d "id" pattern, init := ← nullable d "init" expr } }

/-- A `VariableDeclaration`, `FunctionDeclaration` or `ClassDeclaration`, if `j` is one. -/
private partial def declaration? (t : String) (j : Json) : Option (D Declaration) :=
  match t with
  | "VariableDeclaration" => some (.variable <$> variableDeclaration j)
  | "FunctionDeclaration" => some (.function_ <$> function_ j)
  | "ClassDeclaration" => some (.class_ <$> class_ j)
  | _ => none

partial def declaration (j : Json) : D Declaration := do
  let t ← typeOf j
  let some d := declaration? t j | throw s!"expected a declaration, found {t}"
  d.mapError fun e => if e.startsWith "[" || e.startsWith "." then e else s!"{t}: {e}"

partial def stmt (j : Json) : D Stmt := do
  let t ← typeOf j
  (stmtOf t j).mapError fun e => if e.startsWith "[" || e.startsWith "." then e else s!"{t}: {e}"

private partial def stmtOf (t : String) (j : Json) : D Stmt := do
  if let some d := declaration? t j then return .declaration (← d)
  match t with
  | "ExpressionStatement" => return .expression (← child j "expression" expr) (← optString j "directive")
  | "BlockStatement" => .block <$> elements j "body" stmt
  | "EmptyStatement" => pure .empty
  | "DebuggerStatement" => pure .debugger
  | "ReturnStatement" => .return_ <$> nullable j "argument" expr
  | "LabeledStatement" => return .labeled (← child j "label" identifier) (← child j "body" stmt)
  | "BreakStatement" => .break_ <$> nullable j "label" identifier
  | "ContinueStatement" => .continue_ <$> nullable j "label" identifier
  | "IfStatement" =>
    return .if_ (← child j "test" expr) (← child j "consequent" stmt) (← nullable j "alternate" stmt)
  | "SwitchStatement" =>
    return .switch (← child j "discriminant" expr) (← elements j "cases" fun c => do
      let ct ← typeOf c
      unless ct == "SwitchCase" do throw s!"expected a SwitchCase, found {ct}"
      return { test := ← nullable c "test" expr, consequent := ← elements c "consequent" stmt })
  | "ThrowStatement" => .throw <$> child j "argument" expr
  | "TryStatement" =>
    let handler ←
      nullable j "handler" fun h => do
        let ht ← typeOf h
        unless ht == "CatchClause" do throw s!"expected a CatchClause, found {ht}"
        return { param := ← nullable h "param" pattern, body := ← child h "body" block }
    return .try_ (← child j "block" block) handler (← nullable j "finalizer" block)
  | "WhileStatement" => return .while_ (← child j "test" expr) (← child j "body" stmt)
  | "DoWhileStatement" => return .doWhile (← child j "body" stmt) (← child j "test" expr)
  | "ForStatement" =>
    let init ←
      nullable j "init" fun i => do
        if (← typeOf i) == "VariableDeclaration" then .variable <$> variableDeclaration i else .expr <$> expr i
    return .for_ init (← nullable j "test" expr) (← nullable j "update" expr) (← child j "body" stmt)
  | "ForInStatement" => return .forIn (← child j "left" forLeft) (← child j "right" expr) (← child j "body" stmt)
  | "ForOfStatement" =>
    return .forOf (← bool j "await") (← child j "left" forLeft) (← child j "right" expr) (← child j "body" stmt)
  | "ImportDeclaration" | "ExportNamedDeclaration" | "ExportDefaultDeclaration" | "ExportAllDeclaration" =>
    throw "a module declaration is only a top-level statement"
  | _ =>
    if t.endsWith "Expression" || t.endsWith "Pattern" || t.endsWith "Specifier" || t == "Identifier" ||
        t == "Literal" || t == "Program" then
      throw "not a statement"
    let (s, ids) ← unknownParts j
    return .unknown t s ids

private partial def forLeft (j : Json) : D ForLeft := do
  if (← typeOf j) == "VariableDeclaration" then
    return .variable (← variableDeclaration j)
  .pattern <$> pattern j

end

private def attributes (j : Json) : D (Array ImportAttribute) :=
  elements j "attributes" fun a => do
    let t ← typeOf a
    unless t == "ImportAttribute" do throw s!"expected an ImportAttribute, found {t}"
    return { key := ← child a "key" moduleExportName, value := ← child a "value" literal }

private def importSpecifier (j : Json) : D ImportSpecifier := do
  match ← typeOf j with
  | "ImportDefaultSpecifier" => .default <$> child j "local" identifier
  | "ImportNamespaceSpecifier" => .namespace <$> child j "local" identifier
  | "ImportSpecifier" => return .named (← child j "imported" moduleExportName) (← child j "local" identifier)
  | t => throw s!"expected an import specifier, found {t}"

private def moduleItemOf (t : String) (j : Json) : D ModuleItem := do
  match t with
  | "ImportDeclaration" =>
    return .import_ {
      specifiers := ← elements j "specifiers" importSpecifier, source := ← child j "source" stringLiteral,
      attributes := ← attributes j }
  | "ExportNamedDeclaration" =>
    return .exportNamed {
      declaration := ← nullable j "declaration" declaration,
      specifiers := ← elements j "specifiers" fun s => do
        let st ← typeOf s
        unless st == "ExportSpecifier" do throw s!"expected an ExportSpecifier, found {st}"
        return { local_ := ← child s "local" moduleExportName, exported := ← child s "exported" moduleExportName },
      source := ← nullable j "source" stringLiteral, attributes := ← attributes j }
  | "ExportDefaultDeclaration" =>
    .exportDefault <$> child j "declaration" fun d => do
      match ← typeOf d with
      | "FunctionDeclaration" => .function_ <$> function_ d
      | "ClassDeclaration" => .class_ <$> class_ d
      | _ => .expression <$> expr d
  | "ExportAllDeclaration" =>
    return .exportAll {
      exported := ← nullable j "exported" moduleExportName, source := ← child j "source" stringLiteral,
      attributes := ← attributes j }
  | _ => .statement <$> stmtOf t j

def topLevel (j : Json) : D TopLevel := do
  let t ← typeOf j
  let item ← (moduleItemOf t j).mapError fun e => if e.startsWith "[" || e.startsWith "." then e else s!"{t}: {e}"
  return { span := ← span j, item }

def program (j : Json) : D Program := do
  let t ← typeOf j
  unless t == "Program" do throw s!"expected a Program, found {t}"
  let sourceType ←
    match ← string j "sourceType" with
    | "module" => pure SourceType.module
    | "script" => pure .script
    | s => throw s!"Program: unknown sourceType {s}"
  return {
    body := ← elements j "body" topLevel, sourceType, sourceText := ← optString j "sourceText",
    annotationVersion := ← optNat j "annotationVersion", hashbang := ← optString j "hashbang" }

/-- A JSON object of annotated Programs by path. -/
def files (j : Json) : D Files := do
  let .obj kvs := j | throw "expected an object of programs by path"
  kvs.foldlM (init := {}) fun acc path p => return acc.insert path (← (program p).mapError (s!"{path}: " ++ ·))

end ESTree.Decode
