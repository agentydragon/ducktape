module

public import EsmSplit.ESTree.Syntax
public import Selector.Match
public import SelectorRegex

@[expose] public section

/-!
# ESTree projection for selector matching

This is deliberately fail-closed. The matcher consumes a syntax tree with
explicit field-list nodes, identifier roles, and scope boundaries; a syntax
form that is not represented here must not silently lose information.
-/

namespace Selector.Project

open ESTree
open Selector.Match

mutual
  inductive Tree where
    | any (category : Category)
    | literal (value : Selector.Match.Literal)
    | containsString (value : String)
    | containsBindingPending (anchor : String)
    | stringRegex (compiled : Debundle.SelectorRegex.Compiled)
    | unorderedMembers (members : Array Tree)
    | identifier (role : IdentifierRole) (name : String) (anchorEligible : Bool := false)
    | node (category : Category) (kind : String) (labels : List String)
        (frame : Option Alpha.FrameKind) (varDeclaration : Option Bool) (resetVar : Bool)
        (children : Array TreePart)

  inductive TreePart where
    | item (tree : Tree)
    | floating (tree : Tree)
    | gap
    | bindingGap (anchor : String)
end

inductive Mode where
  | subject
  | pattern
  deriving BEq

def node (category : Category) (kind : String) (children : Array TreePart)
    (labels : List String := []) (frame : Option Alpha.FrameKind := none)
    (varDeclaration : Option Bool := none) (resetVar := false) : Tree :=
  .node category kind labels frame varDeclaration resetVar children

def item (tree : Tree) : TreePart := .item tree

def listNode (field : String) (children : Array TreePart) : Tree :=
  node .other "List" children [field]

def optionNode (field : String) (value : Option Tree) : Tree :=
  match value with
  | some tree => node .other "Some" #[item tree] [field]
  | none => node .other "None" #[] [field]

def boolLabel (value : Bool) : String := if value then "true" else "false"

def methodKindLabel : MethodKind → String
  | .constructor => "constructor"
  | .method => "method"
  | .get => "get"
  | .set => "set"

def propertyKindLabel : PropertyKind → String
  | .init => "init"
  | .get => "get"
  | .set => "set"

def updateOperatorLabel : UpdateOperator → String
  | .increment => "++"
  | .decrement => "--"

def isKeyword (name keyword : String) : Bool :=
  name == keyword || name.startsWith (keyword ++ "_")

/-- The template parser permits these holes as bare `const` declarators. -/
def allowsUninitializedDeclarator (name : String) : Bool :=
  isKeyword name "DECLARATORS" || isKeyword name "ANYTHING"

def holeKeyword? (name : String) : Option String :=
  ["STMT_LIST", "ARRAY_ELEMENTS", "CASE_REST", "DECLARATORS", "SEQ_EXPRS", "ARGS",
    "ANYTHING", "EXPR", "STMT"].find? (isKeyword name)

def isReservedHole (name : String) : Bool := (holeKeyword? name).isSome

def invalidHole {α : Type} (name position : String) : Except String α :=
  .error s!"selector hole {name} is not supported in {position}"

def referenceIdentifier (id : Identifier) : Tree :=
  .identifier .reference id.name (match id.binding with
    | some .module | some .imported | some .global => true
    | some .nested | none => false)

def exprIdentifier (mode : Mode) (id : Identifier) : Except String Tree := do
  if mode == .pattern then
    match holeKeyword? id.name with
    | some "ANYTHING" | some "EXPR" => return .any .expression
    | some keyword => invalidHole keyword "expression position"
    | none => pure ()
  return referenceIdentifier id

def bindingIdentifier (mode : Mode) (id : Identifier) (position : String) : Except String Tree := do
  if mode == .pattern && isKeyword id.name "ANYTHING" then invalidHole id.name position
  return .identifier .binding id.name

def literalIdentifier (mode : Mode) (id : Identifier) : Except String Tree := do
  if mode == .pattern && isKeyword id.name "ANYTHING" then invalidHole id.name "literal identifier position"
  return .identifier .literal id.name

def bindingPredicateAnchor (mode : Mode) (callee : Identifier) (arguments : Array Element)
    (optional : Bool) : Except String (Option String) := do
  if mode != .pattern || callee.name != "AST_CONTAINS_BINDING" then return none
  if optional then throw "AST_CONTAINS_BINDING does not support optional calls"
  match arguments with
  | #[.expr (.identifier anchor)] => return some anchor.name
  | _ => throw "AST_CONTAINS_BINDING requires exactly one identifier naming a spec entity"

