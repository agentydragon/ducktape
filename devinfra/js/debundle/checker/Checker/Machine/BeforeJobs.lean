module

public import Checker.Machine.Family
public import Checker.Ordered.Placement

@[expose] public section

namespace Debundle.Checker

open CoreJS CoreJS.LinkedBehavior OrderedMachine

variable {p q : Program}

/-- Identity gives every machine bound, but the entry's exports must
still resolve before the layout can supply a family certificate. -/
def MachineFamily.initialFor? (ps : List HostPromise) (pair : CheckedProbePair p q) (same : p = q) :
    Option (PLift (MachineFamily.CheckedFor (HostPromise.Worlds ps) p q)) :=
  if h : exportsMatchFrom pair.before pair.after = true then
    some ⟨pair.sameExports h, fun w _ d fuel => congrArg (beforeJobs w d fuel) same⟩
  else none

/-- The saved machine evidence covers emptiness at zero. At one tick
compare the full schedules before dropping any inert declaration. -/
def MachineFamily.orderedFromWitness? (ps : List HostPromise) (pair : CheckedProbePair p q)
    (saved : OrderedPlacement p q) (present : saved.machine.isSome = true) :
    Option (PLift (MachineFamily.CheckedFor (HostPromise.Worlds ps) p q)) :=
  if start : linkedStart pair = true then
    some ⟨saved.links.sameExports, fun w _ d fuel =>
      (saved.machine.get present).down.beforeLinked pair fuel (fun _ => start) w d⟩
  else none

theorem MachineFamily.orderedFromWitness?_iff (ps : List HostPromise) (pair : CheckedProbePair p q)
    (saved : OrderedPlacement p q) (present : saved.machine.isSome = true) :
    (orderedFromWitness? ps pair saved present).isSome = true ↔ linkedStart pair = true := by
  cases h : linkedStart pair <;> simp [orderedFromWitness?, h]

def MachineFamily.orderedFor? (ps : List HostPromise) (pair : CheckedProbePair p q)
    (saved : OrderedPlacement p q) :
    Option (PLift (MachineFamily.CheckedFor (HostPromise.Worlds ps) p q)) :=
  if present : saved.machine.isSome = true then orderedFromWitness? ps pair saved present
  else none

theorem MachineFamily.orderedFor?_iff (ps : List HostPromise) (pair : CheckedProbePair p q)
    (saved : OrderedPlacement p q) :
    (orderedFor? ps pair saved).isSome = true ↔
      saved.machine.isSome = true ∧ linkedStart pair = true := by
  by_cases present : saved.machine.isSome = true <;>
    simp [orderedFor?, present, orderedFromWitness?_iff]

end Debundle.Checker

end
