module

public import Checker.Footprint.Summary
public import CoreJS.Equivalence.StateMatch

public section

namespace Debundle.Checker.Footprint

open CoreJS CoreJS.LinkedBehavior CoreJS.Machine

/-! When two edit sequences have the same effect. -/

private def viewMatch : (x y : View) → Option (PLift (x = y))
  | .binding a, .binding b => if h : a = b then some ⟨h ▸ rfl⟩ else none
  | .slot a, .slot b => if h : a = b then some ⟨h ▸ rfl⟩ else none
  | .object a, .object b => (SyntaxMatch.optionEq StateMatch.objMatch a b).map fun (h : PLift (a = b)) => ⟨h.down ▸ rfl⟩
  | .count a, .count b => if h : a = b then some ⟨h ▸ rfl⟩ else none
  | _, _ => none

/-- The two states look alike at every listed point. -/
def agree? (s t : Probe) : (ps : List Point) → Option (PLift (Alike ps s.state t.state))
  | [] => some ⟨fun _ mem => nomatch mem⟩
  | p :: ps => do
    let ⟨here⟩ ← viewMatch (t.view p) (s.view p)
    let ⟨rest⟩ ← agree? s t ps
    return ⟨fun q mem => (List.mem_cons.mp mem).elim (· ▸ t.view_state p ▸ s.view_state p ▸ here) (rest q)⟩

/-- What must agree for the points `ps` to agree after either sequence. -/
@[expose] def inputs (es fs : List Edit) (ps : List Point) : List Point :=
  ps.flatMap fun p => beforeAll es p ++ beforeAll fs p

/-- Two edit sequences have the same effect at every state that agrees with
`s` on their inputs, once their results on `s` are equal at the written
points. Results that hold the same symbols are equal under every valuation.
The sequences may overwrite each other or allocate in different orders. -/
theorem sameEffect {w : World} {s : State World.probe} {σ : Valuation} {es fs : List Edit} {ps : List Point} {t : State w}
    (all : ∀ p, p ∈ writesAll es ∨ p ∈ writesAll fs → p ∈ ps) (es_s : FitsAll es s)
    (fs_s : FitsAll fs s) (es_t : FitsAll (fillAll σ es) t) (fs_t : FitsAll (fillAll σ fs) t)
    (same : Alike ps (runAll es s) (runAll fs s)) (agree : Agree σ (inputs es fs ps) s t) :
    runAll (fillAll σ es) t = runAll (fillAll σ fs) t := by
  refine runAll_ext fun p => ?_
  by_cases mem : p ∈ ps
  · have from_inputs {q} (h : q ∈ beforeAll es p ++ beforeAll fs p) : q.view t = (q.view s).fill σ :=
      agree q (List.mem_flatMap.mpr ⟨p, mem, h⟩)
    rw [agreesAll es_s es_t fun q h => from_inputs (List.mem_append_left _ h),
      agreesAll fs_s fs_t fun q h => from_inputs (List.mem_append_right _ h), same p mem]
  · have mem := not_or.mp (mem ∘ all p)
    rw [frameAll es_t (by simpa using mem.1), frameAll fs_t (by simpa using mem.2)]

end Debundle.Checker.Footprint
end