def listHole (mode : Mode) (runHole : String) (id : Identifier) :
    Except String (Option TreePart) := do
  if mode != .pattern then return none
  if isKeyword id.name runHole then return some TreePart.gap
  match holeKeyword? id.name with
  | none => return none
  | some "ANYTHING" | some "EXPR" => return some (item (.any .expression))
  | some keyword => throw s!"selector hole {keyword} is invalid in this list"

def literalValue (literal : ESTree.Literal) : Except String Selector.Match.Literal := do
  if let some regexp := literal.regex then return .regex regexp.pattern regexp.flags
  if let some bigint := literal.bigint then return .bigint (literal.raw.getD bigint)
  match literal.value with
  | some .null => return .null
  | some (.bool value) => return .bool value
  | some (.number value) => return .number (literal.raw.getD s!"{value}")
  | some (.string value) => return .string value
  | none => pure ()
  if let some value := literal.string? then return .string value
  let key := literal.key.getD "<missing>"
  if key.startsWith "s16:" then throw "unsupported ill-formed UTF-16 string literal"
  if key.startsWith "n:" then return .number (key.drop 2 |>.toString)
  if key.startsWith "bi:" then return .bigint (key.drop 3 |>.toString)
  if key == "b:true" then return .bool true
  if key == "b:false" then return .bool false
  if key == "null" then return .null
  throw s!"unsupported ESTree literal with key {key}"

def literalTree (literal : ESTree.Literal) : Except String Tree := do
  return .literal (← literalValue literal)

def propertyLiteralTree (literal : ESTree.Literal) : Except String Tree := do
  match ← literalValue literal with
  | .string value => return .identifier .literal value
  | .templateQuasi _ => throw "unsupported template quasi property name"
  | .number _ =>
    match literal.value with
    | some (.number number) => return .identifier .literal s!"{number}"
    | _ => throw "numeric property name has no parsed number value"
  | .bigint _ => throw "unsupported bigint property name"
  | .bool value => return .identifier .literal (boolLabel value)
  | .null => return .identifier .literal "null"
  | .regex .. => throw "unsupported regular-expression property name"

mutual
partial def exprList (mode : Mode) (field runHole : String) (expressions : Array Expr) :
    Except String Tree := do
  let mut children := #[]
  for expression in expressions do
    match expression with
    | .identifier id =>
      match ← listHole mode runHole id with
      | some part => children := children.push part
      | none => children := children.push (item (← exprTree mode expression))
    | _ => children := children.push (item (← exprTree mode expression))
  return listNode field children

partial def elementList (mode : Mode) (field runHole : String) (elements : Array Element) :
    Except String Tree := do
  let mut children := #[]
  for element in elements do
    match element with
    | .expr (.identifier id) =>
      match ← listHole mode runHole id with
      | some part => children := children.push part
      | none => children := children.push (item (← elementTree mode element))
    | _ => children := children.push (item (← elementTree mode element))
  return listNode field children

partial def declarationList (mode : Mode) (declarations : Array VariableDeclarator) :
    Except String Tree := do
  let mut children := #[]
  for declaration in declarations do
    if mode == .pattern then
      if let ESTree.Pattern.identifier id := declaration.id then
        if isKeyword id.name "DECLARATORS" then
          children := children.push TreePart.gap
          continue
        if isKeyword id.name "ANYTHING" then
          if declaration.init.isNone then
            children := children.push TreePart.gap
            continue
          if let some (.identifier init) := declaration.init then
            if isKeyword init.name "ANYTHING" || isKeyword init.name "EXPR" then
              children := children.push TreePart.gap
              continue
          children := children.push (.floating (← declaratorTree mode declaration))
          continue
    children := children.push (item (← declaratorTree mode declaration))
  return listNode "declarations" children

