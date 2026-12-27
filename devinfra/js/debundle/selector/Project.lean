module

public import ESTree.Syntax
public import Selector.Match
public import Selector.Regex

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
    | containsBinding (anchor : String)
    | stringRegex (compiled : Debundle.SelectorRegex.Compiled)
    | identifier (role : IdentifierRole) (name : String) (anchorEligible : Bool := false)
    | node (shape : Shape) (children : Array TreePart)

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

def item (tree : Tree) : TreePart := .item tree

def listNode (field : ListField) (children : Array TreePart) : Tree :=
  .node (.list field) children

def optionNode (field : OptionField) (value : Option Tree) : Tree :=
  .node (.option field value.isSome) (value.toArray.map item)

inductive HoleKind where
  | stmtList
  | arrayElements
  | caseRest
  | declarators
  | seqExprs
  | args
  | anything
  | expr
  | stmt
  deriving Repr, Inhabited, BEq

def HoleKind.keyword : HoleKind → String
  | .stmtList => "STMT_LIST"
  | .arrayElements => "ARRAY_ELEMENTS"
  | .caseRest => "CASE_REST"
  | .declarators => "DECLARATORS"
  | .seqExprs => "SEQ_EXPRS"
  | .args => "ARGS"
  | .anything => "ANYTHING"
  | .expr => "EXPR"
  | .stmt => "STMT"

def isHoleName (name : String) (kind : HoleKind) : Bool :=
  name == kind.keyword || name.startsWith (kind.keyword ++ "_")

/-- The template parser permits these holes as bare `const` declarators. -/
def allowsUninitializedDeclarator (name : String) : Bool :=
  isHoleName name .declarators || isHoleName name .anything

def holeKind? (name : String) : Option HoleKind :=
  -- Keep longer prefixes first: STMT_LIST_* is a list hole, not STMT_*.
  [HoleKind.stmtList, .arrayElements, .caseRest, .declarators, .seqExprs, .args,
    .anything, .expr, .stmt].find? (isHoleName name)

def isReservedHole (name : String) : Bool := (holeKind? name).isSome

def invalidHole {α : Type} (name position : String) : Except String α :=
  .error s!"selector hole {name} is not supported in {position}"

def referenceIdentifier (id : Identifier) : Tree :=
  .identifier .reference id.name (match id.binding with
    | some .module | some .imported | some .global => true
    | some .nested | none => false)

def exprIdentifier (mode : Mode) (id : Identifier) : Except String Tree := do
  if mode == .pattern then
    match holeKind? id.name with
    | some .anything | some .expr => return .any .expression
    | some kind => invalidHole kind.keyword "expression position"
    | none => pure ()
  return referenceIdentifier id

def bindingIdentifier (mode : Mode) (id : Identifier) (position : String) : Except String Tree := do
  if mode == .pattern && holeKind? id.name == some .anything then invalidHole id.name position
  return .identifier .binding id.name

def literalIdentifier (mode : Mode) (id : Identifier) : Except String Tree := do
  if mode == .pattern && holeKind? id.name == some .anything then invalidHole id.name "literal identifier position"
  return .identifier .literal id.name

def bindingPredicateAnchor (mode : Mode) (callee : Identifier) (arguments : Array Element)
    (optional : Bool) : Except String (Option String) := do
  if mode != .pattern || callee.name != "AST_CONTAINS_BINDING" then return none
  if optional then throw "AST_CONTAINS_BINDING does not support optional calls"
  match arguments with
  | #[.expr (.identifier anchor)] => return some anchor.name
  | _ => throw "AST_CONTAINS_BINDING requires exactly one identifier naming a spec entity"

def listHole (mode : Mode) (runHole : HoleKind) (id : Identifier) :
    Except String (Option TreePart) := do
  if mode != .pattern then return none
  match holeKind? id.name with
  | none => return none
  | some kind =>
    if kind == runHole then return some TreePart.gap
    match kind with
    | .anything | .expr => return some (item (.any .expression))
    | _ => throw s!"selector hole {kind.keyword} is invalid in this list"

