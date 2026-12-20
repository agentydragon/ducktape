module

public import Operations.Machine.Schedule
import EsmSplit.CoreJS.Equivalence.UnitMatch

public section

namespace EsmSplit.Approaches.Operations.Schedule

open CoreJS CoreJS.LinkedBehavior

/-- Each recognizer sees the same links. Ordered checks need only the
initial state; exchanges share one cut, one script and one expansion. -/
structure Preparation {p q : Program} (pair : CheckedProbePair p q) where
  initial : Thunk (Option (PLift (pair.before.ready = pair.after.ready)))
  work : Thunk (MachineFamily.Prepared p q)
  compact : Thunk (Option ExchangeScript.Plan)
  plan : Thunk (Option (List Nat))
  changed : Thunk (Option LinkedUnit)

@[expose]
def prepare {p q : Program} (pair : CheckedProbePair p q) (rows : OrderedMachine.ScheduleRows pair) :
    Preparation pair :=
  -- Both checks compare the two linked heaps, whose closures carry their whole
  -- function bodies: compare them once.
  let initial := Thunk.mk fun _ => StateMatch.probe pair.before.ready pair.after.ready
  -- When exchanges are allowed, one scan selects the route and finds
  -- the cut. Ordered moves never force the suffix or exchange script.
  let work := Thunk.mk fun _ => MachineFamily.prepare pair rows initial.get
  -- A checked suffix contributes no positions (Prepared.window_script).
  -- Otherwise replay and diagnostics need the actual full schedules.
  let compact := Thunk.mk fun _ =>
    if work.get.suffix.get.isOk then ExchangeScript.planFor work.get.left work.get.right
    else ExchangeScript.planFor rows.before.units rows.after.units
  -- List-based fallbacks share a single expansion if one actually asks.
  let plan := Thunk.mk fun _ => compact.get.map ExchangeScript.Plan.toList
  -- A projected exchange can hide a redirected receiver. Only the dense
  -- proof compares the two actual spread operands independently.
  let changed := Thunk.mk fun _ =>
    let unmatched := unmatchedUnitIds work.get.left work.get.right
    work.get.right.find? (fun u => unmatched.contains u.id)
  ⟨initial, work, compact, plan, changed⟩

end EsmSplit.Approaches.Operations.Schedule

end
