module

public import Operations.RotationObservation

public section

namespace EsmSplit.Approaches.Operations.HostRotation

open CoreJS CoreJS.LinkedBehavior

variable {w : World} {ps : List HostPromise} {s : State World.probe}

theorem SameAt.append {n : Nat} {a b : List LinkedUnit} {start : State w}
    (h : SameAt (Machine.runUnits n a start) (Machine.runUnits n b start)) (tail : List LinkedUnit) :
    SameAt (Machine.runUnits n (a ++ tail) start) (Machine.runUnits n (b ++ tail) start) := by
  rw [MachineExchange.append, MachineExchange.append]
  exact h.bind _

private theorem safeUnits {us : List PreparedUnit} {r : Nat} (ok : us.all (unitEnvOk r))
    (scope : ∀ u ∈ us, MachineScope.supported u.unit.stmt) :
    (us.map PreparedUnit.unit).all (MachinePrivateReset.safe r) := by
  apply List.all_eq_true.mpr
  intro u hu
  have ⟨other,env⟩ := isolatedUnits_of_check ok u hu
  obtain ⟨v,hv,rfl⟩ := List.mem_map.mp hu
  simp only [MachinePrivateReset.safe, Bool.and_eq_true, bne_iff_ne, List.all_eq_true]
  exact ⟨⟨other, fun node mem => (outsideRegion_iff _ _).mpr (env node mem)⟩, scope v hv⟩

private theorem linkedAccess {r : Nat} (h : Access [] (Outside r) s) (d : Display) :
    Access [] (Outside r) (linkState w d s) := by
  apply h.transport (t := linkState w d s) h.handed
  intro src dst _ edge
  cases edge with
  | obj ho hn => exact .obj (by simpa [linkState, State.objAt] using ho) hn
  | cell hc hn => exact .cell (by simpa [linkState, State.cellAt] using hc) hn

/-- Advance a declaration over its peers. Verify even the shared prefix:
any earlier statement might have let a peer observe the binding. -/
theorem advance {row : LinkedUnit} (h : MachineCollection.Declaration ps s row)
    (root : s.region = 0) (outside : Access [] (Outside (row.id+1)) s)
    (pre peers : List PreparedUnit)
    (checks : (pre ++ peers).all (unitEnvOk (row.id+1)))
    (scope : ∀ u ∈ pre ++ peers, MachineScope.supported u.unit.stmt)
    (tail : List LinkedUnit) (hw : HostPromise.Worlds ps w) (d : Display) (n : Nat)
    (enough : h.ticks ≤ n+2) :
    let a := pre.map PreparedUnit.unit
    let b := peers.map PreparedUnit.unit
    SameAt (Machine.runUnits (n+2) (a ++ b ++ row :: tail) (linkState w d s))
      (Machine.runUnits (n+2) ((a ++ row :: b) ++ tail) (linkState w d s)) := by
  intro a b
  have all := safeUnits checks scope
  rw [List.map_append] at all
  have first := h.step w hw d (n+2) enough
  have loc := h.localStep w hw (n+2)
  have roots : CheckpointRoots (Outside (row.id+1)) (linkState w d s) := by
    constructor <;> simp [linkState]
  have late := window (n := n) (first := row) (a ++ b) loc first (linkedAccess outside d) roots root all
  have early := window (n := n) (first := row) a loc first (linkedAccess outside d) roots root
    (by simp only [List.all_append, Bool.and_eq_true] at all; exact all.1)
  have moved := (insertion a b late early).append tail
  rw [List.append_assoc (a ++ b),List.singleton_append] at moved
  exact moved

variable {p q : Program}

private abbrev units (us : List PreparedUnit) := us.map PreparedUnit.unit

private structure Result (ps : List HostPromise) (s : State World.probe) (start : List LinkedUnit) where
  final : List LinkedUnit
  ticks : Nat
  runs : ∀ w, HostPromise.Worlds ps w → ∀ d n, ticks ≤ n+2 →
    SameAt (Machine.runUnits (n+2) start (linkState w d s))
      (Machine.runUnits (n+2) final (linkState w d s))

