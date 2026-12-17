module

public import Operations.MachineExchange
public import EsmSplit.SegmentOrder

@[expose] public section

namespace EsmSplit.Approaches.Operations.MachineExchange

open CoreJS

private theorem pairwiseEither {α : Type} {R S T : α → α → Prop} {xs : List α}
    (left : xs.Pairwise (fun a b => R a b → T a b)) (right : xs.Pairwise (fun a b => S a b → T a b)) :
    xs.Pairwise (fun a b => R a b ∨ S a b → T a b) := by
  induction xs with
  | nil => exact .nil
  | cons a tail ih =>
    obtain ⟨l, ls⟩ := List.pairwise_cons.mp left
    obtain ⟨r, rs⟩ := List.pairwise_cons.mp right
    exact .cons (fun b mem h => h.elim (l b mem) (r b mem)) (ih ls rs)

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

/-- Reorder original occurrences by proposed target rank, then check the
actual target's statements, captures, and scopes. Uncertified occurrences
act as barriers; two certified writes conflict on the resolved cell. -/
def checkSegments? (us vs : List LinkedUnit) : Option (PLift (EqualRuns us vs)) := do
  let positions := vs.zipIdx.foldl (init := ({} : Std.HashMap Nat Nat))
    fun table (v, i) => table.insert v.id i
  let rank := fun (u : LinkedUnit) => positions[u.id]?.getD 0
  let blocked := fun (a b : LinkedUnit) => segmentCell a = segmentCell b ∨ ((segmentCell a).isNone || (segmentCell b).isNone) = true
  let sorted := us.mergeSort fun a b => rank a ≤ rank b
  let ⟨target⟩ ← (checkOrdered sorted vs).toOption
  if unique : LocationOrder.scan rank (fun _ => true) sorted = true then
    let ⟨rows, exactRows⟩ := segmentAccesses rank none us
    if barriers : LocationOrder.scan Prod.fst (fun row => row.2.isNone) rows = true then
      if keys : SegmentOrder.inOrder Prod.snd Prod.fst {} rows = true then
        return ⟨by
          intro w n
          refine Eq.trans ?_ (target.runs w n)
          have sameCell := (SegmentOrder.inOrder_sound Prod.snd Prod.fst keys).2
          have walls := (LocationOrder.scan_iff_pairwise Prod.fst _ rows).mp barriers
          rw [exactRows, List.pairwise_map] at sameCell walls
          refine SegmentOrder.reorder rank (fun xs => (Machine.runUnits (n+2) xs : M w Unit)) (fun x => ?_) blocked (fun a b free tail => ?_)
            us sorted (List.mergeSort_perm _ _).symm ?_ ?_
          · intro l r eq
            change Machine.runUnits (n+2) ([x] ++ l) = Machine.runUnits (n+2) ([x] ++ r)
            change (Machine.runUnits (n+2) l : M w Unit) = Machine.runUnits (n+2) r at eq
            rw [append, append, eq]
          · cases ha : write? a with
            | none => simp [blocked, segmentCell, ha] at free
            | some wa =>
              cases hb : write? b with
              | none => simp [blocked, segmentCell, hb] at free
              | some wb =>
                have ne : wa.cell ≠ wb.cell := by simpa [blocked, segmentCell, ha, hb] using free
                exact commute wa wb ne [] tail n
          · exact pairwiseEither sameCell walls
          · simpa using (LocationOrder.scan_iff_pairwise rank (fun _ => true) sorted).mp unique⟩
  none

end EsmSplit.Approaches.Operations.MachineExchange
end