def literalValue (literal : ESTree.Literal) : Except String Selector.Match.Literal := do
  match literal.key with
  | some (.illFormed _) => throw "unsupported ill-formed UTF-16 string literal"
  | some (.string value) => return .string value
  | some (.number decimal) => return .number (literal.raw.getD decimal)
  | some (.bigint n) => return .bigint (literal.raw.getD (toString n))
  | some (.regex r) => return .regex r.pattern r.flags
  | some (.bool b) => return .bool b
  | some .null => return .null
  | none =>
    if let some regexp := literal.regex then return .regex regexp.pattern regexp.flags
    if let some bigint := literal.bigint then return .bigint (literal.raw.getD bigint)
    match literal.value with
    | some .null => return .null
    | some (.bool value) => return .bool value
    | some (.number value) => return .number (literal.raw.getD s!"{value}")
    | some (.string value) => return .string value
    | none => throw "missing ESTree literal"

def literalTree (literal : ESTree.Literal) : Except String Tree := do
  return .literal (← literalValue literal)

def propertyLiteralName (literal : ESTree.Literal) : Except String String := do
  match ← literalValue literal with
  | .string value => return value
  | .templateQuasi _ => throw "unsupported template quasi property name"
  | .number _ =>
    match literal.value with
    | some (.number number) => return s!"{number}"
    | _ => throw "numeric property name has no parsed number value"
  | .bigint _ => throw "unsupported bigint property name"
  | .bool value => return toString value
  | .null => return "null"
  | .regex .. => throw "unsupported regular-expression property name"

mutual
partial def exprList (mode : Mode) (field : ListField) (runHole : HoleKind) (expressions : Array Expr) :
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

partial def elementList (mode : Mode) (field : ListField) (runHole : HoleKind) (elements : Array Element) :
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
        if holeKind? id.name == some .declarators then
          children := children.push TreePart.gap
          continue
        if holeKind? id.name == some .anything then
          if declaration.init.isNone then
            children := children.push TreePart.gap
            continue
          if let some (.identifier init) := declaration.init then
            if holeKind? init.name == some .anything || holeKind? init.name == some .expr then
              children := children.push TreePart.gap
              continue
          children := children.push (.floating (← declaratorTree mode declaration))
          continue
    children := children.push (item (← declaratorTree mode declaration))
  return listNode .declarations children