/-- Pick each requested row out of the unplaced suffix. The prefix is
retained in both runs, even when a statement there might stop. -/
private def gather (work : MachineFamily.Prepared p q) (ps : List HostPromise)
    (s : State World.probe) (root : s.region = 0) (incoming : Thunk (Option (IncomingRegions s)))
    (pre rows : List PreparedUnit)
    (scope : ∀ u ∈ pre ++ rows, MachineScope.supported u.unit.stmt) :
    List Nat → Option (Result ps s (units (pre ++ rows)))
  | [] => some ⟨_,0,fun _ _ _ _ _ => .refl _⟩
  | id :: ids => do
    let move ← PreparedUnit.selectPivot? rows id ids.head?
    let next := pre ++ [move.pivot]
    let rest := move.crossed ++ move.suffix
    have safe : ∀ u ∈ next ++ rest, MachineScope.supported u.unit.stmt := by
      intro u mem
      apply scope
      rw [move.split]
      simp only [next,rest,List.mem_append,List.mem_cons,List.not_mem_nil,or_false] at mem ⊢
      rcases mem with (h|h)|(h|h)
      · exact .inl h
      · exact .inr (.inr (.inl h))
      · exact .inr (.inl h)
      · exact .inr (.inr (.inr h))
    let result ← gather work ps s root incoming next rest safe ids
    if fixed : move.crossed = [] then
      return ⟨result.final,result.ticks,by
        have same : pre ++ rows = next ++ rest := by simp [move.split,next,rest,fixed]
        rw [same]
        exact result.runs⟩
    let h ← declaration? work ps s move.pivot.unit
    let ⟨outside⟩ ← outsideAccess? s incoming (move.pivot.unit.id+1)
    let .isTrue ok := (inferInstance : Decidable ((pre ++ move.crossed).all
      (unitEnvOk (move.pivot.unit.id+1)) = true)) | none
    return ⟨result.final,max h.ticks result.ticks,by
      intro w hw d n enough
      have allowed : ∀ u ∈ pre ++ move.crossed, MachineScope.supported u.unit.stmt := by
        intro u mem
        apply scope
        rw [move.split,← List.append_assoc]
        exact List.mem_append_left _ mem
      have one := advance h root outside pre move.crossed ok allowed (units move.suffix) hw d n (by omega)
      have more := result.runs w hw d n (by omega)
      rw [move.split]
      simp only [next,rest,units,List.map_append,List.map_cons,List.append_assoc,
        List.cons_append,List.nil_append] at more one ⊢
      exact one.trans more⟩

def batch? (work : MachineFamily.Prepared p q) (ps : List HostPromise)
    (incoming : Thunk (Option (IncomingRegions work.pair.before.ready))) :
    Option (PLift (Machine.Suspending.Equivalent .upToStop (HostPromise.Worlds ps) p q)) := do
  let rows := PreparedUnit.ofUnits work.left
  let .isTrue scope := (inferInstance : Decidable (rows.all fun u =>
    MachineScope.supported u.unit.stmt)) | none
  let ⟨sched⟩ ← work.suffix.get.toOption
  let result ← gather work ps work.pair.before.ready sched.root incoming [] rows
    (List.all_eq_true.mp scope) (work.right.map (·.id))
  let ⟨ordered⟩ ← (MachineExchange.checkOrdered result.final work.right).toOption
  return ⟨by
    apply equivalentAt (k := result.ticks)
    intro w hw d n enough
    apply scheduleSame sched
    have same := result.runs w hw d n (by omega)
    simp only [List.nil_append, units, rows, PreparedUnit.ofUnits_units, ordered.runs w n] at same
    rw [← work.left_active,← work.right_active]
    exact same⟩

end EsmSplit.Approaches.Operations.HostRotation
