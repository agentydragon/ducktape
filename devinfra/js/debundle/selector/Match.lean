module

public import Selector.Align
public import Selector.Alpha
public import Selector.Regex
public import Selector.Shape

@[expose] public section

/-!
# Structural selector matching

The syntax adapter represents nodes with a typed shape and ordered
children. Lists are explicit nodes so a gap can absorb only siblings of the
same syntactic list. Identifier roles distinguish declarations, references and
literal property names. Unsupported syntax must be rejected by the adapter.
-/

namespace Selector.Match

inductive IdentifierRole where
  | reference | binding | literal
  deriving Repr, BEq, Hashable, Inhabited

/-- Literal values are distinct from property names and other node labels.
Numbers retain the matching representation chosen by the source adapter. -/
inductive Literal where
  | string (value : String)
  /-- Cooked template text, or raw text when the cooked form is absent. -/
  | templateQuasi (value : String)
  | number (value : String)
  | bigint (value : String)
  | bool (value : Bool)
  | null
  | regex (pattern flags : String)
  deriving Repr, BEq, Hashable, Inhabited

inductive Subject where
  | literal (value : Literal)
  | identifier (role : IdentifierRole) (name : String) (anchorEligible : Bool := false)
  | node (shape : Shape) (children : Array Subject)
  deriving Inhabited

def Subject.category : Subject → Category
  | .literal (.templateQuasi _) => .other
  | .literal _ => .expression
  | .identifier .binding _ _ => .pattern
  | .identifier .. => .expression
  | .node shape _ => shape.category

/-- The payload changes once, when all authored anchors have settled.
Every child, including a list guard's inner pattern, shares that phase. -/
inductive Pattern (α : Type) where
  | any (category : Category)
  | literal (value : Literal)
  /-- An expression subtree containing this decoded string literal. -/
  | containsString (value : String)
  | containsBinding (category : Category) (anchor : α)
  /-- Test the entire list for the anchor, then align the same list with `inner`. -/
  | listContainsBinding (anchor : α) (inner : Pattern α)
  /-- A compiled `STR_LITERAL_MATCHING_RE` predicate. -/
  | stringRegex (pattern : Debundle.SelectorRegex.Compiled)
  | identifier (role : IdentifierRole) (name : String)
  | node (shape : Shape) (children : Array (Align.Part (Pattern α)))
  deriving Inhabited

structure ResolvedAnchor where
  name : String
  binding : String
  deriving Inhabited

structure BindingMismatch where
  template : String
  source : String
  deriving Repr, BEq

abbrev PendingPattern := Pattern String
abbrev ResolvedPattern := Pattern ResolvedAnchor

partial def containsString (subject : Subject) (expected : String) : Bool :=
  match subject with
  | .literal (.string value) | .literal (.templateQuasi value) => value == expected
  | .node _ children => children.any (containsString · expected)
  | _ => false

/-- Anchors settle within one chunk, where a name denotes at most one module
binding, import or unshadowed global. Nested and unresolved references cannot
witness that identity, even under a hole that skips their declarations. -/
partial def containsReference (subject : Subject) (name : String) : Bool :=
  match subject with
  | .identifier .reference value true => value == name
  | .node _ children => children.any (containsReference · name)
  | _ => false

def addAnchor (anchors : Array String) (anchor : String) : Array String :=
  if anchors.contains anchor then anchors else anchors.push anchor

/-- The unresolved authored anchors a candidate collector must settle before
matching this pattern. The result preserves first occurrence order. -/
partial def bindingAnchors (pattern : PendingPattern) : Array String := Id.run do
  let anchors := match pattern with
    | .containsBinding _ anchor => #[anchor]
    | .listContainsBinding anchor inner => #[anchor] ++ bindingAnchors inner
    | .node _ children => children.foldl (fun found part =>
        match part with
        | Align.Part.gap => found
        | Align.Part.item child | Align.Part.floating child => found ++ bindingAnchors child) #[]
    | _ => #[]
  return anchors.foldl addAnchor #[]

