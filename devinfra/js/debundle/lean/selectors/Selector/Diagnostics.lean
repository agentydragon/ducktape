import EsmSplit.ESTree.Syntax
import Selector.Project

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

private inductive TopLevelKind where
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
  deriving Repr, BEq, Ord, Inhabited

private inductive VarKind where
  | var
  | let_
  | const
  deriving Repr, BEq, Ord, Inhabited

private inductive Feature where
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
  deriving Repr, BEq, Ord, Inhabited

structure Hint where
  candidateBodyIndex : Nat
  anchorBodyIndex : Nat
  anchor : Json
  deriving Inhabited

private structure RankedHint where
  candidateBodyIndex : Nat
  anchorBodyIndex : Nat
  feature : Feature
  deriving Repr, Inhabited

private def pushUnique (features : Array Feature) (feature : Feature) : Array Feature :=
  if features.contains feature then features else features.push feature

private def pushAll (into : Array Feature) (source : Array Feature) : Array Feature :=
  source.foldl pushUnique into

private def isAnythingName (name : String) : Bool :=
  name == "ANYTHING" || name.startsWith "ANYTHING_"

private def topLevelKind : ESTree.ModuleItem → TopLevelKind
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

private def topLevelKindName : TopLevelKind → String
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

private def topLevelDecl : ESTree.ModuleItem → Option ESTree.Declaration
  | .statement (.declaration declaration) => some declaration
  | .exportNamed { declaration := some declaration, .. } => some declaration
  | _ => none

private def asciiHexDigit (character : Char) : Bool :=
  ('0' ≤ character && character ≤ '9') ||
  ('a' ≤ character && character ≤ 'f') ||
  ('A' ≤ character && character ≤ 'F')

private def volatileString (value : String) : Bool := Id.run do
  let chars := value.toList
  let tail := chars.reverse.takeWhile asciiHexDigit
  if tail.length < 4 then return false
  let stablePrefix := chars.take (chars.length - tail.length)
  return !stablePrefix.isEmpty && stablePrefix.any fun character =>
    character != '-' && character != '_' && character != '.'

private def stableFeature : Feature → Bool
  | .stringLiteral value => !volatileString value
  | .callCallee value => value.contains '.'
  | _ => true

private def stability : Feature → Nat
  | .topLevelKind _ | .varKind _ | .functionArity _ => 1
  | .stringLiteral value => if volatileString value then 0 else 2
  | .numberLiteral _ | .boolLiteral _ | .objectKey _ | .classMember _ |
    .memberProperty _ | .callCallee _ | .importSource _ => 2

private def anchorClass : Feature → Nat
  | .stringLiteral _ | .numberLiteral _ | .boolLiteral _ | .objectKey _ => 0
  | .classMember _ | .memberProperty _ | .callCallee _ => 1
  | .topLevelKind _ | .varKind _ | .functionArity _ | .importSource _ => 2

private def featureCost : Feature → Nat
  | .stringLiteral value | .numberLiteral value => value.toList.length
  | .objectKey value | .classMember value | .memberProperty value | .callCallee value =>
    value.toList.length
  | .boolLiteral _ => 1
  | .topLevelKind _ | .varKind _ | .functionArity _ | .importSource _ => 0

private def featureBefore (left right : Feature) (leftSelectivity rightSelectivity : Nat) : Bool :=
  if leftSelectivity != rightSelectivity then leftSelectivity < rightSelectivity
  else if stability left != stability right then stability left > stability right
  else if anchorClass left != anchorClass right then anchorClass left < anchorClass right
  else if featureCost left != featureCost right then featureCost left < featureCost right
  else compare left right == .lt

private def featureJson : Feature → Json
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

private def child? (children : Array Selector.Match.Subject) (index : Nat) : Option Selector.Match.Subject :=
  children[index]?

private def privateName? : Selector.Match.Subject → Option String
  | .node _ "PrivateIdentifier" labels _ => labels.head?
  | _ => none

private def staticName? : Selector.Match.Subject → Option String
  | .identifier .literal name => if isAnythingName name then none else some name
  | .literal (.string value) => some value
  | .literal (.number value) => some value
  | .literal (.bigint value) => some value
  | _ => none

private def propertyName? (subject : Selector.Match.Subject) : Option String :=
  staticName? subject <|> privateName? subject

private partial def expressionLabel? : Selector.Match.Subject → Option String
  | .identifier .reference name => if isAnythingName name then none else some name
  | .node _ "Super" _ _ => some "super"
  | .node _ "ImportExpression" _ _ => some "import"
  | .node _ "MemberExpression" _ children => do
    let object ← child? children 0 >>= expressionLabel?
    let property ← child? children 1
    let some property := staticName? property <|> ("#" ++ ·) <$> privateName? property
      | none
    return object ++ "." ++ property
  | _ => none

private def isRegexPredicateCall (children : Array Selector.Match.Subject) : Bool :=
  match child? children 0 with
  | some (.identifier .reference "STR_LITERAL_MATCHING_RE") => true
  | _ => false

private def isHoleStatement (kind : String) (children : Array Selector.Match.Subject) : Bool :=
  if kind != "ExpressionStatement" then false
  else match child? children 0 with
    | some (.identifier .reference name) =>
      name == "STMT" || name.startsWith "STMT_" || name == "ANYTHING" || name.startsWith "ANYTHING_"
    | _ => false

private def isObjectPropertyRun (children : Array Selector.Match.Subject) : Bool :=
  match child? children 0, child? children 1 with
  | some (.identifier .literal key), some (.identifier .reference value) =>
    key == value && isAnythingName key
  | _, _ => false

private def isStringSubject : Selector.Match.Subject → Bool
  | .literal (.string _) => true
  | _ => false

