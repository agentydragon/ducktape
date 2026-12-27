module

public import Std
public import ESTree.Node
public import Selector.Project

@[expose] public section

/-!
# Selector ambiguity repair hints

Compare the ambiguous candidate statements, then their preceding and following
statements, and emit each candidate's best individually unique feature.

This deliberately uses `Project.subject` as the supported-AST boundary. If a
candidate or neighbor cannot be projected, diagnostics fail closed with the
same projection error instead of guessing hints.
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
  Selector.Project.holeKind? name == some .anything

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

def visibleName? (name : String) : Option String :=
  if isAnythingName name then none else some name

def memberName? : ESTree.MemberProperty → Option String
  | .identifier id => visibleName? id.name
  | .privateName name => some ("#" ++ name)
  | .computed _ => none

partial def expressionLabel? : ESTree.Expr → Option String
  | .identifier id => visibleName? id.name
  | .super => some "super"
  | .importCall .. => some "import"
  | .member member => do
    let object ← expressionLabel? member.object
    let property ← memberName? member.property
    return object ++ "." ++ property
  | _ => none

/-- Static keys are names, even when quoted. Only computed keys have an
expression subtree contributing literal features. -/
def keyFeatures (features : StatementFeatures) (feature : String → Feature)
    (key : ESTree.PropertyKey) (values : Array ESTree.Node) :
    Except String (StatementFeatures × Array ESTree.Node) := do
  let name ← match key with
    | .identifier id => pure id.name
    | .literal literal => Project.propertyLiteralName literal
    | .privateName name => pure ("#" ++ name)
    | .computed expr => return (features, #[.ofExpr expr] ++ values)
  return (if isAnythingName name then features else features.insert (feature name), values)

/-- Keep the selector projection as the admission check, but read named fields
from the original tree. Ranking compares features, independent of walk order. -/
partial def collectFeatures (features : StatementFeatures) (node : ESTree.Node) :
    Except String StatementFeatures := do
  let (features, children) ← match node with
    | .literal literal =>
      match ← Project.literalValue literal with
      | .string value => return features.insert (.stringLiteral value)
      | .number value | .bigint value => return features.insert (.numberLiteral value)
      | .bool value => return features.insert (.boolLiteral value)
      | _ => return features
    | .expr (.call callee ..) =>
      if let .identifier id := callee then
        if id.name == "STR_LITERAL_MATCHING_RE" then return features
      let features := match expressionLabel? callee with
        | some name => features.insert (.callCallee name)
        | none => features
      pure (features, node.children)
    | .expr (.importCall ..) => pure (features.insert (.callCallee "import"), node.children)
    | .expr (.member member) =>
      let features := match memberName? member.property with
        | some name => features.insert (.memberProperty name)
        | none => features
      pure (features, node.children)
    | .property p => keyFeatures features .objectKey p.key #[.ofExpr p.value]
    | .patternProperty key value _ => keyFeatures features .objectKey key #[.ofPattern value]
    | .classMember (.method m) =>
      keyFeatures features .classMember m.key (ESTree.Node.ofFunction m.value)
    | .classMember (.property p) =>
      keyFeatures features .classMember p.key (ESTree.Node.ofOptExpr p.value)
    -- Module requests and specifier names aren't literal expressions.
    | .moduleItem (.import_ _) | .moduleItem (.exportAll _) => return features
    | .moduleItem (.exportNamed d) => pure (features, d.declaration.toArray.map ESTree.Node.ofDeclaration)
    | _ => pure (features, node.children)
  children.foldlM collectFeatures features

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
  let _ ← Project.subject topLevel
  return (← collectFeatures features (.ofModuleItem topLevel.item)).ordered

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

/-- Compute hints for a non-truncated ambiguity. Candidate body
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