def settledBinding (bindings : List (String × String)) (anchor : String) : Except String ResolvedAnchor := do
  match bindings.filter (fun (name, _) => name == anchor) with
  | [(_, binding)] => return ⟨anchor, binding⟩
  | [] => throw s!"unresolved AST_CONTAINS_BINDING anchor `{anchor}`"
  | _ => throw s!"multiple settled bindings for AST_CONTAINS_BINDING anchor `{anchor}`"

mutual
/-- Replace each authored one-argument binding predicate with the resolved
predicate the structural matcher understands. Duplicate or missing anchor
bindings fail closed instead of selecting a candidate subject identifier. -/
partial def bindAnchors (pattern : PendingPattern) (bindings : List (String × String)) :
    Except String ResolvedPattern := do
  match pattern with
  | .containsBinding category anchor =>
    return .containsBinding category (← settledBinding bindings anchor)
  | .listContainsBinding anchor inner =>
    return .listContainsBinding (← settledBinding bindings anchor) (← bindAnchors inner bindings)
  | .node shape children =>
    let children ← bindPartAnchors children bindings
    return .node shape children
  | .any category => return .any category
  | .literal value => return .literal value
  | .containsString value => return .containsString value
  | .stringRegex regex => return .stringRegex regex
  | .identifier role name => return .identifier role name

/-- Bind a window or nested child list without changing alignment positions. -/
partial def bindPartAnchors (parts : Array (Align.Part PendingPattern)) (bindings : List (String × String)) :
    Except String (Array (Align.Part ResolvedPattern)) :=
  parts.mapM fun part => do
    match part with
    | .gap => return .gap
    | .item child => return .item (← bindAnchors child bindings)
    | .floating child => return .floating (← bindAnchors child bindings)
end

/-- Match a resolved tree using the enclosing alignment's remaining work. -/
partial def matchTreeM (pattern : ResolvedPattern) (subject : Subject)
    (mode : Alpha.Mode) (state : Alpha.State) : Align.WorkM String (Option Alpha.State) := do
  match pattern, subject with
  | .any expected, _ => return if subject.category == expected then some state else none
  | .literal expected, .literal actual => return if expected == actual then some state else none
  | .containsString expected, _ =>
    return if subject.category == .expression && containsString subject expected then some state else none
  | .containsBinding category ⟨anchor, binding⟩, _ =>
    if subject.category != category || !containsReference subject binding then return none
    return Alpha.reference state anchor binding .alpha
  | .listContainsBinding ⟨anchor, binding⟩ inner, .node (.list _) subjects =>
    if !subjects.any (containsReference · binding) then return none
    let some state := Alpha.reference state anchor binding .alpha | return none
    matchTreeM inner subject mode state
  | .stringRegex regex, .literal (.string value) =>
    return if ← liftM (Debundle.SelectorRegex.matchesCompiled regex value) then some state else none
  | .identifier role name, .identifier actual value _ =>
    if role != actual then return none
    return match role with
      | .literal => if name == value then some state else none
      | .reference => Alpha.reference state name value mode
      | .binding => Alpha.binding state name value mode
  | .node shape children, .node actual subjects =>
    if shape != actual then return none
    let oldVar := state.inVar
    let frame := shape.frame
    let state := if mode == .alpha then
      let state := { state with inVar := shape.inVar oldVar }
      match frame with
      | some kind => Alpha.push state kind
      | none => state
    else state
    let some result ← Align.alignM "selector nested alignment budget exhausted"
        (fun child target current => matchTreeM child target mode current)
        children subjects state | return none
    let result := if mode == .alpha && frame.isSome then Alpha.pop result.state else result.state
    return some { result with inVar := oldVar }
  | _, _ => return none

def defaultBudget := 100000

/-- Match a single resolved pattern with its own work budget. -/
def matchTree (pattern : ResolvedPattern) (subject : Subject)
    (mode : Alpha.Mode) (state : Alpha.State) : Except String (Option Alpha.State) := do
  (matchTreeM pattern subject mode state).run' defaultBudget

structure BindingScan where
  state : Alpha.State
  mismatch : Option BindingMismatch := none
  remaining : Nat

