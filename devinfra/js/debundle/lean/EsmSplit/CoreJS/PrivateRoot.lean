module

public import EsmSplit.CoreJS.LinkWorld
public import EsmSplit.CoreJS.Reachability

@[expose] public section

namespace CoreJS.PrivateRoot

open LinkedBehavior

variable {p q : Program} {pair : CheckedProbePair p q} {a : Addr}

structure Evidence (pair : CheckedProbePair p q) (a : Addr) where
  bindings : EntryExports.Bindings
  resolved : (EntryExports.resolve p.entry pair.before.linked).toOption = some bindings
  same : exportsMatchFrom pair.before pair.after
  outside : bindings.all fun b => b.2.region != a.region

/-- Reject even a second public alias for the private cell. An unresolved
entry is not an empty namespace. -/
def check (pair : CheckedProbePair p q) (a : Addr) : Option (Evidence pair a) :=
  match resolved : (EntryExports.resolve p.entry pair.before.linked).toOption with
  | none => none
  | some bindings =>
    if same : exportsMatchFrom pair.before pair.after then
      if outside : bindings.all fun b => b.2.region != a.region then
        some ⟨bindings, resolved, same, outside⟩
      else none
    else none

/-- Supply these addresses to the frame in addition to the pending result.
Closure of values reachable through them remains a separate obligation. -/
def Evidence.roots (e : Evidence pair a) : List (Option Addr) :=
  e.bindings.map fun b => some b.2

/-- Every actual exported name on either side is covered, in every world.
The one-cell replay preserves its binding including initialization status. -/
theorem Evidence.coverage (e : Evidence pair a) (w : World) :
    ∃ xs ys, exports w p = some xs ∧ exports w q = some ys ∧ xs.Perm ys ∧
      ∀ name b, (name, b) ∈ xs ∨ (name, b) ∈ ys →
        some b ∈ e.roots ∧ b.region ≠ a.region ∧
        ∀ (s : State w) v, (s.assign a v).cellAt b = s.cellAt b := by
  obtain ⟨xs, ys, left, right, perm⟩ := pair.sameExports e.same w
  have linked : exports w p = some e.bindings := by
    unfold exports
    rw [link_from_probe pair.before]
    exact e.resolved
  have eq := Option.some.inj (left.symm.trans linked)
  subst xs
  refine ⟨_, _, left, right, perm, ?_⟩
  intro name b either
  have mem := either.elim id perm.mem_iff.mpr
  have diff : b.region ≠ a.region :=
    bne_iff_ne.mp (List.all_eq_true.mp e.outside _ mem)
  exact ⟨List.mem_map.mpr ⟨_, mem, rfl⟩, diff, fun s v =>
    State.cellAt_assign_other s a v b fun h => diff (congrArg Addr.region h)⟩

end CoreJS.PrivateRoot

end
