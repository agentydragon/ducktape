module

public import Checker.Machine.PropertyFrontier
public import Checker.Machine.RegionFrontier
public import Checker.Schedule.Prepare

public section

namespace Debundle.Checker.MachineExchange
open CoreJS ScheduleFrontier MachineLiveBindings

/-- Source slots address the analyzed actions, including every barrier.
The terminal comparison checks actual target scopes and captures. -/
private def table (xs : List Action) (n : Nat) (size : n = xs.length) :
    {row : Nat → Action // (List.range n).map row = xs} :=
  let a := xs.toArray
  let row := fun i : Nat => a[i]?.getD ⟨(0,.expr .undef,⟨[],.undef,none⟩),none⟩
  ⟨row, by
    subst n
    apply List.ext_getElem
    · simp
    · intro j h hj
      simp [row, a, List.getElem?_eq_getElem hj]⟩

structure Segment (us vs : List LinkedUnit) (f : Facts) : Prop where
  run : ∀ {w} (s : State w), f.Holds s → ∀ n, Machine.runUnits (n+2) us s = Machine.runUnits (n+2) vs s

theorem Segment.machine {us vs} (cert : Segment us vs Facts.empty) : EqualRuns us vs :=
  fun _ n => funext fun s => cert.run s (Facts.begin s) n

private def certify? {us vs : List LinkedUnit} {P : ∀ {w}, State w → Prop}
    {enabled : ∀ {w}, Action → State w → Prop}
    (law : ∀ {w}, ExchangeLaw (enabled (w := w))) (inventory : Schedule.Inventory)
    (actions : List Action) (units : execute actions = us)
    (ready : ∀ {w} (s : State w), P s → ReadyFor enabled actions s) :
    Except ScheduleIndex.Failure (PLift (∀ {w} (s : State w), P s → ∀ n, Machine.runUnits (n+2) us s =
      Machine.runUnits (n+2) vs s)) := do
  let ⟨x,ok⟩ := inventory
  let .isTrue len := (inferInstance : Decidable (x.sourceKeys.size = actions.length)) | throw (.other "invalid action count")
  let ⟨row,src⟩ := table actions x.sourceKeys.size len
  let effect := fun i => (row i).effect
  let ⟨scan⟩ ← x.scanChecked ok effect "dependent actions"
  let ⟨ordered⟩ ← (checkOrdered (execute (x.target.map row)) vs).mapError .other
  return ⟨by
    intro w s h n
    have start := ready s h
    change x.source.map row = _ at src
    rw [← src] at start
    have eq := transfer law ok row scan start (n+2)
    rw [src,units,ordered.runs w n] at eq
    exact eq⟩

def segment? (us vs : List LinkedUnit) (f := Facts.empty)
    (inventory : Option Schedule.Inventory := Schedule.inventory? us vs)
    (path : Analysis f us := analyze f none us) :
    Except ScheduleIndex.Failure (PLift (Segment us vs f)) := do
  let some slots := inventory | throw (.other "missing schedule index")
  let ⟨ok⟩ ← certify? (vs := vs) (enabled := @Action.Enabled) (P := fun s => f.Holds s)
    bindingSwap slots path.actions path.units path.ready
  return ⟨⟨ok⟩⟩

/-- Choose a common resource granularity before scanning ranks. A scalar
interval keeps precise binding keys. To mix allocations with declarations,
lift each access to the containing region: even an aliased cell then
conflicts with a write anywhere in that region. A row without a suitable
frame stays a barrier in the binding scan. -/
def interval? (us vs : List LinkedUnit) (f : Facts) (size : Nat) (slots : Schedule.Inventory)
    (path : Analysis f us) :
    Except ScheduleIndex.Failure (PLift (∀ {w} (s : State w), f.Holds s → s.heap.size = size →
      ∀ n, Machine.runUnits (n+2) us s = Machine.runUnits (n+2) vs s)) := do
  if path.actions.any (·.effect.isNone) then
    if let some block := MachineRegionExchange.collect f size {} us path.rows then
      let ⟨mixed⟩ ← certify? (vs := vs) (enabled := @MachineRegionExchange.Enabled)
        (P := fun s => f.Holds s ∧ s.heap.size = size)
        MachineRegionExchange.exchange slots block.actions block.units
        (fun s h => block.ready s h.1 h.2 (MachineRegionExchange.knownEntry h.1))
      return ⟨fun s h eq => mixed s ⟨h,eq⟩⟩
  let ⟨cert⟩ ← segment? us vs f (some slots) path
  return ⟨fun s h _ n => cert.run s h n⟩

/-- Once the common prefix supplies an ordinary reached store, the
same rank check can use concrete field identities across aliases. -/
def propertyInterval? (us vs : List LinkedUnit) (s : State World.probe) (slots : Schedule.Inventory) :
    Except ScheduleIndex.Failure (PLift (∀ w d n,
      Machine.runUnits (n+2) us (LinkedBehavior.linkState w d s) =
      Machine.runUnits (n+2) vs (LinkedBehavior.linkState w d s))) := do
  let some block := MachineProperty.collect s us | throw (.other "missing property frame")
  let ⟨cert⟩ ← certify? (vs := vs) (enabled := @MachineProperty.Enabled)
    (P := fun {w} t => ∃ d, t = LinkedBehavior.linkState w d s)
    MachineProperty.exchange slots block.actions block.units (by
      rintro w _ ⟨d,rfl⟩
      exact block.ready w d)
  return ⟨fun w d => cert _ ⟨d,rfl⟩⟩

def checkSegments? (us vs : List LinkedUnit) : Option (PLift (EqualRuns us vs)) :=
  (segment? us vs).toOption.map fun ⟨cert⟩ => ⟨cert.machine⟩

end Debundle.Checker.MachineExchange
end