partial def patternTree (mode : Mode) (role : IdentifierRole) (pattern : ESTree.Pattern) :
    Except String Tree := do
  match pattern with
  | .identifier id =>
    if mode == .pattern && role == .binding && isKeyword id.name "ANYTHING" then return .any .pattern
    if mode == .pattern && role == .reference && isKeyword id.name "ANYTHING" then
      return ← invalidHole id.name "assignment target"
    return if role == .reference then referenceIdentifier id else .identifier role id.name
  | .array elements =>
    let mut children := #[]
    for element in elements do
      match element with
      | none => children := children.push (item (node .other "Elision" #[]))
      | some (.identifier id) =>
        if mode == .pattern && (holeKeyword? id.name).isSome && !isKeyword id.name "ANYTHING" then
          return ← invalidHole id.name "array binding pattern"
        else children := children.push (item (← patternTree mode role (.identifier id)))
      | some p => children := children.push (item (← patternTree mode role p))
    return node .pattern "ArrayPattern" #[item (listNode "elements" children)]
  | .object properties =>
    let children ← properties.mapM (patternPropertyPart mode role)
    return node .pattern "ObjectPattern" #[item (listNode "properties" children)]
  | .rest argument =>
    return node .pattern "RestElement" #[item (← patternTree mode role argument)]
  | .assign left right =>
    return node .pattern "AssignmentPattern" #[
      item (← patternTree mode role left), item (← exprTree mode right)]
  | .member member =>
    return node .pattern "MemberTarget" #[item (← memberTree mode member)]

partial def patternPropertyPart (mode : Mode) (role : IdentifierRole) (property : PatternProperty) :
    Except String TreePart := do
  match property with
  | .property key value shorthand =>
    match key, value with
    | .identifier keyId, .identifier valueId =>
      if mode == .pattern && shorthand && isKeyword keyId.name "ANYTHING" &&
          isKeyword valueId.name "ANYTHING" then
        return .gap
    | _, _ => pure ()
    return item (node .property "Property" #[
      item (← propertyKeyTree mode key), item (← patternTree mode role value)])
  | .rest argument =>
    return item (node .property "RestProperty" #[item (← patternTree mode role argument)])

partial def propertyKeyTree (mode : Mode) (key : PropertyKey) : Except String Tree := do
  match key with
  | .identifier id => return ← literalIdentifier mode id
  | .literal literal => return ← propertyLiteralTree literal
  | .privateName name => return node .other "PrivateIdentifier" #[] [name]
  | .computed expression => return node .other "ComputedKey" #[item (← exprTree mode expression)]

partial def memberTree (mode : Mode) (member : MemberExpression) : Except String Tree := do
  let property ← match member.property with
    | .identifier id => literalIdentifier mode id
    | .privateName name => pure (node .other "PrivateIdentifier" #[] [name])
    | .computed expression => node .other "ComputedKey" #[item (← exprTree mode expression)] |> pure
  return node .expression "MemberExpression" #[
    item (← exprTree mode member.object), item property] [boolLabel member.optional]

partial def elementTree (mode : Mode) (element : Element) : Except String Tree := do
  match element with
  | .expr expression => return ← exprTree mode expression
  | .spread argument => return node .expression "SpreadElement" #[item (← exprTree mode argument)]

partial def objectMemberTree (mode : Mode) (member : ObjectMember) : Except String Tree := do
  match member with
  | .property property =>
    match property.key, property.value with
    | .identifier key, .identifier value =>
      if mode == .pattern && property.shorthand && isKeyword key.name "ANYTHING" &&
          isKeyword value.name "ANYTHING" then
        return node .property "PropertyRun" #[]
    | _, _ => pure ()
    return node .property "Property" #[
      item (← propertyKeyTree mode property.key), item (← exprTree mode property.value)]
        [propertyKindLabel property.kind, boolLabel property.method]
  | .spread argument => return node .property "SpreadProperty" #[item (← exprTree mode argument)]

partial def functionKindLabel (function : ESTree.Function) : String :=
  if function.async then
    if function.generator then "AsyncGeneratorFunction" else "AsyncFunction"
  else if function.generator then "GeneratorFunction" else "Function"

partial def functionBodyTree (mode : Mode) (function : ESTree.Function) :
    Except String Tree := do
  let mut params := #[]
  for parameter in function.params do
    params := params.push (item (← patternTree mode .binding parameter))
  let body ← match function.body with
    | .block statements => stmtBlockTree mode statements
    | .expression expression => exprTree mode expression
  return node .other (functionKindLabel function) #[item (listNode "params" params), item body]
    [] (some .function_) none true

partial def functionTree (mode : Mode) (category : Category) (kind : String)
    (function : ESTree.Function) : Except String Tree := do
  let id ← match function.id with
    | some identifier => some <$> bindingIdentifier mode identifier "function name"
    | none => pure none
  if kind == "ArrowFunctionExpression" then
    let mut params := #[]
    for parameter in function.params do
      params := params.push (item (← patternTree mode .binding parameter))
    let body ← match function.body with
      | .block statements => stmtBlockTree mode statements
      | .expression expression => exprTree mode expression
    let arrowKind := if function.async then "AsyncArrow" else "Arrow"
    return node category arrowKind #[item (listNode "params" params), item body]
      [] (some .function_) none true
  let contents ← functionBodyTree mode function
  let outerFrame := if kind == "FnExpr" then some .lexical else none
  return node category kind #[item (optionNode "id" id), item contents]
    [] outerFrame none (outerFrame.isSome)