private def keyChildren (kind : String) (category : Selector.Match.Category) : Bool :=
  (kind == "Property" && category == .property) ||
  (category == .classMember && ["Constructor", "Method", "ClassProp"].contains kind)

private partial def subjectFeatures (subject : Selector.Match.Subject) : Array Feature := Id.run do
  match subject with
  | .literal (.string value) => return #[.stringLiteral value]
  | .literal (.number value) | .literal (.bigint value) => return #[.numberLiteral value]
  | .literal (.bool value) => return #[.boolLiteral value]
  | .literal _ | .identifier .. => return #[]
  | .node category kind _labels children =>
    if kind == "CallExpression" && isRegexPredicateCall children then return #[]
    if isHoleStatement kind children || (kind == "Property" && isObjectPropertyRun children) then
      return #[]
    let mut features := #[]
    if keyChildren kind category then
      if let some key := child? children 0 then
        if let some name := staticName? key then
          let feature := if category == .classMember then .classMember name else .objectKey name
          features := pushUnique features feature
        else if let some name := privateName? key then
          features := pushUnique features <| if category == .classMember then
            .classMember ("#" ++ name) else .objectKey ("#" ++ name)
    if kind == "MemberExpression" then
      if let some property := child? children 1 then
        if let some name := staticName? property then
          features := pushUnique features (.memberProperty name)
        else if let some name := privateName? property then
          features := pushUnique features (.memberProperty ("#" ++ name))
    if kind == "CallExpression" then
      if let some callee := child? children 0 then
        if let some name := expressionLabel? callee then
          features := pushUnique features (.callCallee name)
    else if kind == "ImportExpression" then
      features := pushUnique features (.callCallee "import")
    for (child, index) in children.zipIdx do
      let staticKey := keyChildren kind category && index == 0 && (propertyName? child).isSome
      let moduleSource := (kind == "Import" || kind == "ExportAll" || kind == "ExportNamed") &&
        index == 0 && isStringSubject child
      if !staticKey && !moduleSource then
        features := pushAll features (subjectFeatures child)
    return features

private def topLevelFeatures (topLevel : ESTree.TopLevel) : Except String (Array Feature) := do
  let mut features := #[.topLevelKind (topLevelKind topLevel.item)]
  match topLevelDecl topLevel.item with
  | some (.variable declaration) =>
    match declaration.kind with
    | .var => features := pushUnique features (.varKind .var)
    | .let_ => features := pushUnique features (.varKind .let_)
    | .const => features := pushUnique features (.varKind .const)
    | .using | .awaitUsing => pure ()
  | some (.function_ function) =>
    features := pushUnique features (.functionArity function.params.size)
  | _ => pure ()
  if let .import_ declaration := topLevel.item then
    if !declaration.attributes.isEmpty then
      throw "import attributes are not supported by selector differentiator extraction"
    match declaration.source.string? with
    | some source => features := pushUnique features (.importSource source)
    | none => throw "cannot derive selector diagnostic import-source feature"
  if let .exportNamed declaration := topLevel.item then
    if !declaration.attributes.isEmpty then
      throw "export attributes are not supported by selector differentiator extraction"
  if let .exportAll declaration := topLevel.item then
    if !declaration.attributes.isEmpty then
      throw "export attributes are not supported by selector differentiator extraction"
  let subject ← Selector.Project.subject topLevel
  return pushAll features (subjectFeatures subject)

private def featuresForStatement (program : ESTree.Program) (statement : Nat) : Except String (Array Feature) := do
  let some topLevel := program.body[statement]? | throw s!"selector diagnostic references missing top-level statement {statement}"
  (topLevelFeatures topLevel).mapError fun error =>
    s!"cannot compute selector differentiator for top-level statement {statement}: {error}"

private def statementAtOffset (bodySize statement : Nat) (offset : Int) : Option Nat :=
  match offset with
  | 0 => if statement < bodySize then some statement else none
  | -1 => if statement > 0 then some (statement - 1) else none
  | 1 => if statement + 1 < bodySize then some (statement + 1) else none
  | _ => none

private def countFeature (items : Array (Nat × Nat × Array Feature)) (feature : Feature) : Nat :=
  items.foldl (fun count (_, _, features) => count + if features.contains feature then 1 else 0) 0

private def bestUniqueFeature (items : Array (Nat × Nat × Array Feature)) (itemIndex : Nat) : Option Feature := Id.run do
  let some (_, _, features) := items[itemIndex]? | return none
  let ranked := features.toList.mergeSort fun left right =>
    featureBefore left right (countFeature items left) (countFeature items right)
  return ranked.find? fun feature =>
    countFeature items feature == 1 && stableFeature feature

private def rankHintBefore (left right : RankedHint) : Bool :=
  if left.candidateBodyIndex != right.candidateBodyIndex then
    left.candidateBodyIndex < right.candidateBodyIndex
  else if left.anchorBodyIndex != right.anchorBodyIndex then
    left.anchorBodyIndex < right.anchorBodyIndex
  else compare left.feature right.feature != .gt

private def hintJson (hint : RankedHint) : Hint := {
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
    for candidate in candidateIndices do
      if let some anchor := statementAtOffset program.body.size candidate offset then
        items := items.push (candidate, anchor, ← featuresForStatement program anchor)
    for ((candidate, anchor, _), itemIndex) in items.zipIdx do
      if pending.contains candidate then
        if let some feature := bestUniqueFeature items itemIndex then
          pending := pending.filter (· != candidate)
          result := result.push { candidateBodyIndex := candidate, anchorBodyIndex := anchor, feature }
  return (result.toList.mergeSort rankHintBefore).toArray.map hintJson

end Selector.Diagnostics