partial def patternTree (mode : Mode) (role : IdentifierRole) (pattern : ESTree.Pattern) :
    Except String Tree := do
  match pattern with
  | .identifier id =>
    if mode == .pattern && role == .binding && holeKind? id.name == some .anything then return .any .pattern
    if mode == .pattern && role == .reference && holeKind? id.name == some .anything then
      return ← invalidHole id.name "assignment target"
    return if role == .reference then referenceIdentifier id else .identifier role id.name
  | .array elements =>
    let mut children := #[]
    for element in elements do
      match element with
      | none => children := children.push (item (.node .elision #[]))
      | some (.identifier id) =>
        if mode == .pattern && (holeKind? id.name).isSome && holeKind? id.name != some .anything then
          return ← invalidHole id.name "array binding pattern"
        else children := children.push (item (← patternTree mode role (.identifier id)))
      | some p => children := children.push (item (← patternTree mode role p))
    return .node .arrayPattern #[item (listNode .elements children)]
  | .object properties =>
    let children ← properties.mapM (patternPropertyPart mode role)
    return .node .objectPattern #[item (listNode .properties children)]
  | .rest argument =>
    return .node .restElement #[item (← patternTree mode role argument)]
  | .assign left right =>
    return .node .assignmentPattern #[
      item (← patternTree mode role left), item (← exprTree mode right)]
  | .member member =>
    return .node .memberTarget #[item (← memberTree mode member)]

partial def patternPropertyPart (mode : Mode) (role : IdentifierRole) (property : PatternProperty) :
    Except String TreePart := do
  match property with
  | .property key value shorthand =>
    match key, value with
    | .identifier keyId, .identifier valueId =>
      if mode == .pattern && shorthand && holeKind? keyId.name == some .anything &&
          holeKind? valueId.name == some .anything then
        return .gap
    | _, _ => pure ()
    return item (.node .patternProperty #[
      item (← propertyKeyTree mode key), item (← patternTree mode role value)])
  | .rest argument =>
    return item (.node .restProperty #[item (← patternTree mode role argument)])

partial def propertyKeyTree (mode : Mode) (key : PropertyKey) : Except String Tree := do
  match key with
  | .identifier id => return ← literalIdentifier mode id
  | .literal literal => return .identifier .literal (← propertyLiteralName literal)
  | .privateName name => return .node (.privateName name) #[]
  | .computed expression => return .node .computedKey #[item (← exprTree mode expression)]

partial def memberTree (mode : Mode) (member : MemberExpression) : Except String Tree := do
  let property ← match member.property with
    | .identifier id => literalIdentifier mode id
    | .privateName name => pure (.node (.privateName name) #[])
    | .computed expression => pure (.node .computedKey #[item (← exprTree mode expression)])
  return .node (.member member.optional) #[
    item (← exprTree mode member.object), item property]

partial def elementTree (mode : Mode) (element : Element) : Except String Tree := do
  match element with
  | .expr expression => return ← exprTree mode expression
  | .spread argument => return .node .spreadElement #[item (← exprTree mode argument)]

partial def objectMemberTree (mode : Mode) (member : ObjectMember) : Except String Tree := do
  match member with
  | .property property =>
    return .node (.property property.kind property.method) #[
      item (← propertyKeyTree mode property.key), item (← exprTree mode property.value)]
  | .spread argument => return .node .spreadProperty #[item (← exprTree mode argument)]

partial def functionBodyTree (mode : Mode) (function : ESTree.Function) (arrow := false) :
    Except String Tree := do
  let mut params := #[]
  for parameter in function.params do
    params := params.push (item (← patternTree mode .binding parameter))
  let body ← match function.body with
    | .block statements => stmtBlockTree mode statements
    | .expression expression => exprTree mode expression
  let shape := if arrow then Shape.arrow function.async else .functionBody function.async function.generator
  return .node shape #[item (listNode .params params), item body]

partial def functionTree (mode : Mode) (shape : Shape)
    (function : ESTree.Function) : Except String Tree := do
  let id ← match function.id with
    | some identifier => some <$> bindingIdentifier mode identifier "function name"
    | none => pure none
  let contents ← functionBodyTree mode function
  return .node shape #[item (optionNode .id id), item contents]

partial def classTree (mode : Mode) (shape : Shape)
    (class_ : ESTree.Class) : Except String Tree := do
  let id ← match class_.id with
    | some identifier => some <$> bindingIdentifier mode identifier "class name"
    | none => pure none
  let classValue ← classBodyTree mode class_
  return .node shape #[item (optionNode .id id), item classValue]

partial def classBodyTree (mode : Mode) (class_ : ESTree.Class) : Except String Tree := do
  let superClass ← match class_.superClass with
    | some expression => some <$> exprTree mode expression
    | none => pure none
  let mut members := #[]
  for member in class_.body do
    match member with
    | .property { key := .identifier id, value := none, .. } =>
      if mode == .pattern && holeKind? id.name == some .anything then members := members.push .gap
      else members := members.push (item (← classMemberTree mode member))
    | _ => members := members.push (item (← classMemberTree mode member))
  return .node .classBody #[item (optionNode .superClass superClass), item (listNode .body members)]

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
      return .node .constructor children
    let value ← functionBodyTree mode methodDef.value
    return .node (.method methodDef.kind methodDef.static) #[item key, item value]
  | .property property =>
    let value ← match property.value with
      | some expression => some <$> exprTree mode expression
      | none => pure none
    return .node (.classProp property.static) #[
      item (← propertyKeyTree mode property.key), item (optionNode .value value)]
  | .staticBlock body => do
    return .node .staticBlock #[item (← stmtList mode .body body)]

partial def declaratorTree (mode : Mode) (declarator : VariableDeclarator) : Except String Tree := do
  let init ← match declarator.init with
    | some expression => some <$> exprTree mode expression
    | none => pure none
  return .node .declarator #[
    item (← patternTree mode .binding declarator.id), item (optionNode .init init)]

partial def declarationTree (mode : Mode) (declaration : Declaration) : Except String Tree := do
  match declaration with
  | .variable varDecl =>
    return .node (.variable varDecl.kind) #[
      item (← declarationList mode varDecl.declarations)]
  | .function_ function => return ← functionTree mode .functionDecl function
  | .class_ class_ => return ← classTree mode .classDecl class_

partial def optionalExpr (mode : Mode) (field : OptionField) (expression : Option Expr) :
    Except String Tree := do
  match expression with
  | some value => return optionNode field (some (← exprTree mode value))
  | none => return optionNode field none