partial def classTree (mode : Mode) (category : Category) (kind : String)
    (class_ : ESTree.Class) : Except String Tree := do
  let id ← match class_.id with
    | some identifier => some <$> bindingIdentifier mode identifier "class name"
    | none => pure none
  let classValue ← classBodyTree mode class_
  let frame := if kind == "ClassExpr" then some .lexical else none
  return node category kind #[item (optionNode "id" id), item classValue] [] frame none frame.isSome

partial def classBodyTree (mode : Mode) (class_ : ESTree.Class) : Except String Tree := do
  let superClass ← match class_.superClass with
    | some expression => some <$> exprTree mode expression
    | none => pure none
  let mut members := #[]
  let mut unordered := #[]
  let mut unorderedMode := false
  for member in class_.body do
    if let .property { key := .identifier id, value := none, static := isStatic, .. } := member then
      if mode == .pattern && isKeyword id.name "ANY_METHODS" then
        if isStatic then throw "ANY_METHODS must be a bare class field"
        if unorderedMode then throw "duplicate ANY_METHODS marker in class selector"
        if !members.isEmpty then throw "ANY_METHODS must be the first class selector member"
        unorderedMode := true
        continue
      if mode == .pattern && isKeyword id.name "ANYTHING" then
        if unorderedMode then throw "ANYTHING cannot be combined with ANY_METHODS"
        members := members.push .gap
        continue
    let tree ← classMemberTree mode member
    if unorderedMode then unordered := unordered.push tree
    else members := members.push (item tree)
  if unorderedMode && unordered.isEmpty then throw "ANY_METHODS requires at least one method"
  let body := if unorderedMode then Tree.unorderedMembers unordered else listNode "body" members
  return node .other "Class" #[item (optionNode "superClass" superClass), item body]

partial def classMemberTree (mode : Mode) (member : ClassMember) : Except String Tree := do
  match member with
  | .method methodDef => do
    let key ← propertyKeyTree mode methodDef.key
    if methodDef.kind == .constructor then
      let mut children := #[item key]
      for parameter in methodDef.value.params do
        children := children.push (item (← patternTree mode .binding parameter))
      if let .block statements := methodDef.value.body then
        children := children.push (item (← stmtBlockTree mode statements))
      return node .classMember "Constructor" children [] (some .function_) none true
    let value ← functionBodyTree mode methodDef.value
    let accessor := if methodDef.static then "static " else ""
    let label := accessor ++ methodKindLabel methodDef.kind
    return node .classMember "Method" #[item key, item value] [label]
  | .property property =>
    let value ← match property.value with
      | some expression => some <$> exprTree mode expression
      | none => pure none
    return node .classMember "ClassProp" #[
      item (← propertyKeyTree mode property.key), item (optionNode "value" value)]
        [if property.static then "static" else "instance"]
  | .staticBlock body => do
    return node .classMember "StaticBlock" #[item (← stmtList mode "body" body)]

partial def declaratorTree (mode : Mode) (declarator : VariableDeclarator) : Except String Tree := do
  let init ← match declarator.init with
    | some expression => some <$> exprTree mode expression
    | none => pure none
  return node .declarator "VariableDeclarator" #[
    item (← patternTree mode .binding declarator.id), item (optionNode "init" init)]

partial def declarationTree (mode : Mode) (declaration : Declaration) : Except String Tree := do
  match declaration with
  | .variable varDecl =>
    return node .statement "VariableDeclaration" #[
      item (← declarationList mode varDecl.declarations)] [varDecl.kind.toString]
      none (some (varDecl.kind == .var))
  | .function_ function => return ← functionTree mode .statement "FnDecl" function
  | .class_ class_ => return ← classTree mode .statement "ClassDecl" class_

partial def optionalExpr (mode : Mode) (field : String) (expression : Option Expr) :
    Except String Tree := do
  match expression with
  | some value => return optionNode field (some (← exprTree mode value))
  | none => return optionNode field none

partial def stmtListHole (mode : Mode) : Stmt → Option String
  | .expression (.identifier id) _ =>
    if mode == .pattern && isKeyword id.name "STMT_LIST" then
      some id.name
    else none
  | _ => none

partial def stmtBindingAnchor (mode : Mode) : Stmt → Except String (Option String)
  | .expression (.call (.identifier callee) arguments optional) _ =>
    bindingPredicateAnchor mode callee arguments optional
  | _ => pure none

partial def caseList (mode : Mode) (cases : Array SwitchCase) : Except String Tree := do
  let mut children := #[]
  for switchCase in cases do
    match switchCase.test, switchCase.consequent with
    | some (.identifier id), #[] =>
      if mode == .pattern && isKeyword id.name "CASE_REST" then children := children.push TreePart.gap
      else children := children.push (item (node .other "SwitchCase" #[
          item (← optionalExpr mode "test" switchCase.test),
          item (← stmtList mode "consequent" switchCase.consequent)]))
    | _, _ => children := children.push (item (node .other "SwitchCase" #[
        item (← optionalExpr mode "test" switchCase.test),
        item (← stmtList mode "consequent" switchCase.consequent)]))
  return listNode "cases" children

