module

public import Std
public import EsmSplit.ESTree.Syntax
public import Selector.Project

@[expose] public section

/-!
# Selector ambiguity repair hints

Reproduce the selector-feature part of Rust's `add_differentiators`: compare
the ambiguous candidate statements, then their preceding and following
statements, and emit each candidate's best individually unique feature. The
Rust shape index also ranks structural skeletons, but it skips them when
choosing an emitted differentiator, so they cannot change the relative order
of selector features.

This deliberately uses `Project.subject` as the supported-AST boundary. If a
candidate or neighbor cannot be projected, diagnostics fail closed with the
same projection error instead of claiming Rust-equivalent hints.
-/

open Lean (Json)

namespace Selector.Diagnostics

inductive TopLevelKind where
  | importDeclaration
  | functionDeclaration
  | classDeclaration
  | variableDeclaration
  | exportedFunctionDeclaration
  | exportedClassDeclaration
  | exportedVariableDeclaration
  | expressionStatement
  | statement
  | moduleDeclaration
  deriving Repr, BEq, Ord, Hashable, Inhabited

inductive VarKind where
  | var
  | let_
  | const
  deriving Repr, BEq, Ord, Hashable, Inhabited

inductive Feature where
  | topLevelKind (value : TopLevelKind)
  | varKind (value : VarKind)
  | functionArity (value : Nat)
  | stringLiteral (value : String)
  | numberLiteral (value : String)
  | boolLiteral (value : Bool)
  | objectKey (value : String)
  | classMember (value : String)
  | memberProperty (value : String)
  | callCallee (value : String)
  | importSource (value : String)
  deriving Repr, BEq, Ord, Hashable, Inhabited

structure Hint where
  candidateBodyIndex : Nat
  anchorBodyIndex : Nat
  anchor : Json
  deriving Inhabited

structure RankedHint where
  candidateBodyIndex : Nat
  anchorBodyIndex : Nat
  feature : Feature
  deriving Repr, Inhabited

/-- One entry per feature in first encounter order, even across sibling subtrees. -/
structure StatementFeatures where
  seen : Std.HashSet Feature := {}
  ordered : Array Feature := #[]
  deriving Inhabited

def StatementFeatures.insert (features : StatementFeatures) (feature : Feature) : StatementFeatures :=
  if features.seen.contains feature then features
  else { seen := features.seen.insert feature, ordered := features.ordered.push feature }

def isAnythingName (name : String) : Bool :=
  Selector.Project.isKeyword name "ANYTHING"

def topLevelKind : ESTree.ModuleItem → TopLevelKind
  | .import_ _ => .importDeclaration
  | .exportNamed declaration =>
    match declaration.declaration with
    | some (.function_ _) => .exportedFunctionDeclaration
    | some (.class_ _) => .exportedClassDeclaration
    | some (.variable _) => .exportedVariableDeclaration
    | none => .moduleDeclaration
  | .exportDefault _ | .exportAll _ => .moduleDeclaration
  | .statement (.declaration (.function_ _)) => .functionDeclaration
  | .statement (.declaration (.class_ _)) => .classDeclaration
  | .statement (.declaration (.variable _)) => .variableDeclaration
  | .statement (.expression ..) => .expressionStatement
  | .statement _ => .statement

def topLevelKindName : TopLevelKind → String
  | .importDeclaration => "import_declaration"
  | .functionDeclaration => "function_declaration"
  | .classDeclaration => "class_declaration"
  | .variableDeclaration => "variable_declaration"
  | .exportedFunctionDeclaration => "exported_function_declaration"
  | .exportedClassDeclaration => "exported_class_declaration"
  | .exportedVariableDeclaration => "exported_variable_declaration"
  | .expressionStatement => "expression_statement"
  | .statement => "statement"
  | .moduleDeclaration => "module_declaration"

def topLevelDecl : ESTree.ModuleItem → Option ESTree.Declaration
  | .statement (.declaration declaration) => some declaration
  | .exportNamed { declaration := some declaration, .. } => some declaration
  | _ => none