partial def stmtListHole (mode : Mode) : Stmt → Option String
  | .expression (.identifier id) _ =>
    if mode == .pattern && holeKind? id.name == some .stmtList then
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
      if mode == .pattern && holeKind? id.name == some .caseRest then children := children.push TreePart.gap
      else children := children.push (item (.node .switchCase #[
          item (← optionalExpr mode .test switchCase.test),
          item (← stmtList mode .consequent switchCase.consequent)]))
    | _, _ => children := children.push (item (.node .switchCase #[
        item (← optionalExpr mode .test switchCase.test),
        item (← stmtList mode .consequent switchCase.consequent)]))
  return listNode .cases children

partial def stmtList (mode : Mode) (field : ListField) (statements : Array Stmt) :
    Except String Tree := do
  let mut children := #[]
  for statement in statements do
    if stmtListHole mode statement |>.isSome then children := children.push .gap
    else if let some anchor ← stmtBindingAnchor mode statement then
      children := children.push (.bindingGap anchor)
    else children := children.push (item (← stmtTree mode statement))
  return listNode field children

partial def stmtBlockTree (mode : Mode) (statements : Array Stmt) : Except String Tree := do
  let body ← stmtList mode .body statements
  return .node .block #[item body]

partial def stmtTree (mode : Mode) (statement : Stmt) : Except String Tree := do
  match statement with
  | .expression (.identifier id) directive =>
    if mode == .pattern && (holeKind? id.name == some .anything || holeKind? id.name == some .stmt) then
      return .any .statement
    if mode == .pattern && isReservedHole id.name && holeKind? id.name != some .expr then
      return ← invalidHole id.name "expression statement position"
    return .node (.expressionStmt directive) #[item (← exprTree mode (.identifier id))]
  | .expression expression directive =>
    if mode == .pattern then
      if let .identifier id := expression then
        if isReservedHole id.name then return ← invalidHole id.name "expression statement position"
    return .node (.expressionStmt directive) #[item (← exprTree mode expression)]
  | .block body => return .node .block #[item (← stmtList mode .body body)]
  | .empty => return .node .empty #[]
  | .debugger => return .node .debugger #[]
  | .declaration declaration => return ← declarationTree mode declaration
  | .return_ argument => return .node .return_ #[item (← optionalExpr mode .argument argument)]
  | .labeled label body => return .node .labeled #[
      item (← literalIdentifier mode label), item (← stmtTree mode body)]
  | .break_ label =>
    let label ← match label with
      | some identifier => some <$> literalIdentifier mode identifier
      | none => pure none
    return .node .break_ #[item (optionNode .label label)]
  | .continue_ label =>
    let label ← match label with
      | some identifier => some <$> literalIdentifier mode identifier
      | none => pure none
    return .node .continue_ #[item (optionNode .label label)]
  | .if_ test consequent alternate =>
    let alternate ← match alternate with
      | some statement => some <$> stmtTree mode statement
      | none => pure none
    return .node .if_ #[item (← exprTree mode test),
      item (← stmtTree mode consequent), item (optionNode .alternate alternate)]
  | .switch discriminant cases => return .node .switch #[
      item (← exprTree mode discriminant), item (← caseList mode cases)]
  | .throw argument => return .node .throw #[item (← exprTree mode argument)]
  | .try_ body handler finalizer =>
    let handler ← match handler with
      | some clause => some <$> catchTree mode clause
      | none => pure none
    let finalizer ← match finalizer with
      | some statements => some <$> stmtList mode .finalizer statements
      | none => pure none
    return .node .try_ #[item (← stmtList mode .block body),
      item (optionNode .handler handler), item (optionNode .finalizer finalizer)]
  | .while_ test body => return .node .while_ #[
      item (← exprTree mode test), item (← stmtTree mode body)]
  | .doWhile body test => return .node .doWhile #[
      item (← stmtTree mode body), item (← exprTree mode test)]
  | .for_ init test update body =>
    let init ← match init with
      | some (.variable varDecl) => some <$> declarationTree mode (.variable varDecl)
      | some (.expr expression) => some <$> exprTree mode expression
      | none => pure none
    return .node .for_ #[item (optionNode .init init),
      item (← optionalExpr mode .test test), item (← optionalExpr mode .update update),
      item (← stmtTree mode body)]
  | .forIn left right body => return .node .forIn #[
      item (← forLeftTree mode left), item (← exprTree mode right), item (← stmtTree mode body)]
  | .forOf await left right body => return .node (.forOf await) #[
      item (← forLeftTree mode left), item (← exprTree mode right), item (← stmtTree mode body)]
  | .unknown type .. => throw s!"unsupported ESTree statement type: {type}"