partial def stmtList (mode : Mode) (field : String) (statements : Array Stmt) :
    Except String Tree := do
  let mut children := #[]
  for statement in statements do
    if stmtListHole mode statement |>.isSome then children := children.push .gap
    else if let some anchor ← stmtBindingAnchor mode statement then
      children := children.push (.bindingGap anchor)
    else children := children.push (item (← stmtTree mode statement))
  return listNode field children

partial def stmtBlockTree (mode : Mode) (statements : Array Stmt) : Except String Tree := do
  let body ← stmtList mode "body" statements
  return node .statement "Block" #[item body] [] (some .lexical)

partial def stmtTree (mode : Mode) (statement : Stmt) : Except String Tree := do
  match statement with
  | .expression (.identifier id) directive =>
    if mode == .pattern && (isKeyword id.name "ANYTHING" || isKeyword id.name "STMT") then
      return .any .statement
    if mode == .pattern && isReservedHole id.name && !isKeyword id.name "EXPR" then
      return ← invalidHole id.name "expression statement position"
    return node .statement "ExpressionStatement" #[item (← exprTree mode (.identifier id))]
      (directive.toList.map fun value => "directive:" ++ value)
  | .expression expression directive =>
    if mode == .pattern then
      if let .identifier id := expression then
        if isReservedHole id.name then return ← invalidHole id.name "expression statement position"
    return node .statement "ExpressionStatement" #[item (← exprTree mode expression)]
      (directive.toList.map fun value => "directive:" ++ value)
  | .block body => return node .statement "Block" #[item (← stmtList mode "body" body)] [] (some .lexical)
  | .empty => return node .statement "EmptyStatement" #[]
  | .debugger => return node .statement "DebuggerStatement" #[]
  | .declaration declaration => return ← declarationTree mode declaration
  | .return_ argument => return node .statement "ReturnStatement" #[item (← optionalExpr mode "argument" argument)]
  | .labeled label body => return node .statement "LabeledStatement" #[
      item (← literalIdentifier mode label), item (← stmtTree mode body)]
  | .break_ label =>
    let label ← match label with
      | some identifier => some <$> literalIdentifier mode identifier
      | none => pure none
    return node .statement "BreakStatement" #[item (optionNode "label" label)]
  | .continue_ label =>
    let label ← match label with
      | some identifier => some <$> literalIdentifier mode identifier
      | none => pure none
    return node .statement "ContinueStatement" #[item (optionNode "label" label)]
  | .if_ test consequent alternate =>
    let alternate ← match alternate with
      | some statement => some <$> stmtTree mode statement
      | none => pure none
    return node .statement "IfStatement" #[item (← exprTree mode test),
      item (← stmtTree mode consequent), item (optionNode "alternate" alternate)]
  | .switch discriminant cases => return node .statement "Switch" #[
      item (← exprTree mode discriminant), item (← caseList mode cases)] [] (some .lexical)
  | .throw argument => return node .statement "ThrowStatement" #[item (← exprTree mode argument)]
  | .try_ body handler finalizer =>
    let handler ← match handler with
      | some clause => some <$> catchTree mode clause
      | none => pure none
    let finalizer ← match finalizer with
      | some statements => some <$> stmtList mode "finalizer" statements
      | none => pure none
    return node .statement "TryStatement" #[item (← stmtList mode "block" body),
      item (optionNode "handler" handler), item (optionNode "finalizer" finalizer)]
  | .while_ test body => return node .statement "WhileStatement" #[
      item (← exprTree mode test), item (← stmtTree mode body)]
  | .doWhile body test => return node .statement "DoWhileStatement" #[
      item (← stmtTree mode body), item (← exprTree mode test)]
  | .for_ init test update body =>
    let init ← match init with
      | some (.variable varDecl) => some <$> declarationTree mode (.variable varDecl)
      | some (.expr expression) => some <$> exprTree mode expression
      | none => pure none
    return node .statement "For" #[item (optionNode "init" init),
      item (← optionalExpr mode "test" test), item (← optionalExpr mode "update" update),
      item (← stmtTree mode body)] [] (some .lexical)
  | .forIn left right body => return node .statement "ForIn" #[
      item (← forLeftTree mode left), item (← exprTree mode right), item (← stmtTree mode body)] [] (some .lexical)
  | .forOf await left right body => return node .statement "ForOf" #[
      item (← forLeftTree mode left), item (← exprTree mode right), item (← stmtTree mode body)] [boolLabel await] (some .lexical)
  | .unknown type .. => throw s!"unsupported ESTree statement type: {type}"

