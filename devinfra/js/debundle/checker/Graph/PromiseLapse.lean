module

public import Checker.Graph.Transition
import Checker.Footprint.Known

public section

/-! Where the comparison stops using the host promises.

A promise describes how startup begins. The checker drops every promise at the
first statement it cannot follow, because that statement could have replaced a
built-in. The caller hears about it. This only serves the explanation: no proof
depends on it. -/

namespace Debundle.Checker

open CoreJS CoreJS.LinkedBehavior Footprint

/-- The text of a global, a variable or a member of either. -/
private def path? : Expr → Option String
  | .host name => some (toString name)
  | .prim (.globalRef name) _ => some name
  | .var x => some x
  | .get base (.str key) => do return s!"{← path? base}.{← key.toString?}"
  | _ => none

/-- The property that a statement visibly replaces. -/
private def patched? : Stmt → Option String
  | .expr (.assign (.member base key) _) => path? (.get base key)
  | .expr (.callMethod owner (.str method) (base :: key :: _)) => do
    guard ((path? owner matches some "Object" | some "Reflect") && method.toString? == some "defineProperty")
    path? (.get base key)
  | _ => none

/-- The first statement without a summary, if others follow it. Both orders of
an accepted split reach the same one. -/
private def lapse? (ps : List HostPromise) : Probe → List LinkedUnit → Option LinkedUnit
  | _, [] | _, [_] => none
  | s, u :: us =>
    match summary? (promisedAnswers ps) s u with
    | none => some u
    | some y => if y.throws then none else lapse? ps ((s.runAll y.edits).enter 0) us

structure PromiseLapse where
  unit : GraphUnitId
  reason : String

def LinkedGraph.promiseLapse? (state : LinkedGraph) : Option PromiseLapse := do
  guard !state.promises.isEmpty
  let units := (unitsOf state.originalLink.linked).filter fun u => !u.stmt.inert
  let u ← lapse? state.promises (.of state.originalLink.ready) units
  let statement := state.describeUnit u.id
  let cause := match patched? u.stmt with
    | some property => s!"{statement} replaces `{property}`, and the checker cannot follow that yet."
    | none => s!"The checker cannot follow {statement}, which might change a built-in."
  return ⟨.ofNat u.id, s!"{cause} It uses no host promise from there on."⟩

end Debundle.Checker

end