def asciiHexDigit (character : Char) : Bool :=
  ('0' ≤ character && character ≤ '9') ||
  ('a' ≤ character && character ≤ 'f') ||
  ('A' ≤ character && character ≤ 'F')

def volatileString (value : String) : Bool := Id.run do
  let chars := value.toList
  let tail := chars.reverse.takeWhile asciiHexDigit
  if tail.length < 4 then return false
  let stablePrefix := chars.take (chars.length - tail.length)
  return !stablePrefix.isEmpty && stablePrefix.any fun character =>
    character != '-' && character != '_' && character != '.'

def stableFeature : Feature → Bool
  | .stringLiteral value => !volatileString value
  | .callCallee value => value.contains '.'
  | _ => true

def stability : Feature → Nat
  | .topLevelKind _ | .varKind _ | .functionArity _ => 1
  | .stringLiteral value => if volatileString value then 0 else 2
  | .numberLiteral _ | .boolLiteral _ | .objectKey _ | .classMember _ |
    .memberProperty _ | .callCallee _ | .importSource _ => 2

def anchorClass : Feature → Nat
  | .stringLiteral _ | .numberLiteral _ | .boolLiteral _ | .objectKey _ => 0
  | .classMember _ | .memberProperty _ | .callCallee _ => 1
  | .topLevelKind _ | .varKind _ | .functionArity _ | .importSource _ => 2

def featureCost : Feature → Nat
  | .stringLiteral value | .numberLiteral value => value.toList.length
  | .objectKey value | .classMember value | .memberProperty value | .callCallee value =>
    value.toList.length
  | .boolLiteral _ => 1
  | .topLevelKind _ | .varKind _ | .functionArity _ | .importSource _ => 0

def featureBefore (left right : Feature) : Bool :=
  if stability left != stability right then stability left > stability right
  else if anchorClass left != anchorClass right then anchorClass left < anchorClass right
  else if featureCost left != featureCost right then featureCost left < featureCost right
  else compare left right == .lt

def featureJson : Feature → Json
  | .topLevelKind value => Json.mkObj [("kind", .str "top_level_kind"),
      ("value", .str (topLevelKindName value))]
  | .varKind .var => Json.mkObj [("kind", .str "var_kind"), ("value", .str "var")]
  | .varKind .let_ => Json.mkObj [("kind", .str "var_kind"), ("value", .str "let")]
  | .varKind .const => Json.mkObj [("kind", .str "var_kind"), ("value", .str "const")]
  | .functionArity value => Json.mkObj [("kind", .str "function_arity"), ("value", Lean.toJson value)]
  | .stringLiteral value => Json.mkObj [("kind", .str "string_literal"), ("value", .str value)]
  | .numberLiteral value => Json.mkObj [("kind", .str "number_literal"), ("value", .str value)]
  | .boolLiteral value => Json.mkObj [("kind", .str "bool_literal"), ("value", Lean.toJson value)]
  | .objectKey value => Json.mkObj [("kind", .str "object_key"), ("value", .str value)]
  | .classMember value => Json.mkObj [("kind", .str "class_member"), ("value", .str value)]
  | .memberProperty value => Json.mkObj [("kind", .str "member_property"), ("value", .str value)]
  | .callCallee value => Json.mkObj [("kind", .str "call_callee"), ("value", .str value)]
  | .importSource value => Json.mkObj [("kind", .str "import_source"), ("value", .str value)]

def child? (children : Array Selector.Match.Subject) (index : Nat) : Option Selector.Match.Subject :=
  children[index]?

def privateName? : Selector.Match.Subject → Option String
  | .node _ "PrivateIdentifier" labels _ => labels.head?
  | _ => none

def staticName? : Selector.Match.Subject → Option String
  | .identifier .literal name _ => if isAnythingName name then none else some name
  | .literal (.string value) => some value
  | .literal (.number value) => some value
  | .literal (.bigint value) => some value
  | _ => none

def propertyName? (subject : Selector.Match.Subject) : Option String :=
  staticName? subject <|> privateName? subject