mutual
partial def firstBindingMismatchM (pattern : ResolvedPattern) (subject : Subject)
    (state : Alpha.State) (fuel : Nat) : Option BindingScan := Id.run do
  if fuel == 0 then return none
  let fuel := fuel - 1
  match pattern, subject with
  | .identifier .reference name, .identifier .reference value _ =>
    match Alpha.reference state name value .alpha with
    | some next => return some ⟨next, none, fuel⟩
    | none => return some ⟨state, some ⟨name, value⟩, fuel⟩
  | .identifier .binding name, .identifier .binding value _ =>
    match Alpha.binding state name value .alpha with
    | some next => return some ⟨next, none, fuel⟩
    | none => return some ⟨state, some ⟨name, value⟩, fuel⟩
  | .containsBinding category ⟨anchor, binding⟩, _ =>
    if subject.category != category || !containsReference subject binding then return none
    match Alpha.reference state anchor binding .alpha with
    | some next => return some ⟨next, none, fuel⟩
    | none => return some ⟨state, some ⟨anchor, binding⟩, fuel⟩
  | .listContainsBinding ⟨anchor, binding⟩ inner, .node (.list _) subjects =>
    if !subjects.any (containsReference · binding) then return none
    let some next := Alpha.reference state anchor binding .alpha |
      return some ⟨state, some ⟨anchor, binding⟩, fuel⟩
    firstBindingMismatchM inner subject next fuel
  | .identifier role _, .identifier actual _ _ =>
    return if role == actual then some ⟨state, none, fuel⟩ else none
  | .node shape children, .node actual subjects =>
    if shape != actual then return none
    let oldVar := state.inVar
    let state := { state with inVar := shape.inVar oldVar }
    let state := (shape.frame.map (Alpha.push state)).getD state
    let some scanned := firstBindingMismatchPartsM state children subjects fuel | return none
    if scanned.mismatch.isSome then return some scanned
    let state := if shape.frame.isSome then Alpha.pop scanned.state else scanned.state
    return some { scanned with state := { state with inVar := oldVar } }
  | .any _, _ | .literal _, .literal _ | .containsString _, _ | .stringRegex _, .literal _ =>
    return some ⟨state, none, fuel⟩
  | _, _ => return none

partial def firstBindingMismatchPartsM (state : Alpha.State)
    (patterns : Array (Align.Part ResolvedPattern)) (subjects : Array Subject)
    (fuel : Nat) : Option BindingScan := Id.run do
  if patterns.size != subjects.size then return none
  let mut state := state
  let mut fuel := fuel
  for (part, subject) in patterns.zip subjects do
    if fuel == 0 then return none
    fuel := fuel - 1
    let .item pattern := part | return none
    let some scanned := firstBindingMismatchM pattern subject state fuel | return none
    if scanned.mismatch.isSome then return some scanned
    state := scanned.state
    fuel := scanned.remaining
  return some ⟨state, none, fuel⟩
end

/-- As `firstBindingMismatch`, with a separate fuel bound for its diagnostic
walk. Budget exhaustion suppresses the hint without changing selector matching. -/
def firstBindingMismatchWithBudget (pattern : ResolvedPattern) (subject : Subject)
    (state : Alpha.State) (budget : Nat) : Except String (Option BindingMismatch) := do
  let some _ ← matchTree pattern subject .alpha { free := state.free } | return none
  return (firstBindingMismatchM pattern subject state budget).bind (·.mismatch)

/-- Explain an alpha-only failure in a statement, retaining the first
incompatible identifier pair. Structural and literal mismatches have no hint. -/
def firstBindingMismatch (pattern : ResolvedPattern) (subject : Subject) (state : Alpha.State) :
    Except String (Option BindingMismatch) := firstBindingMismatchWithBudget pattern subject state 4096

/-- Match a fixed contiguous top-level window, keeping free-name and lexical
correspondence across all statements in the window. -/
def matchWindow (patterns : Array ResolvedPattern) (subjects : Array Subject)
    (mode : Alpha.Mode) (initial : Alpha.State) : Except String (Option Alpha.State) :=
  (do
    if patterns.size != subjects.size then return none
    let mut state := initial
    for (pattern, subject) in patterns.zip subjects do
      Align.spend "selector window match budget exhausted"
      let some next ← matchTreeM pattern subject mode state | return none
      state := next
    return some state : Align.WorkM String (Option Alpha.State)).run' defaultBudget

end Selector.Match

end
