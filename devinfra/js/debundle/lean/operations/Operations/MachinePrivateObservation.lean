module

public import Operations.MachinePrivate
public import EsmSplit.CoreJS.RegionFrame
public import EsmSplit.CoreJS.PrivateRoot
public import EsmSplit.CoreJS.VisibleFrame
import EsmSplit.CoreJS.KeyLookup

@[expose] public section

namespace EsmSplit.Approaches.Operations.MachinePrivate

open CoreJS CoreJS.LinkedBehavior CoreJS.Machine MachineSites

variable {w : World} {n : Nat} {hidden result : Addr} {a b : Cut w n .lexical}

/-- Every public cell has the same complete binding. This also preserves
uninitialized cells, mutability, and every alias for the same address. -/
theorem publicCells {α : Type} (source : Res w α) (hidden : Addr) (flag : Val) :
    source.StateOutcome fun s => ∀ cell, cell ≠ hidden →
      (s.assign hidden flag).cellAt cell = s.cellAt cell := by
  cases source <;> first | trivial | exact fun cell h => State.cellAt_assign_other _ _ _ cell h

theorem Suffix.preserves {units : List LinkedUnit} {action : Action}
    (tail : Suffix hidden result units action) (s : State w) (v : Val) :
    (action.finish v s).StateOutcome fun t => t.cellAt hidden = s.cellAt hidden := by
  cases tail with
  | copy _ _ apart => exact State.cellAt_assign_other _ _ _ _ apart.symm
  | _ => rfl

theorem Matched.preserves (matched : Matched hidden a b) {reply : Res w Val}
    (valid : ReturnsTo a.result reply)
    (kept : reply.StateOutcome fun s => s.cellAt hidden = a.atCall.cellAt hidden) :
    (a.resume reply).StateOutcome fun t => t.cellAt hidden = a.atCall.cellAt hidden := by
  cases reply with
  | ok v s =>
    obtain ⟨action, tail, _⟩ := matched.rest
    obtain ⟨cell, bound⟩ := Option.isSome_iff_exists.mp (show (s.cellAt a.result).isSome = true from valid)
    have source : (a.after v s).cellAt a.result = some ⟨some v, cell.mutable⟩ := by
      change (s.assign a.result v).cellAt a.result = _
      rw [State.cellAt_assign_self, bound]
      rfl
    have frame : (a.after v s).cellAt hidden = a.atCall.cellAt hidden :=
      (State.cellAt_assign_other s a.result v hidden matched.apart.symm).trans kept
    rw [Cut.resume, tail.run rfl source, ← frame]
    exact tail.preserves _ _
  | _ => exact kept