partial def expressionLabel? : Selector.Match.Subject → Option String
  | .identifier .reference name _ => if isAnythingName name then none else some name
  | .node _ "Super" _ _ => some "super"
  | .node _ "ImportExpression" _ _ => some "import"
  | .node _ "MemberExpression" _ children => do
    let object ← child? children 0 >>= expressionLabel?
    let property ← child? children 1
    let some property := staticName? property <|> ("#" ++ ·) <$> privateName? property
      | none
    return object ++ "." ++ property
  | _ => none

def isRegexPredicateCall (children : Array Selector.Match.Subject) : Bool :=
  match child? children 0 with
  | some (.identifier .reference "STR_LITERAL_MATCHING_RE" _) => true
  | _ => false

def isHoleStatement (kind : String) (children : Array Selector.Match.Subject) : Bool :=
  if kind != "ExpressionStatement" then false
  else match child? children 0 with
    | some (.identifier .reference name _) =>
      Selector.Project.isKeyword name "STMT" || isAnythingName name
    | _ => false

def isObjectPropertyRun (children : Array Selector.Match.Subject) : Bool :=
  match child? children 0, child? children 1 with
  | some (.identifier .literal key _), some (.identifier .reference value _) =>
    key == value && isAnythingName key
  | _, _ => false

def isStringSubject : Selector.Match.Subject → Bool
  | .literal (.string _) => true
  | _ => false

def keyChildren (kind : String) (category : Selector.Match.Category) : Bool :=
  (kind == "Property" && category == .property) ||
  (category == .classMember && ["Constructor", "Method", "ClassProp"].contains kind)

partial def collectFeatures (features : StatementFeatures) (subject : Selector.Match.Subject) :
    StatementFeatures := Id.run do
  match subject with
  | .literal (.string value) => return features.insert (.stringLiteral value)
  | .literal (.number value) | .literal (.bigint value) => return features.insert (.numberLiteral value)
  | .literal (.bool value) => return features.insert (.boolLiteral value)
  | .literal _ | .identifier .. => return features
  | .node category kind _labels children =>
    if kind == "CallExpression" && isRegexPredicateCall children then return features
    if isHoleStatement kind children || (kind == "Property" && isObjectPropertyRun children) then
      return features
    let mut features := features
    if keyChildren kind category then
      if let some key := child? children 0 then
        if let some name := staticName? key then
          let feature := if category == .classMember then .classMember name else .objectKey name
          features := features.insert feature
        else if let some name := privateName? key then
          features := features.insert <| if category == .classMember then
            .classMember ("#" ++ name) else .objectKey ("#" ++ name)
    if kind == "MemberExpression" then
      if let some property := child? children 1 then
        if let some name := staticName? property then
          features := features.insert (.memberProperty name)
        else if let some name := privateName? property then
          features := features.insert (.memberProperty ("#" ++ name))
    if kind == "CallExpression" then
      if let some callee := child? children 0 then
        if let some name := expressionLabel? callee then
          features := features.insert (.callCallee name)
    else if kind == "ImportExpression" then
      features := features.insert (.callCallee "import")
    for (child, index) in children.zipIdx do
      let staticKey := keyChildren kind category && index == 0 && (propertyName? child).isSome
      let moduleSource := (kind == "Import" || kind == "ExportAll" || kind == "ExportNamed") &&
        index == 0 && isStringSubject child
      if !staticKey && !moduleSource then
        features := collectFeatures features child
    return features

