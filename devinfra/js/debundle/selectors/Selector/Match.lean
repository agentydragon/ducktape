module

public import Selector.Align
public import Selector.Alpha
public import SelectorRegex

@[expose] public section

/-!
# Structural selector matching

The syntax adapter represents nodes with a kind, invariant labels, and ordered
children. Lists are explicit nodes so a gap can absorb only siblings of the
same syntactic list. Identifier roles distinguish declarations, references and
literal property names. Unsupported syntax must be rejected by the adapter.
-/

namespace Selector.Match

inductive Category where
  | expression | statement | pattern | property | classMember | declarator | other
  deriving Repr, BEq, Hashable, Inhabited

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
  | node (category : Category) (kind : String) (labels : List String) (children : Array Subject)
  deriving Inhabited

def Subject.category : Subject → Category
  | .literal (.templateQuasi _) => .other
  | .literal _ => .expression
  | .identifier .binding _ _ => .pattern
  | .identifier .. => .expression
  | .node category .. => category

inductive Pattern where
  | any (category : Category)
  | literal (value : Literal)
  /-- An expression subtree containing this decoded string literal. -/
  | containsString (value : String)
  /-- A resolved anchor and the source binding it must reference. -/
  | containsBinding (category : Category) (anchor binding : String)
  /-- A statement-list hole checks the entire list for its resolved anchor,
  then aligns `inner` with that same list. -/
  | listContainsBinding (anchor binding : String) (inner : Pattern)
  /-- An authored binding predicate waiting for its anchor to settle. The
  resolver must bind this before calling `matchTree`; it never searches the
  subject for an arbitrary identifier to use as the anchor. -/
  | containsBindingPending (category : Category) (anchor : String)
  /-- The deferred statement-list form of `containsBindingPending`. -/
  | listContainsBindingPending (anchor : String) (inner : Pattern)
  /-- Match selector members as an unordered injective subset. -/
  | unorderedMembers (members : Array (String × Pattern))
  /-- A compiled `STR_LITERAL_MATCHING_RE` predicate. -/
  | stringRegex (pattern : Debundle.SelectorRegex.Compiled)
  | identifier (role : IdentifierRole) (name : String)
  /-- A node may open a lexical frame or set the var-declaration state while
  its children are matched. `resetVar` applies to nested function/class nodes. -/
  | node (category : Category) (kind : String) (labels : List String)
      (frame : Option Alpha.FrameKind) (varDeclaration : Option Bool) (resetVar : Bool)
      (children : Array (Align.Part Pattern))
  deriving Inhabited

partial def containsString (subject : Subject) (expected : String) : Bool :=
  match subject with
  | .literal (.string value) | .literal (.templateQuasi value) => value == expected
  | .node _ _ _ children => children.any (containsString · expected)
  | _ => false

/-- Anchors settle within one chunk, where a name denotes at most one module
binding, import or unshadowed global. Nested and unresolved references cannot
witness that identity, even under a hole that skips their declarations. -/
partial def containsReference (subject : Subject) (name : String) : Bool :=
  match subject with
  | .identifier .reference value true => value == name
  | .node _ _ _ children => children.any (containsReference · name)
  | _ => false

def addAnchor (anchors : Array String) (anchor : String) : Array String :=
  if anchors.contains anchor then anchors else anchors.push anchor

/-- The unresolved authored anchors a candidate collector must settle before
matching this pattern. The result preserves first occurrence order. -/
partial def bindingAnchors (pattern : Pattern) : Array String := Id.run do
  let anchors := match pattern with
    | .containsBindingPending _ anchor => #[anchor]
    | .listContainsBindingPending anchor inner => #[anchor] ++ bindingAnchors inner
    | .listContainsBinding _ _ inner => bindingAnchors inner
    | .node _ _ _ _ _ _ children => children.foldl (fun found part =>
        match part with
        | Align.Part.gap => found
        | Align.Part.item child | Align.Part.floating child => found ++ bindingAnchors child) #[]
    | .unorderedMembers members =>
      members.flatMap fun (member : String × Pattern) => bindingAnchors member.2
    | _ => #[]
  return anchors.foldl addAnchor #[]

def settledBinding (bindings : List (String × String)) (anchor : String) : Except String String := do
  match bindings.filter (fun (name, _) => name == anchor) with
  | [(_, binding)] => return binding
  | [] => throw s!"unresolved AST_CONTAINS_BINDING anchor `{anchor}`"
  | _ => throw s!"multiple settled bindings for AST_CONTAINS_BINDING anchor `{anchor}`"

def patternMethodKey : Pattern → Option String
  | .node .classMember "Method" labels _ _ _ children =>
    match children[0]? with
    | some (Align.Part.item (Pattern.identifier .literal name)) => some (String.intercalate ":" labels ++ ":" ++ name)
    | some (Align.Part.item (Pattern.literal (.string name))) => some (String.intercalate ":" labels ++ ":" ++ name)
    | _ => none
  | _ => none

def subjectMethodKey : Subject → Option String
  | .node .classMember "Method" labels children =>
    match children[0]? with
    | some (Subject.identifier .literal name _) => some (String.intercalate ":" labels ++ ":" ++ name)
    | some (Subject.literal (.string name)) => some (String.intercalate ":" labels ++ ":" ++ name)
    | _ => none
  | _ => none

