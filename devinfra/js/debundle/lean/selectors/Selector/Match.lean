import Selector.Align
import Selector.Alpha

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

inductive Subject where
  | identifier (role : IdentifierRole) (name : String)
  | node (category : Category) (kind : String) (labels : List String) (children : Array Subject)
  deriving Inhabited

def Subject.category : Subject → Category
  | .identifier .binding _ => .pattern
  | .identifier _ _ => .expression
  | .node category .. => category

inductive Pattern where
  | any (category : Category)
  | identifier (role : IdentifierRole) (name : String)
  /-- A node may open a lexical frame or set the var-declaration state while
  its children are matched. `resetVar` applies to nested function/class nodes. -/
  | node (category : Category) (kind : String) (labels : List String)
      (frame : Option Alpha.FrameKind) (varDeclaration : Option Bool) (resetVar : Bool)
      (children : Array (Align.Part Pattern))
  deriving Inhabited

/-- A match returns the identifier correspondence that survived alignment. -/
partial def matchTree (pattern : Pattern) (subject : Subject)
    (mode : Alpha.Mode) (state : Alpha.State) : Option Alpha.State := do
  match pattern, subject with
  | .any expected, _ => if subject.category == expected then some state else none
  | .identifier role name, .identifier actual value =>
    if role != actual then none else
    match role with
    | .literal => if name == value then some state else none
    | .reference => Alpha.reference state name value mode
    | .binding => Alpha.binding state name value mode
  | .node category kind labels frame varDeclaration resetVar children,
    .node otherCategory otherKind otherLabels subjects =>
    if category != otherCategory || kind != otherKind || labels != otherLabels then none else do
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
      let result ← Align.align (fun child target current => matchTree child target mode current) children subjects state
      let result := if mode == .alpha && frame.isSome then Alpha.pop result.state else result.state
      some { result with inVar := oldVar }
  | _, _ => none

end Selector.Match
