module

public import Checker.Footprint.Edit
public import CoreJS.Modules.ProgramLink
import CoreJS.Machine.Basic
import CoreJS.Modules.LinkWorld

public section

/-! Why two orders may differ.

A refusal names the statements that would change places, the statement they
cannot pass, and what one program would hold there and the other would not.
It is a candidate counterexample: the programs may still be equal, but the
checker cannot rule this difference out. -/

namespace Debundle.Checker.Relational

open CoreJS Footprint

inductive Why where
  /-- The orders reach different statements that neither can follow. -/
  | order
  /-- The orders leave different content here. -/
  | memory (point : Point)
  /-- The result depends on this content, which is no longer known. -/
  | lost (point : Point)
  /-- Only one order throws, or they throw differently. -/
  | throws
  /-- The programs do not run the same statements in the same scopes. -/
  | scope (reason : String)
  /-- The entry exports other names or other cells. -/
  | exports (mismatch : String)
  /-- The checker's own work bound ran out. -/
  | work

def Why.label : Why → String
  | .order => "order"
  | .memory _ => "memory"
  | .lost _ => "lost"
  | .throws => "throws"
  | .scope _ => "scope"
  | .exports _ => "exports"
  | .work => "work"

/-- What stops the checker at a statement. -/
inductive Obstacle where
  /-- The model has no answer here, such as for an external call. -/
  | unknown (reason : UnknownReason) (hostPromises : Bool)
  /-- The model runs it, but its effect summary is missing or relies on
  content that is no longer known. -/
  | unsummarized

structure Stop where
  id : Nat
  obstacle : Obstacle

structure Refusal where
  why : Why
  /-- The next statement of each order. Absent at the end and after a throw. -/
  left : Option Stop := none
  right : Option Stop := none
  /-- Statements that only one order has run since the last synchronization point. -/
  onlyLeft : List Nat := []
  onlyRight : List Nat := []
  /-- The binding at the point where the orders differ. -/
  name : Option Name := none
  /-- Two statements that change places although one writes what the other uses.
  The original order runs the first of them first. -/
  swapped : Option (Nat × Nat) := none

/-- Run the statement once in the model to see where it stops. This only
serves the explanation. -/
def stopAt (w : World) (hostPromises : Bool) (s : State World.probe) (u : LinkedUnit) : Stop :=
  let state := LinkedBehavior.linkState w s.display s
  ⟨u.id, match Machine.execStmt 1000 u.env u.stmt { state with region := u.id+1 } with
    | .unknown why _ => .unknown why hostPromises
    | _ => .unsummarized⟩

private def Point.region? : Point → Option Nat
  | .binding a | .slot a | .object a => some a.region
  | .bindingCount r | .objectCount r => some r
  | .answer .. => none

/-- Every statement the refusal names. -/
def Refusal.units (r : Refusal) : List Nat :=
  (r.left.toList.map (·.id) ++ r.right.toList.map (·.id) ++ r.onlyLeft ++ r.onlyRight ++
    r.swapped.toList.flatMap fun (a, b) => [a, b]).eraseDups

def nameOf? (p : Point) (us : List LinkedUnit) : Option Name :=
  match p with
  | .binding a | .slot a => us.findSome? fun u => (u.env.vars.find? (·.2 == a)).map (·.1)
  | _ => none

/-- The refusal in words. `show_` gives a statement's text and position. -/
def Refusal.explain (r : Refusal) (show_ : Nat → String) : String :=
  let these (ids : List Nat) :=
    let named := ", ".intercalate ((ids.take 5).map show_)
    if ids.length ≤ 5 then named else s!"{named} and {ids.length - 5} more"
  let place (p : Point) := match r.name, Point.region? p with
    | some x, _ => s!"`{x}`"
    | none, some (n+1) => s!"what {show_ n} creates"
    | _, _ => "a built-in object"
  let because (s : Stop) := match s.obstacle with
    | .unknown reason promised =>
      let mode := if promised then "with available host promises" else "without host promises"
      s!"Probing {show_ s.id} {mode} stopped: {reason}."
    | .unsummarized => s!"The checker cannot summarize the effect of {show_ s.id}."
  let reached := match r.left, r.right with
    | some s, some t => if s.id = t.id then because s else s!"{because s} {because t}"
    | some s, none | none, some s => because s
    | none, none => ""
  let moved := r.onlyLeft ++ r.onlyRight
  let early := match r.swapped with
    | some (a, b) => s!"runs {show_ b} before {show_ a}, which "
    | none => ""
  String.trimAsciiEnd (match r.why with
  | .memory p =>
    match r.left, r.right with
    | some s, some t =>
      if s.id = t.id && moved.isEmpty then
        s!"The new order {early}gives {place p} a different content before {show_ s.id}. {reached}"
      else if s.id = t.id then
        s!"Cannot prove that {these moved} may move past {show_ s.id}. {reached} When it runs, {place p} differs between the \
          two programs. If it throws or looks there, the programs behave differently."
      else s!"Cannot prove that {show_ s.id} and {show_ t.id} may change places. {reached} One program would run the first \
        before the second, and {place p} would already differ."
    | _, _ =>
      s!"The new order {early}gives {place p} a different content. {reached}"
  | .order =>
    match r.left, r.right with
    | some s, some t => s!"Cannot prove that {show_ s.id} and {show_ t.id} may change places. {reached} Whatever they do \
        outside the program would happen in a different order."
    | _, _ => s!"One order ends before the other. {reached}"
  | .lost p => s!"The comparison depends on {place p}, which an earlier unknown statement may have changed. {reached}"
  | .throws => s!"The two orders do not throw the same error at the same point. {reached}"
  | .scope reason => s!"The programs are not two orders of the same statements: {reason}."
  | .exports mismatch => mismatch
  | .work => s!"The checker's own limit on work ran out. {reached}") |>.toString

end Debundle.Checker.Relational
end