/-- Replace each authored one-argument binding predicate with the resolved
predicate the structural matcher understands. Duplicate or missing anchor
bindings fail closed instead of selecting a candidate subject identifier. -/
partial def bindAnchors (pattern : Pattern) (bindings : List (String × String)) :
    Except String Pattern := do
  match pattern with
  | .containsBindingPending category anchor =>
    return .containsBinding category anchor (← settledBinding bindings anchor)
  | .listContainsBindingPending anchor inner =>
    return .listContainsBinding anchor (← settledBinding bindings anchor) (← bindAnchors inner bindings)
  | .listContainsBinding anchor binding inner =>
    return .listContainsBinding anchor binding (← bindAnchors inner bindings)
  | .node category kind labels frame varDeclaration resetVar children =>
    let children ← children.mapM fun part => do
      match part with
      | .gap => return Align.Part.gap
      | .item child => return Align.Part.item (← bindAnchors child bindings)
      | .floating child => return Align.Part.floating (← bindAnchors child bindings)
    return .node category kind labels frame varDeclaration resetVar children
  | .unorderedMembers members =>
    return .unorderedMembers (← members.mapM fun (key, child) => do
      return (key, ← bindAnchors child bindings))
  | other => return other

/-- A match returns the identifier correspondence that survived alignment.
Unsupported constructs and work-budget exhaustion remain distinct from a
normal non-match. -/
partial def matchTreeUnchecked (pattern : Pattern) (subject : Subject)
    (mode : Alpha.Mode) (state : Alpha.State) : Except String (Option Alpha.State) := do
  match pattern, subject with
  | .unorderedMembers patterns, .node .other "List" ["body"] subjects => do
    let mut candidates : Std.HashMap String (Option Subject) := {}
    let mut repeated : Std.HashSet String := {}
    for (key, _) in patterns do
      candidates := candidates.insert key none
    for subject in subjects do
      let some key := subjectMethodKey subject | continue
      let some previous := candidates[key]? | continue
      if previous.isSome then
        repeated := repeated.insert key
      else candidates := candidates.insert key (some subject)
    for (key, _) in patterns do
      let some (some _) := candidates[key]? | return none
    for (key, _) in patterns do
      if repeated.contains key then
        throw s!"ambiguous repeated class method key `{key}` under ANY_METHODS"
    let mut resultState := state
    for (key, pattern) in patterns do
      let some (some candidate) := candidates[key]? | return none
      let some next ← matchTreeUnchecked pattern candidate mode resultState | return none
      resultState := next
    return some resultState
  | .unorderedMembers _, _ => return none
  | .any expected, _ => return if subject.category == expected then some state else none
  | .literal expected, .literal actual => return if expected == actual then some state else none
  | .containsString expected, _ =>
    return if subject.category == .expression && containsString subject expected then some state else none
  | .containsBindingPending _ anchor, _ =>
    throw s!"unresolved AST_CONTAINS_BINDING anchor `{anchor}`"
  | .listContainsBindingPending anchor _, _ =>
    throw s!"unresolved AST_CONTAINS_BINDING anchor `{anchor}`"
  | .containsBinding category anchor binding, _ =>
    if subject.category != category || !containsReference subject binding then return none
    return Alpha.reference state anchor binding .alpha
  | .listContainsBinding anchor binding inner, .node .other _ _ subjects =>
    if !subjects.any (containsReference · binding) then return none
    let some state := Alpha.reference state anchor binding .alpha | return none
    matchTreeUnchecked inner subject mode state
  | .stringRegex regex, .literal (.string value) =>
    return if ← Debundle.SelectorRegex.matchesCompiled regex value then some state else none
  | .identifier role name, .identifier actual value _ =>
    if role != actual then return none
    return match role with
      | .literal => if name == value then some state else none
      | .reference => Alpha.reference state name value mode
      | .binding => Alpha.binding state name value mode
  | .node category kind labels frame varDeclaration resetVar children,
    .node otherCategory otherKind otherLabels subjects =>
    if category != otherCategory || kind != otherKind || labels != otherLabels then return none
    let oldVar := state.inVar
    let state := if mode == .alpha then
      let state := match varDeclaration with
        | some inVar => { state with inVar }
        | none => state
      let state := if resetVar then { state with inVar := false } else state
      match frame with
      | some kind => Alpha.push state kind
      | none => state
    else state
    let some result ← Align.alignM (fun child target current => matchTreeUnchecked child target mode current)
        children subjects state | return none
    let result := if mode == .alpha && frame.isSome then Alpha.pop result.state else result.state
    return some { result with inVar := oldVar }
  | _, _ => return none

/-- Public matcher entry point. Check unresolved deferred guards once before
the recursive worker enters alignment, where nested failures would otherwise
be collapsed into a normal non-match. -/
def matchTree (pattern : Pattern) (subject : Subject)
    (mode : Alpha.Mode) (state : Alpha.State) : Except String (Option Alpha.State) := do
  if let some anchor := (bindingAnchors pattern)[0]? then
    throw s!"unresolved AST_CONTAINS_BINDING anchor `{anchor}`"
  matchTreeUnchecked pattern subject mode state

/-- Match a fixed contiguous top-level window, keeping free-name and lexical
correspondence across all statements in the window. -/
def matchWindow (patterns : Array Pattern) (subjects : Array Subject)
    (mode : Alpha.Mode) (initial : Alpha.State) : Except String (Option Alpha.State) := do
  if patterns.size != subjects.size then return none
  let mut state := initial
  for (pattern, subject) in patterns.zip subjects do
    let some next ← matchTree pattern subject mode state | return none
    state := next
  return some state

end Selector.Match

end
