import Selector.Align
import Selector.Alpha
import SelectorRegex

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
  deriving Repr, BEq, Inhabited

inductive IdentifierRole where
  | reference | binding | literal
  deriving Repr, BEq, Inhabited

/-- Literal values are distinct from property names and other node labels.
Numbers retain the matching representation chosen by the source adapter. -/
inductive Literal where
  | string (value : String)
  | number (value : String)
  | bigint (value : String)
  | bool (value : Bool)
  | null
  | regex (pattern flags : String)
  deriving Repr, BEq, Inhabited

inductive Subject where
  | literal (value : Literal)
  | identifier (role : IdentifierRole) (name : String)
  | node (category : Category) (kind : String) (labels : List String) (children : Array Subject)
  deriving Inhabited

def Subject.category : Subject → Category
  | .literal _ => .expression
  | .identifier .binding _ => .pattern
  | .identifier _ _ => .expression
  | .node category .. => category

inductive Pattern where
  | any (category : Category)
  | literal (value : Literal)
  /-- An expression subtree containing this decoded string literal. -/
  | containsString (value : String)
  /-- A compiled `STR_LITERAL_MATCHING_RE` predicate. -/
  | stringRegex (pattern : Debundle.SelectorRegex.Compiled)
  | identifier (role : IdentifierRole) (name : String)
  /-- A node may open a lexical frame or set the var-declaration state while
  its children are matched. `resetVar` applies to nested function/class nodes. -/
  | node (category : Category) (kind : String) (labels : List String)
      (frame : Option Alpha.FrameKind) (varDeclaration : Option Bool) (resetVar : Bool)
      (children : Array (Align.Part Pattern))
  deriving Inhabited

private partial def containsString (subject : Subject) (expected : String) : Bool :=
  match subject with
  | .literal (.string value) => value == expected
  | .node _ _ _ children => children.any (containsString · expected)
  | _ => false

/-- A match returns the identifier correspondence that survived alignment.
Unsupported constructs and work-budget exhaustion remain distinct from a
normal non-match. -/
partial def matchTree (pattern : Pattern) (subject : Subject)
    (mode : Alpha.Mode) (state : Alpha.State) : Except String (Option Alpha.State) := do
  match pattern, subject with
  | .any expected, _ => return if subject.category == expected then some state else none
  | .literal expected, .literal actual => return if expected == actual then some state else none
  | .containsString expected, _ =>
    return if subject.category == .expression && containsString subject expected then some state else none
  | .stringRegex regex, .literal (.string value) =>
    return if ← Debundle.SelectorRegex.matchesCompiled regex value then some state else none
  | .identifier role name, .identifier actual value =>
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
    let some result ← Align.alignM (fun child target current => matchTree child target mode current)
        children subjects state | return none
    let result := if mode == .alpha && frame.isSome then Alpha.pop result.state else result.state
    return some { result with inVar := oldVar }
  | _, _ => return none

end Selector.Match
