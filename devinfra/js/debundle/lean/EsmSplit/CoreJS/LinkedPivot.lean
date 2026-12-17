module

public import EsmSplit.CoreJS.LinkedBehavior
public import EsmSplit.CoreJS.Request.EvalFrame
public import EsmSplit.CoreJS.LinkedImage

@[expose] public section

namespace CoreJS

variable {W : World}

/-- Move a local unit across a block with one closed heap envelope. Each crossed
unit may receive different binding cells, all of which must lie inside the envelope. -/
theorem runUnits_reachFrame_pivot (n i : Nat) (env : Env) (st : Stmt) (R : Addr → Prop)
    (A : HeapNode → Prop) (pre crossed suffix : List LinkedUnit) (s s' : State W)
    (localUnit : Local (i + 1) R (execStmt n env st : M W Flow))
    (hprefix : ∀ t, runUnits n pre s = .ok () t → Access [] A t)
    (framed :
      ∀ u ∈ crossed,
        i ≠ u.1 ∧ G (u.1 + 1) ∧
          ∃ cells,
            (∀ a, some a ∈ cells → A (.cell a)) ∧
              ReachFrame G (i + 1) R cells A (fun _ => True) (execStmt n u.2.2 u.2.1 : M W Flow)) :
    runUnits n (pre ++ [(i, st, env)] ++ crossed ++ suffix) s = .ok () s' ↔
      runUnits n (pre ++ crossed ++ [(i, st, env)] ++ suffix) s = .ok () s' := by
  apply runUnits_pivot n pre crossed suffix (i, st, env) (Access [] A) s s' hprefix
  · intro u hu t t' f ht run
    obtain ⟨hij, hg, cells, roots, hf⟩ := framed u hu
    have next :=
      hf.runUnit_access ⟨show u.1 + 1 ≠ i + 1 by omega, hg⟩ (s := t) (ht.withCells roots) run
    exact next.withCells (by simp)
  · intro u hu
    obtain ⟨hij, hg, cells, roots, hf⟩ := framed u hu
    obtain ⟨forward, backward⟩ := hf.local_commuteOn hij hg localUnit
    exact
      ⟨fun t ht => forward t (ht.withCells roots), fun t ht =>
        backward t (ht.withCells roots)⟩

namespace LinkedBehavior

/-- Each unit runs in a region `G` admits and frames the pivot's region. -/
def FramedUnits (w : World) (G : Nat → Prop) (fuel pivotId : Nat) (R : Addr → Prop)
    (A : HeapNode → Prop) (steps : List LinkedUnit) : Prop :=
  ∀ u ∈ steps,
    u.id ≠ pivotId ∧ G (u.id + 1) ∧
      ∃ cells,
        (∀ a, some a ∈ cells → A (.cell a)) ∧
          ReachFrame G (pivotId + 1) R cells A (fun _ => True) (execStmt fuel u.env u.stmt : M w Flow)

private theorem Access.afterUnits {w : World} {n i R A units} {s t : State w}
    (frames : FramedUnits w G n i R A units) (ready : Access [] A s)
    (run : runUnits n units s = .ok () t) : Access [] A t := by
  refine runUnits_preserve (P := Access [] A) n units ?_ ready run
  intro u hu s t f hs step
  obtain ⟨different, hg, cells, roots, hf⟩ := frames u hu
  have access := hf.runUnit_access ⟨fun h => different (Nat.succ.inj h), hg⟩
    (s := s) (hs.withCells roots) step
  exact access.withCells (by simp)

/-- An earlier move preserves successful final states from the given linked state. -/
theorem runUnits_pivot_normal {W : World} {s : State W} {pre crossed suffix : List LinkedUnit}
    {pivot : LinkedUnit} (n : Nat) (final : State W) (reads : Addr → Prop)
    (allowed : HeapNode → Prop) (access : Access [] allowed s)
    (localPivot : Local (pivot.id + 1) reads (execStmt n pivot.env pivot.stmt : M W Flow))
    (unchanged : FramedUnits W G n pivot.id reads allowed (pre ++ crossed)) :
    runUnits n (pre ++ crossed ++ [pivot] ++ suffix) s = .ok () final ↔
      runUnits n (pre ++ [pivot] ++ crossed ++ suffix) s = .ok () final := by
  have beforeFrames : FramedUnits W G n pivot.id reads allowed pre := fun u hu =>
    unchanged u (List.mem_append_left _ hu)
  have crossedFrames : FramedUnits W G n pivot.id reads allowed crossed := fun u hu =>
    unchanged u (List.mem_append_right _ hu)
  have frame :=
    runUnits_reachFrame_pivot (G := G) n pivot.id pivot.env pivot.stmt reads allowed pre crossed suffix s
      final localPivot (fun _ hs => Access.afterUnits beforeFrames access hs)
  apply (frame ?_).symm
  intro unit hu
  obtain ⟨different, hg, frames⟩ := crossedFrames unit hu
  exact ⟨Ne.symm different, hg, frames⟩

end LinkedBehavior

end CoreJS

end