partial def catchTree (mode : Mode) (clause : CatchClause) : Except String Tree := do
  let parameter ← match clause.param with
    | some pattern => some <$> patternTree mode .binding pattern
    | none => pure none
  return node .other "CatchClause" #[item (optionNode "param" parameter),
    item (← stmtList mode "body" clause.body)] [] (some .catch_)

partial def forLeftTree (mode : Mode) : ForLeft → Except String Tree
  | .variable declaration => declarationTree mode (.variable declaration)
  | .pattern pattern => patternTree mode .reference pattern

partial def topLevelTree (mode : Mode) (topLevel : TopLevel) : Except String Tree := do
  match topLevel.item with
  | .statement statement => stmtTree mode statement
  | .import_ declaration => do
    let mut children := #[item (← literalTree declaration.source)]
    for specifier in declaration.specifiers do
      let name := match specifier with
        | .default local_ | .namespace local_ | .named _ local_ => local_.name
      children := children.push (item (node .other "ImportSpecifier"
        #[item (.identifier .reference name)]))
    return node .other "Import" children
  | .exportNamed declaration => do
    let mut children := #[]
    if let some source := declaration.source then
      children := children.push (item (← literalTree source))
    if let some inner := declaration.declaration then
      children := children.push (item (← declarationTree mode inner))
      return node .other "ExportDecl" children
    return node .other "ExportNamed" children
  | .exportDefault declaration =>
    match declaration with
    | .expression expression => return node .other "ExportDefault" #[item (← exprTree mode expression)]
    | .function_ function => return node .other "ExportDefaultDecl" #[item (← functionBodyTree mode function)]
    | .class_ class_ => return node .other "ExportDefaultDecl" #[item (← classBodyTree mode class_)]
  | .exportAll declaration =>
    return node .other "ExportAll" #[item (← literalTree declaration.source)]

partial def optionalExprNode (mode : Mode) (field : String) (expression : Option Expr) :
    Except String Tree := optionalExpr mode field expression

partial def exprTree (mode : Mode) (expression : Expr) : Except String Tree := do
  match expression with
  | .identifier id => return ← exprIdentifier mode id
  | .literal literal => return ← literalTree literal
  | .this_ => return node .expression "ThisExpression" #[]
  | .super => return node .expression "Super" #[]
  | .array elements =>
    let mut children := #[]
    for element in elements do
      match element with
      | none => children := children.push (item (node .other "Elision" #[]))
      | some (.expr (.identifier id)) =>
        if mode == .pattern && isKeyword id.name "ARRAY_ELEMENTS" then children := children.push TreePart.gap
        else children := children.push (item (← elementTree mode (.expr (.identifier id))))
      | some value => children := children.push (item (← elementTree mode value))
    return node .expression "ArrayExpression" #[item (listNode "elements" children)]
  | .object members =>
    let mut children := #[]
    for member in members do
      match member with
      | .property property =>
        match property.key, property.value with
        | .identifier key, .identifier value =>
          if mode == .pattern && property.shorthand && isKeyword key.name "ANYTHING" &&
              isKeyword value.name "ANYTHING" then children := children.push TreePart.gap
          else children := children.push (item (← objectMemberTree mode member))
        | _, _ => children := children.push (item (← objectMemberTree mode member))
      | _ => children := children.push (item (← objectMemberTree mode member))
    return node .expression "ObjectExpression" #[item (listNode "properties" children)]
  | .function_ function => return ← functionTree mode .expression "FnExpr" function
  | .arrow function => return ← functionTree mode .expression "ArrowFunctionExpression" function
  | .class_ class_ => return ← classTree mode .expression "ClassExpr" class_
  | .template template => return ← templateTree mode "TemplateLiteral" none template
  | .taggedTemplate tag template => return ← templateTree mode "TaggedTemplateExpression" (some tag) template
  | .member member => return ← memberTree mode member
  | .call callee arguments optional =>
    if let .identifier id := callee then
      if mode == .pattern && id.name == "AST_CONTAINS_STRING" then
        match arguments with
        | #[.expr (.literal literal)] =>
          match ← literalValue literal with
          | .string value => return .containsString value
          | _ => throw "AST_CONTAINS_STRING requires a string literal argument"
        | _ => throw "AST_CONTAINS_STRING requires exactly one string literal argument"
      if mode == .pattern && id.name == "STR_LITERAL_MATCHING_RE" then
        match arguments with
        | #[.expr (.literal literal)] =>
          match ← literalValue literal with
          | .string sourcePattern => return .stringRegex (← Debundle.SelectorRegex.compile sourcePattern)
          | _ => throw "STR_LITERAL_MATCHING_RE requires a string literal argument"
        | _ => throw "STR_LITERAL_MATCHING_RE requires exactly one string literal argument"
      if mode == .pattern && id.name == "AST_CONTAINS_BINDING" then
        match ← bindingPredicateAnchor mode id arguments optional with
        | some anchor => return .containsBindingPending anchor
        | none => pure ()
    return node .expression "CallExpression" #[item (← exprTree mode callee),
      item (← elementList mode "arguments" "ARGS" arguments)] [boolLabel optional]
  | .new callee arguments => return node .expression "NewExpression" #[
      item (← exprTree mode callee), item (← elementList mode "arguments" "ARGS" arguments)]
  | .unary operator argument =>
    return node .expression "UnaryExpression" #[item (← exprTree mode argument)] [operator.toString]
  | .update operator prefix_ argument =>
    return node .expression "UpdateExpression" #[item (← exprTree mode argument)]
      [updateOperatorLabel operator, boolLabel prefix_]
  | .binary operator left right =>
    return node .expression "BinaryExpression" #[item (← exprTree mode left), item (← exprTree mode right)]
      [operator.toString]
  | .privateIn name right =>
    return node .expression "BinaryExpression" #[item (node .other "PrivateIdentifier" #[] [name]),
      item (← exprTree mode right)] ["in"]
  | .logical operator left right =>
    return node .expression "LogicalExpression" #[item (← exprTree mode left), item (← exprTree mode right)]
      [operator.toString]
  | .assign operator left right =>
    return node .expression "AssignmentExpression" #[item (← patternTree mode .reference left),
      item (← exprTree mode right)] [operator.toString]
  | .conditional test consequent alternate =>
    return node .expression "ConditionalExpression" #[item (← exprTree mode test),
      item (← exprTree mode consequent), item (← exprTree mode alternate)]
  | .sequence expressions =>
    return node .expression "SequenceExpression" #[item (← exprList mode "expressions" "SEQ_EXPRS" expressions)]
  | .yield argument delegate => return node .expression "YieldExpression" #[
      item (← optionalExprNode mode "argument" argument)] [boolLabel delegate]
  | .await argument => return node .expression "AwaitExpression" #[item (← exprTree mode argument)]
  | .chain expression => return node .expression "ChainExpression" #[item (← exprTree mode expression)]
  | .importCall source options => return node .expression "ImportExpression" #[
      item (← exprTree mode source), item (← optionalExprNode mode "options" options)]
  | .metaProperty meta_ property => return node .expression "MetaProperty" #[
      item (← literalIdentifier mode meta_), item (← literalIdentifier mode property)]
  | .unknown type _ _ => throw s!"unsupported ESTree expression type: {type}"

