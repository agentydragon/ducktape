module

public import Operations.Machine.Exchange
public import Operations.Schedule.Frontier
public import Operations.Scalar.Key
public import EsmSplit.SegmentOrder

@[expose] public section

namespace EsmSplit.Approaches.Operations.MachineExchange

open CoreJS

open ScheduleFrontier

def footprint (cell : Option Addr) : Effect :=
  cell.map fun a => ⟨[], [ScalarSchedule.key a]⟩

private theorem separated {a b : Option Addr} (indep : ScheduleFrontier.Independent (footprint a) (footprint b)) :
    ¬(a = b ∨ (a.isNone || b.isNone) = true) := by
  obtain ⟨x, y, hx, hy, _, apart⟩ := indep
  cases a with
  | none => cases hx
  | some a =>
    cases b with
    | none => cases hy
    | some b =>
      obtain rfl := Option.some.inj hx
      obtain rfl := Option.some.inj hy
      simp only [Option.isNone_some, Bool.or_self, Bool.false_eq_true, or_false, Option.some.injEq]
      intro eq
      subst b
      exact (apart (ScalarSchedule.key a) List.mem_cons_self).2 List.mem_cons_self

def segmentCell (u : LinkedUnit) := (write? u).map Write.cell

/-- Both order checks use the same resolved access. Consecutive rows of
a module share their scope index; its lookup is the lexical lookup even
when a scope contains shadowed names. -/
def segmentAccesses (rank : LinkedUnit → Nat) (prev : Option ScopeIndex) (us : List LinkedUnit) :
    {rows : List (Nat × Option Addr) // rows = us.map (fun u => (rank u, segmentCell u))} :=
  match us with
  | [] => ⟨[], rfl⟩
  | u :: rest =>
    let ⟨idx, vars⟩ := ScopeIndex.of u.env.vars prev
    let lookup := fun (x : Name) => idx.map[x]?
    have correct (x) : lookup x = u.env.vars.lookup x := (idx.exact x).trans (by rw [vars])
    let c := (writeWith? u lookup correct).map Write.cell
    have same : c = segmentCell u := by
      exact congrArg (Option.map Write.cell) (writeWith_eq u lookup correct)
    let tail := segmentAccesses rank (some idx) rest
    ⟨(rank u, c) :: tail.val, by simp [same, tail.property]⟩

def blocked (a b : LinkedUnit) : Prop :=
  segmentCell a = segmentCell b ∨ ((segmentCell a).isNone || (segmentCell b).isNone) = true

/-- The target agrees with a permutation of the original linked units. Barriers
and writes to a common resolved cell keep their relative order. -/
inductive Segment (us vs : List LinkedUnit) : Prop where
  | ordered (rank : LinkedUnit → Nat) (sorted : List LinkedUnit) (target : Ordered sorted vs)
      (perm : us.Perm sorted) (source : us.Pairwise (fun a b => blocked a b → rank a < rank b))
      (unique : sorted.Pairwise (fun a b => rank a < rank b))

theorem Segment.interpret {us vs} (cert : Segment us vs) {β : Type} (run : List LinkedUnit → β)
    (consEq : ∀ x {l r}, run l = run r → run (x::l) = run (x::r))
    (swap : ∀ {a b} (wa : Write a) (wb : Write b), wa.cell ≠ wb.cell → ∀ tail,
      run (a::b::tail) = run (b::a::tail))
    (targetEq : ∀ {xs ys}, Ordered xs ys → run xs = run ys) : run us = run vs := by
  obtain ⟨rank, sorted, target, perm, source, unique⟩ := cert
  refine Eq.trans (SegmentOrder.reorder rank run consEq blocked ?_ us sorted perm source unique) (targetEq target)
  intro a b free tail
  cases ha : write? a with
  | none => simp [blocked, segmentCell, ha] at free
  | some wa =>
    cases hb : write? b with
    | none => simp [blocked, segmentCell, hb] at free
    | some wb =>
      exact swap wa wb (by simpa [blocked, segmentCell, ha, hb] using free) tail

theorem Segment.machine {us vs} (cert : Segment us vs) : EqualRuns us vs := by
  intro w n
  apply cert.interpret (fun xs => (Machine.runUnits (n+2) xs : M w Unit))
  · intro x l r eq
    change Machine.runUnits (n+2) ([x] ++ l) = Machine.runUnits (n+2) ([x] ++ r)
    rw [append, append, eq]
  · intro a b wa wb ne tail
    exact commute wa wb ne [] tail n
  · exact fun h => h.runs w n

/-- Reorder original occurrences by proposed target rank, then check the
actual target's statements, captures, and scopes. Uncertified occurrences
act as barriers; two certified writes conflict on the resolved cell. -/
def segment? (us vs : List LinkedUnit) : Option (PLift (Segment us vs)) := do
  let positions := vs.zipIdx.foldl (init := ({} : Std.HashMap Nat Nat))
    fun table (v, i) => table.insert v.id i
  let rank := fun (u : LinkedUnit) => positions[u.id]?.getD 0
  let sorted := us.mergeSort fun a b => rank a ≤ rank b
  let ⟨target⟩ ← (checkOrdered sorted vs).toOption
  if unique : LocationOrder.scan rank (fun _ => true) sorted = true then
    let ⟨rows, exactRows⟩ := segmentAccesses rank none us
    if checked : scan (fun row => footprint row.2) (fun row => row.1+1) {} rows = true then
      return ⟨by
        have order := scan_order checked
        rw [exactRows, List.pairwise_map] at order
        refine .ordered rank sorted target (List.mergeSort_perm _ _).symm ?_ ?_
        · refine order.imp ?_
          intro a b free conflict
          exact Nat.lt_of_not_ge fun earlier =>
            separated (free (Nat.add_le_add_right earlier 1)) conflict
        · simpa using (LocationOrder.scan_iff_pairwise rank (fun _ => true) sorted).mp unique⟩
  none

def checkSegments? (us vs : List LinkedUnit) : Option (PLift (EqualRuns us vs)) :=
  (segment? us vs).map fun ⟨cert⟩ => ⟨cert.machine⟩

end EsmSplit.Approaches.Operations.MachineExchange
end
