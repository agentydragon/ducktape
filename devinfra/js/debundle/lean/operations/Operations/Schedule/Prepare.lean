module

public import Operations.Machine.Schedule
public import Operations.Schedule.Index
import EsmSplit.CoreJS.Equivalence.UnitMatch

public section

namespace EsmSplit.Approaches.Operations.Schedule

open CoreJS CoreJS.LinkedBehavior

open ScheduleFrontier

abbrev Inventory := {x : ScheduleIndex // x.check = true}

/-- Index occurrences, not cells: two writes to one cell are distinct. -/
def inventory? (us vs : List LinkedUnit) : Option Inventory := do
  let x := ScheduleIndex.ofKeys (us.map LinkedUnit.id) (vs.map LinkedUnit.id)
  let ⟨ok⟩ ← x.checkKeys.toOption
  return ⟨x,ok⟩

/-- Recognize an adjacent transposition without generating its swap word. -/
def Inventory.single? (index : Inventory) : Option Nat := do
  let slots := index.val.forward
  let mut pair := none
  for i in [:slots.size] do
    let j ← slots[i]?
    if j == i then continue
    if j == i+1 && pair.isNone then pair := some i
    else guard (j+1 == i && pair == some j)
  pair

/-- Visit target slots from the end. The width of an insertion is exactly
the number of later target rows to its left in the source. A Fenwick
tree over source slots counts them without shifting a remaining list.
Each query or update visits at most one node per bit. This proposes
positions only: every consumer must still check the linked rows. -/
def Inventory.plan (index : Inventory) (base : Nat := 0) : ExchangeScript.Plan := Id.run do
  let n := index.val.inverse.size
  let bits := n.log2 + 1
  let mut counts := Array.replicate (n+1) 0
  let mut out := ExchangeScript.Plan.ofList []
  for k in [:n] do
    let j := n - 1 - k
    let slot := index.val.inverse[j]!
    let mut width := 0
    let mut i := slot
    for _ in [:bits] do
      if i == 0 then break
      width := width + counts[i]!
      i := i &&& (i-1)
    out := .prepend (base+j) width out
    i := slot+1
    for _ in [:bits] do
      if i > n then break
      counts := counts.modify i (·+1)
      i := i + (i - (i &&& (i-1)))
  return out

def plan? (us vs : List LinkedUnit) : Option ExchangeScript.Plan := do
  return (← inventory? us vs).plan

/-- Both proofs use the same links. Ordered checks need only the
initial state; changed schedules share a checked index. Scripts are lazy. -/
structure Preparation {p q : Program} (pair : CheckedProbePair p q) where
  initial : Thunk (Option (PLift (pair.before.ready = pair.after.ready)))
  work : Thunk (MachineFamily.Prepared p q)
  inventory : Thunk (Option Inventory)
  compact : Thunk (Option ExchangeScript.Plan)
  plan : Thunk (Option (List Nat))
  changed : Thunk (Option LinkedUnit)

@[expose]
def prepare {p q : Program} (pair : CheckedProbePair p q) (rows : OrderedMachine.ScheduleRows pair) :
    Preparation pair :=
  -- Both checks compare the two linked heaps, whose closures carry their whole
  -- function bodies: compare them once.
  let initial := Thunk.mk fun _ => StateMatch.probe pair.before.ready pair.after.ready
  -- When exchanges are allowed, one scan finds
  -- the cut. Ordered moves never force the suffix or exchange script.
  let work := Thunk.mk fun _ => MachineFamily.prepare pair rows initial.get
  let inventory := Thunk.mk fun _ =>
    if work.get.suffix.get.isOk then inventory? work.get.left work.get.right
    else inventory? rows.before.units rows.after.units
  -- A checked suffix contributes no positions (Prepared.window_script).
  -- Otherwise replay and diagnostics need the actual full schedules.
  let compact := Thunk.mk fun _ => inventory.get.map fun slots => slots.plan
  -- Delay position expansion until a caller needs the actual exchanges.
  let plan := Thunk.mk fun _ => compact.get.map ExchangeScript.Plan.toList
  -- A projected exchange can hide a redirected receiver. Only the dense
  -- proof compares the two actual spread operands independently.
  let changed := Thunk.mk fun _ =>
    let unmatched := unmatchedUnitIds work.get.left work.get.right
    work.get.right.find? (fun u => unmatched.contains u.id)
  ⟨initial, work, inventory, compact, plan, changed⟩

end EsmSplit.Approaches.Operations.Schedule

end