partial def templateTree (mode : Mode) (kind : String) (tag : Option Expr)
    (template : TemplateLiteral) : Except String Tree := do
  let mut children := #[]
  if let some tag := tag then children := children.push (item (← exprTree mode tag))
  let mut quasis := #[]
  for quasi in template.quasis do
    quasis := quasis.push (item (.literal (.templateQuasi (quasi.cooked.getD quasi.raw))))
  let mut expressions := #[]
  for expression in template.expressions do expressions := expressions.push (item (← exprTree mode expression))
  children := children.push (item (listNode "quasis" quasis))
  children := children.push (item (listNode "expressions" expressions))
  return node .expression kind children
end

partial def treeToSubject : Tree → Except String Subject
  | .any _ => throw "cannot project a selector hole into a subject tree"
  | .literal value => pure (.literal value)
  | .containsString _ => throw "cannot project a selector predicate into a subject tree"
  | .containsBindingPending _ => throw "cannot project a selector predicate into a subject tree"
  | .stringRegex _ => throw "cannot project a selector predicate into a subject tree"
  | .unorderedMembers _ => throw "cannot project a selector predicate into a subject tree"
  | .identifier role name anchorEligible => pure (.identifier role name anchorEligible)
  | .node category kind labels _ _ _ children => do
    let mut result := #[]
    for child in children do
      match child with
      | .gap => throw "cannot project a selector list gap into a subject tree"
      | .bindingGap _ => throw "cannot project a selector binding guard into a subject tree"
      | .floating _ => throw "cannot project a floating selector into a subject tree"
      | .item tree => result := result.push (← treeToSubject tree)
    return .node category kind labels result

def pushUniqueAnchor (anchors : Array String) (anchor : String) : Array String :=
  if anchors.contains anchor then anchors else anchors.push anchor