partial def catchTree (mode : Mode) (clause : CatchClause) : Except String Tree := do
  let parameter ← match clause.param with
    | some pattern => some <$> patternTree mode .binding pattern
    | none => pure none
  return .node .catchClause #[item (optionNode .param parameter),
    item (← stmtList mode .body clause.body)]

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
      children := children.push (item (.node .importSpecifier
        #[item (.identifier .reference name)]))
    return .node .import_ children
  | .exportNamed declaration => do
    let mut children := #[]
    if let some source := declaration.source then
      children := children.push (item (← literalTree source))
    if let some inner := declaration.declaration then
      children := children.push (item (← declarationTree mode inner))
      return .node .exportDecl children
    return .node .exportNamed children
  | .exportDefault declaration =>
    match declaration with
    | .expression expression => return .node .exportDefault #[item (← exprTree mode expression)]
    | .function_ function => return .node .exportDefaultDecl #[item (← functionBodyTree mode function)]
    | .class_ class_ => return .node .exportDefaultDecl #[item (← classBodyTree mode class_)]
  | .exportAll declaration =>
    return .node .exportAll #[item (← literalTree declaration.source)]

partial def exprTree (mode : Mode) (expression : Expr) : Except String Tree := do
  match expression with
  | .identifier id => return ← exprIdentifier mode id
  | .literal literal => return ← literalTree literal
  | .this_ => return .node .this_ #[]
  | .super => return .node .super #[]
  | .array elements =>
    let mut children := #[]
    for element in elements do
      match element with
      | none => children := children.push (item (.node .elision #[]))
      | some (.expr (.identifier id)) =>
        if mode == .pattern && holeKind? id.name == some .arrayElements then children := children.push TreePart.gap
        else children := children.push (item (← elementTree mode (.expr (.identifier id))))
      | some value => children := children.push (item (← elementTree mode value))
    return .node .array #[item (listNode .elements children)]
  | .object members =>
    let mut children := #[]
    for member in members do
      match member with
      | .property property =>
        match property.key, property.value with
        | .identifier key, .identifier value =>
          if mode == .pattern && property.shorthand && holeKind? key.name == some .anything &&
              holeKind? value.name == some .anything then children := children.push TreePart.gap
          else children := children.push (item (← objectMemberTree mode member))
        | _, _ => children := children.push (item (← objectMemberTree mode member))
      | _ => children := children.push (item (← objectMemberTree mode member))
    return .node .object #[item (listNode .properties children)]
  | .function_ function => return ← functionTree mode .functionExpr function
  | .arrow function => return ← functionBodyTree mode function (arrow := true)
  | .class_ class_ => return ← classTree mode .classExpr class_
  | .template template => return ← templateTree mode none template
  | .taggedTemplate tag template => return ← templateTree mode (some tag) template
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
        | some anchor => return .containsBinding anchor
        | none => pure ()
    return .node (.call optional) #[item (← exprTree mode callee),
      item (← elementList mode .arguments .args arguments)]
  | .new callee arguments => return .node .new #[
      item (← exprTree mode callee), item (← elementList mode .arguments .args arguments)]
  | .unary operator argument =>
    return .node (.unary operator) #[item (← exprTree mode argument)]
  | .update operator prefix_ argument =>
    return .node (.update operator prefix_) #[item (← exprTree mode argument)]
  | .binary operator left right =>
    return .node (.binary operator) #[item (← exprTree mode left), item (← exprTree mode right)]
  | .privateIn name right =>
    return .node (.binary .in_) #[item (.node (.privateName name) #[]),
      item (← exprTree mode right)]
  | .logical operator left right =>
    return .node (.logical operator) #[item (← exprTree mode left), item (← exprTree mode right)]
  | .assign operator left right =>
    return .node (.assign operator) #[item (← patternTree mode .reference left),
      item (← exprTree mode right)]
  | .conditional test consequent alternate =>
    return .node .conditional #[item (← exprTree mode test),
      item (← exprTree mode consequent), item (← exprTree mode alternate)]
  | .sequence expressions =>
    return .node .sequence #[item (← exprList mode .expressions .seqExprs expressions)]
  | .yield argument delegate => return .node (.yield delegate) #[
      item (← optionalExpr mode .argument argument)]
  | .await argument => return .node .await #[item (← exprTree mode argument)]
  | .chain expression => return .node .chain #[item (← exprTree mode expression)]
  | .importCall source options => return .node .importCall #[
      item (← exprTree mode source), item (← optionalExpr mode .options options)]
  | .metaProperty meta_ property => return .node .metaProperty #[
      item (← literalIdentifier mode meta_), item (← literalIdentifier mode property)]
  | .unknown type _ _ => throw s!"unsupported ESTree expression type: {type}"