def topLevelFeatures (topLevel : ESTree.TopLevel) : Except String (Array Feature) := do
  let mut features := StatementFeatures.insert {} (.topLevelKind (topLevelKind topLevel.item))
  match topLevelDecl topLevel.item with
  | some (.variable declaration) =>
    match declaration.kind with
    | .var => features := features.insert (.varKind .var)
    | .let_ => features := features.insert (.varKind .let_)
    | .const => features := features.insert (.varKind .const)
    | .using | .awaitUsing => pure ()
  | some (.function_ function) =>
    features := features.insert (.functionArity function.params.size)
  | _ => pure ()
  if let .import_ declaration := topLevel.item then
    if !declaration.attributes.isEmpty then
      throw "import attributes are not supported by selector differentiator extraction"
    match declaration.source.string? with
    | some source => features := features.insert (.importSource source)
    | none => throw "cannot derive selector diagnostic import-source feature"
  if let .exportNamed declaration := topLevel.item then
    if !declaration.attributes.isEmpty then
      throw "export attributes are not supported by selector differentiator extraction"
  if let .exportAll declaration := topLevel.item then
    if !declaration.attributes.isEmpty then
      throw "export attributes are not supported by selector differentiator extraction"
  let subject ← Selector.Project.subject topLevel
  return (collectFeatures features subject).ordered

def featuresForStatement (program : ESTree.Program) (statement : Nat) : Except String (Array Feature) := do
  let some topLevel := program.body[statement]? | throw s!"selector diagnostic references missing top-level statement {statement}"
  (topLevelFeatures topLevel).mapError fun error =>
    s!"cannot compute selector differentiator for top-level statement {statement}: {error}"

def statementAtOffset (bodySize statement : Nat) (offset : Int) : Option Nat :=
  match offset with
  | 0 => if statement < bodySize then some statement else none
  | -1 => if statement > 0 then some (statement - 1) else none
  | 1 => if statement + 1 < bodySize then some (statement + 1) else none
  | _ => none

/-- All eligible features have selectivity one, so only their remaining rank
matters. Keep the first minimum in statement order. -/
def bestUniqueFeature (counts : Std.HashMap Feature Nat) (features : Array Feature) :
    Option Feature := Id.run do
  let mut best : Option Feature := none
  for feature in features do
    if counts[feature]? == some 1 && stableFeature feature then
      if best.all (featureBefore feature) then best := some feature
  return best

def rankHintBefore (left right : RankedHint) : Bool :=
  if left.candidateBodyIndex != right.candidateBodyIndex then
    left.candidateBodyIndex < right.candidateBodyIndex
  else if left.anchorBodyIndex != right.anchorBodyIndex then
    left.anchorBodyIndex < right.anchorBodyIndex
  else compare left.feature right.feature != .gt

def hintJson (hint : RankedHint) : Hint := {
  candidateBodyIndex := hint.candidateBodyIndex
  anchorBodyIndex := hint.anchorBodyIndex
  anchor := featureJson hint.feature
}

/-- Compute Rust-compatible hints for a non-truncated ambiguity. Candidate body
indices are retained with duplicates so two places in one statement suppress a
hint for that shared site. -/
def differentiators (program : ESTree.Program) (candidateBodyIndices : Array Nat) :
    Except String (Array Hint) := do
  let mut candidateIndices := #[]
  for index in candidateBodyIndices do
    if !candidateIndices.contains index then candidateIndices := candidateIndices.push index
  let shared := candidateIndices.filter fun index =>
    (candidateBodyIndices.filter (· == index)).size > 1
  let mut pending := candidateIndices.filter fun index => !shared.contains index
  let mut result : Array RankedHint := #[]
  for offset in ([0, -1, 1] : List Int) do
    if pending.isEmpty then break
    let mut items : Array (Nat × Nat × Array Feature) := #[]
    let mut counts : Std.HashMap Feature Nat := {}
    for candidate in candidateIndices do
      if let some anchor := statementAtOffset program.body.size candidate offset then
        let features ← featuresForStatement program anchor
        for feature in features do
          counts := counts.alter feature fun count => some (count.getD 0 + 1)
        items := items.push (candidate, anchor, features)
    for (candidate, anchor, features) in items do
      if pending.contains candidate then
        if let some feature := bestUniqueFeature counts features then
          pending := pending.filter (· != candidate)
          result := result.push { candidateBodyIndex := candidate, anchorBodyIndex := anchor, feature }
  return (result.toList.mergeSort rankHintBefore).toArray.map hintJson

end Selector.Diagnostics

end
