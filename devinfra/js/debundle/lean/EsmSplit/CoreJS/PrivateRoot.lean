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

/-- Check stored references too. This conservative envelope includes every
row outside the private region, even objects not reached by any export. -/
def Evidence.closed (e : Evidence pair a) {w : World} (s : State w) : Bool :=
  accessOk s e.roots fun node => node.addr.region != a.region

/-- Replaying the assignment adds and removes no paths from the exports
or handed objects. All bindings reached through stored values agree too. -/
def Evidence.SameGraph (e : Evidence pair a) {w : World} (s : State w) (v : Val) : Prop :=
    (∀ node, Reachable (s.assign a v) e.roots node ↔ Reachable s e.roots node) ∧
    (∀ b, Reachable s e.roots (.cell b) → (s.assign a v).cellAt b = s.cellAt b) ∧
    (∀ b, Reachable s e.roots (.obj b) → (s.assign a v).objAt b = s.objAt b)

theorem Evidence.graph (e : Evidence pair a) {w : World} {s : State w}
    (ok : e.closed s) (v : Val) : e.SameGraph s v := by
  have access := accessOk_sound ok
  have stable : ∀ b, Reachable s e.roots (.cell b) → (s.assign a v).cellAt b = s.cellAt b := by
    intro b reached
    have diff : b.region ≠ a.region := bne_iff_ne.mp (access.reachable reached)
    exact State.cellAt_assign_other s a v b fun h => diff (congrArg Addr.region h)
  have back : Access e.roots (Reachable s e.roots) (s.assign a v) := by
    apply (access_reachable s e.roots).transport (t := s.assign a v) (fun _ h => .handed h)
    intro src dst reached edge
    cases edge with
    | obj found mem => exact .obj found mem
    | cell found mem => exact .cell ((stable _ reached).symm.trans found) mem
  have forward : Access e.roots (Reachable (s.assign a v) e.roots) s := by
    apply (access_reachable (s.assign a v) e.roots).transport (t := s) (fun _ h => .handed h)
    intro src dst reached edge
    cases edge with
    | obj found mem => exact .obj found mem
    | cell found mem => exact .cell ((stable _ (back.reachable reached)).trans found) mem
  exact ⟨fun _ => ⟨back.reachable, forward.reachable⟩, stable, fun _ _ => rfl⟩

end CoreJS.PrivateRoot

end