partial def templateTree (mode : Mode) (tag : Option Expr)
    (template : TemplateLiteral) : Except String Tree := do
  let mut children := #[]
  if let some tag := tag then children := children.push (item (← exprTree mode tag))
  let mut quasis := #[]
  for quasi in template.quasis do
    let text := (quasi.cooked.filter fun _ => quasi.cookedWellFormed).getD quasi.raw
    quasis := quasis.push (item (.literal (.templateQuasi text)))
  let mut expressions := #[]
  for expression in template.expressions do expressions := expressions.push (item (← exprTree mode expression))
  children := children.push (item (listNode .quasis quasis))
  children := children.push (item (listNode .expressions expressions))
  return .node (if tag.isSome then .taggedTemplate else .template) children
end

partial def treeToSubject : Tree → Except String Subject
  | .any _ => throw "cannot project a selector hole into a subject tree"
  | .literal value => pure (.literal value)
  | .containsString _ => throw "cannot project a selector predicate into a subject tree"
  | .containsBinding _ => throw "cannot project a selector predicate into a subject tree"
  | .stringRegex _ => throw "cannot project a selector predicate into a subject tree"
  | .identifier role name anchorEligible => pure (.identifier role name anchorEligible)
  | .node shape children => do
    let mut result := #[]
    for child in children do
      match child with
      | .gap => throw "cannot project a selector list gap into a subject tree"
      | .bindingGap _ => throw "cannot project a selector binding guard into a subject tree"
      | .floating _ => throw "cannot project a floating selector into a subject tree"
      | .item tree => result := result.push (← treeToSubject tree)
    return .node shape result

partial def treeToPattern : Tree → Except String PendingPattern
  | .any category => pure (.any category)
  | .literal value => pure (.literal value)
  | .containsString value => pure (.containsString value)
  | .containsBinding anchor => pure (.containsBinding .expression anchor)
  | .stringRegex compiled => pure (.stringRegex compiled)
  | .identifier role name _ => pure (.identifier role name)
  | .node shape children => do
    let mut result := #[]
    let mut bindingAnchors := #[]
    for child in children do
      match child with
      | .gap => result := result.push .gap
      | .floating tree => result := result.push (.floating (← treeToPattern tree))
      | .bindingGap anchor =>
        result := result.push .gap
        bindingAnchors := addAnchor bindingAnchors anchor
      | .item tree => result := result.push (.item (← treeToPattern tree))
    unless bindingAnchors.isEmpty do
      let .list _ := shape | throw "AST_CONTAINS_BINDING statement carrier escaped a selector list"
      pure ()
    let mut pattern := Selector.Match.Pattern.node shape result
    for anchor in bindingAnchors.reverse do
      pattern := .listContainsBinding anchor pattern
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
  treeToSubject (.node .statementWindow #[item (listNode .body children)])

/-- Project one source-match template statement, interpreting supported holes. -/
def pattern (topLevel : TopLevel) : Except String PendingPattern := do
  topLevelTree .pattern topLevel >>= treeToPattern

/-- One alignment part per authored top-level item, including run holes. -/
structure PatternWindow where
  parts : Array (Align.Part PendingPattern)
  deriving Inhabited

/-- Wrap the parts for structural matching against a whole `subjectWindow`. -/
def PatternWindow.toPattern (window : PatternWindow) : PendingPattern :=
  .node .statementWindow #[.item (.node (.list .body) window.parts)]

/-- Project an ordered source-match window. A top-level `STMT_LIST` is a gap
over the remaining statements in this window. -/
def patternWindow (topLevels : Array TopLevel) : Except String PatternWindow := do
  let mut parts := #[]
  for (topLevel, index) in topLevels.zipIdx do
    if let .statement statement := topLevel.item then
      if (stmtListHole .pattern statement).isSome then
        parts := parts.push Align.Part.gap
        continue
    let projected ← (pattern topLevel).mapError fun error => s!"window item {index}: {error}"
    parts := parts.push (.item projected)
  return { parts }

end Selector.Project

end