partial def treeToPattern : Tree → Except String Selector.Match.Pattern
  | .any category => pure (.any category)
  | .literal value => pure (.literal value)
  | .containsString value => pure (.containsString value)
  | .containsBindingPending anchor => pure (.containsBindingPending .expression anchor)
  | .stringRegex compiled => pure (.stringRegex compiled)
  | .unorderedMembers members => do
    let mut keys : Std.HashSet String := {}
    let mut patterns := #[]
    for member in members do
      let pattern ← treeToPattern member
      let some key := patternMethodKey pattern |
        throw "ANY_METHODS requires public methods or accessors with non-computed names"
      if keys.contains key then throw s!"repeated ANY_METHODS selector key `{key}`"
      keys := keys.insert key
      patterns := patterns.push (key, pattern)
    return .unorderedMembers patterns
  | .identifier role name _ => pure (.identifier role name)
  | .node category kind labels frame varDeclaration resetVar children => do
    let mut result := #[]
    let mut bindingAnchors := #[]
    for child in children do
      match child with
      | .gap => result := result.push .gap
      | .floating tree => result := result.push (.floating (← treeToPattern tree))
      | .bindingGap anchor =>
        result := result.push .gap
        bindingAnchors := pushUniqueAnchor bindingAnchors anchor
      | .item tree => result := result.push (.item (← treeToPattern tree))
    if !bindingAnchors.isEmpty && (category != .other || kind != "List") then
      throw "AST_CONTAINS_BINDING statement carrier escaped a selector list"
    let mut pattern := Selector.Match.Pattern.node category kind labels frame varDeclaration resetVar result
    for anchor in bindingAnchors.reverse do
      pattern := .listContainsBindingPending anchor pattern
    return pattern

/-- Project one resolved or parsed module item as the actual selector subject. -/
def subject (topLevel : TopLevel) : Except String Subject := do
  topLevelTree .subject topLevel >>= treeToSubject

structure SubjectCandidate where
  index : Nat
  span : Option ESTree.Span
  result : Except String Subject
  deriving Inhabited

/-- Project every top-level candidate independently so one unsupported item
does not hide projectable siblings. Errors retain the candidate index and span. -/
def subjectCandidates (program : ESTree.Program) : Array SubjectCandidate := Id.run do
  let mut result := #[]
  for (topLevel, index) in program.body.zipIdx do
    let projected := (subject topLevel).mapError fun error => s!"top-level item {index}: {error}"
    result := result.push { index, span := topLevel.span, result := projected }
  return result

/-- Project an ordered statement window. Top-level module declarations are
allowed, and unsupported items fail with their local window index. -/
def subjectWindow (topLevels : Array TopLevel) : Except String Subject := do
  let mut children := #[]
  for (topLevel, index) in topLevels.zipIdx do
    let tree ← (topLevelTree .subject topLevel).mapError fun error =>
      s!"window item {index}: {error}"
    children := children.push (item tree)
  treeToSubject (node .other "StatementWindow" #[item (listNode "body" children)])

/-- Project an ordered source-match window. A top-level `STMT_LIST` is a gap
over the remaining statements in this window. -/
def patternWindow (topLevels : Array TopLevel) : Except String Selector.Match.Pattern := do
  let mut children := #[]
  for (topLevel, index) in topLevels.zipIdx do
    match topLevel.item with
    | .statement statement =>
      if (stmtListHole .pattern statement).isSome then
        children := children.push TreePart.gap
      else
        let tree ← (stmtTree .pattern statement).mapError fun error =>
          s!"window item {index}: {error}"
        children := children.push (item tree)
    | _ =>
      let tree ← (topLevelTree .pattern topLevel).mapError fun error =>
        s!"window item {index}: {error}"
      children := children.push (item tree)
  let tree := node .other "StatementWindow" #[item (listNode "body" children)]
  treeToPattern tree

/-- Project one source-match template statement, interpreting supported holes. -/
def pattern (topLevel : TopLevel) : Except String Selector.Match.Pattern := do
  topLevelTree .pattern topLevel >>= treeToPattern

/-- Named entities whose bindings must settle before this pattern is matched. -/
def bindingAnchors (pattern : Selector.Match.Pattern) : Array String :=
  Selector.Match.bindingAnchors pattern

/-- Bind every delayed `AST_CONTAINS_BINDING` predicate after the resolver has
settled its named entities. Missing or duplicate settled values are errors. -/
def bindAnchors (pattern : Selector.Match.Pattern) (bindings : List (String × String)) :
    Except String Selector.Match.Pattern :=
  Selector.Match.bindAnchors pattern bindings

end Selector.Project

end
