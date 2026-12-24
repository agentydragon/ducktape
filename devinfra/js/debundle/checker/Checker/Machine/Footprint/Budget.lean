module

public import Checker.Machine.Declaration
public import Checker.Machine.Footprint.Summary
public import Checker.PromiseDomain
import Checker.Machine.Footprint.Known

public section

/-! An exact budget for one statement, read off its summary.

A budget starts from the linked form of one known state. That form agrees with
the known state at every point, so only the host's answers remain to be shown.
Its host has not run yet: `linkState` puts every world in its first state, and
a budget ends in such a state again. A chain of budgets therefore uses a
promise only before anything could have reached the host. -/

namespace Debundle.Checker.Footprint

open CoreJS CoreJS.LinkedBehavior

variable {s : State World.probe} {u : LinkedUnit}

/-- A statement that completes normally has the summary's threshold and ends in
the state its edits give, in each world whose first state gives the answers. -/
def Summary.budget (x : Summary s u) (normal : x.exit = .ok .normal) :
    MachineDeclaration.BudgetFor (fun w => ∀ d, Answered x.needs (linkState w d s)) s u :=
  ⟨x.threshold, { runAll x.edits s with region := 0 }, by
    intro fuel w host d
    have alike : Alike x.needs s (linkState w d s) := fun p _ => view_link w d s p
    have run := (x.runs w Val.host _ alike.agree).2 (host d) fuel
    rw [normal, fillAll_same, runAll_link] at run
    exact run⟩

/-- The budget of any statement the interpreter follows to a normal end. The
flag says whether it needed a promised answer. A throw, a read of an
uninitialized binding, a getter or setter, a spread and any other use of the
host give no budget. -/
def budget? (ps : List HostPromise) (s : State World.probe) (u : LinkedUnit) :
    Option ((used : Bool) × MachineDeclaration.BudgetFor (Domain ps used) s u) := do
  let x ← summary? (promised? ps) s u
  match normal : x.exit with
  | .ok .normal =>
    let b := x.budget normal
    if known : (x.needs.all fun | .answer ref value => promised? ps ref == some value | _ => true) = true then
      return ⟨x.needs.any (·.asks), b.threshold, b.next, fun fuel w hw => b.run fuel w fun d ref value mem =>
        promised?_stable (by simpa using List.all_eq_true.mp known _ mem)
          (hw (List.any_eq_true.mpr ⟨_, mem, rfl⟩)) _⟩
    else none
  | _ => none

/-- The budget of a statement that asks the host nothing. -/
def hostlessBudget? (s : State World.probe) (u : LinkedUnit) : Option (MachineDeclaration.Budget s u) := do
  let ⟨_, b⟩ ← budget? [] s u
  return ⟨b.threshold, b.next, fun fuel w _ => b.run fuel w fun _ => noPromises w trivial⟩

end Debundle.Checker.Footprint
end