private theorem checkpoint_preserves {P : State w → Prop} {r : Res w Unit}
    (empty : NoJobs r) (h : r.StateOutcome P) (n : Nat) :
    (checkpoint (n+1) r).StateOutcome P := by
  cases r with
  | ok v t =>
    have jobs : t.jobs.toList = [] := empty
    change (Machine.drainJobs (n+1) (n+1) t).StateOutcome P
    rw [drainJobs_of_empty (show t.jobs = #[] from Array.toList_inj.mp jobs)]
    unfold finishCheckpoint
    split <;> exact h
  | _ => exact h

variable {p q : Program} {d : Display}

/-- In addition to private replay, retain the closed envelope of handed
objects, queued callbacks, capabilities, arguments and callback errors.
The client may restrict the step to reachable states with P. Every
dispatch must restore both properties, including on a stateful stop. -/
theorem Matched.observeWithJobs (matched : Matched hidden a b)
    (left : Reached p d a) (right : Reached q d b) (flag : Val)
    (equal : b.production = replay hidden flag a.production)
    (valid : ReturnsTo a.result a.production)
    (kept : a.production.StateOutcome fun s => s.cellAt hidden = a.atCall.cellAt hidden)
    {A : HeapNode → Prop} {P : State w → Prop}
    (ready : (a.resume a.production).StateOutcome fun s => P s ∧ VisibleFrame A s (s.assign hidden flag))
    (step : ∀ t, a.resume a.production = .ok () t →
      PrivateFrame.DrainStep (n+15) hidden flag (fun s => P s ∧ VisibleFrame A s (s.assign hidden flag))) :
    let source := Machine.runProgram w d (n+15) p
    Machine.runProgram w d (n+15) q = replay hidden flag source ∧
    source.StateOutcome (fun s => (P s ∧ VisibleFrame A s (s.assign hidden flag)) ∧
      s.cellAt hidden = a.atCall.cellAt hidden) ∧
    source.StateOutcome (fun s => ∀ cell, cell ≠ hidden →
      (s.assign hidden flag).cellAt cell = s.cellAt cell) := by
  have before := matched.preserves valid kept
  obtain ⟨same, after⟩ := checkpoint_of_steps (r := a.resume a.production) step
    (by intro s ran; rw [ran] at ready; exact ready)
  refine ⟨?_, ?_, publicCells _ _ _⟩
  · rw [left.program, right.program, equal, matched.resume flag valid]
    exact same
  · rw [left.program]
    cases ran : a.resume a.production <;> rw [ran] at ready before
    case ok _ s =>
      have cell : s.cellAt hidden = a.atCall.cellAt hidden := before
      rw [← cell, ← ran]
      exact after s ran
    all_goals first | exact ⟨ready, before⟩ | trivial

/-- One source ending determines all the public bindings at once.
Preserving the hidden binding on the source additionally needs the
corresponding property of the reply itself. -/
theorem Matched.observe (matched : Matched hidden a b)
    (left : Reached p d a) (right : Reached q d b) (flag : Val)
    (equal : b.production = replay hidden flag a.production)
    (valid : ReturnsTo a.result a.production)
    (empty : NoJobs (a.resume a.production))
    (kept : a.production.StateOutcome fun s => s.cellAt hidden = a.atCall.cellAt hidden) :
    let source := Machine.runProgram w d (n+15) p
    Machine.runProgram w d (n+15) q = replay hidden flag source ∧
    source.StateOutcome (fun s => s.cellAt hidden = a.atCall.cellAt hidden) ∧
    source.StateOutcome (fun s => ∀ cell, cell ≠ hidden →
      (s.assign hidden flag).cellAt cell = s.cellAt cell) := by
  refine ⟨matched.program left right flag equal valid empty, ?_, publicCells _ _ _⟩
  rw [left.program]
  exact checkpoint_preserves empty (matched.preserves valid kept) (n+14)

/-- Observe the actual entry names on both layouts. Unique public names
allow aliases for a public cell but exclude ambiguous first matches. -/
theorem exported {pair : CheckedProbePair p q} (roots : PrivateRoot.Evidence pair hidden)
    (unique : (roots.bindings.map Prod.fst).Nodup) (flag : Val) (source : Res w Unit) :
    ∃ ys, exports w p = some roots.bindings ∧ exports w q = some ys ∧
      roots.bindings.Perm ys ∧ ∀ name,
        roots.bindings.lookup name = ys.lookup name ∧
        source.StateOutcome (fun s =>
          (ys.lookup name).bind (s.assign hidden flag).cellAt =
          (roots.bindings.lookup name).bind s.cellAt) := by
  obtain ⟨xs, ys, left, right, perm, cover⟩ := roots.coverage w
  have linked : exports w p = some roots.bindings := by
    unfold exports
    rw [link_from_probe pair.before]
    exact roots.resolved
  have eq := Option.some.inj (left.symm.trans linked)
  subst xs
  refine ⟨ys, linked, right, perm, fun name => ?_⟩
  have same := EntryExports.lookup_eq_of_perm perm unique name
  refine ⟨same, ?_⟩
  rw [← same]
  cases found : roots.bindings.lookup name with
  | none => cases source <;> first | trivial | rfl
  | some addr =>
    have stable := (cover name addr (Or.inl (lookup_mem found))).2.2
    cases source <;> first | exact stable _ _ | trivial

end EsmSplit.Approaches.Operations.MachinePrivate

end
