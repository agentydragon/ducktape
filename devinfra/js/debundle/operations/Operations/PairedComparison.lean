module

public import Operations.Graph
public import Operations.Common.Entry

public section

namespace EsmSplit.Approaches.Operations.PairedComparison

open CoreJS CoreJS.LinkedBehavior

/-- A schedule certificate alone does not settle the public interface. -/
structure Certified (s : GraphState) (q : Program) where
  motion : CommonValidator.Result s.installed q
  entry : SameExports s.installed q
  publicExports : PreservesPublicExports s.before.modules s.installed q

private theorem resolveChecked {p : Program} (link : CheckedLink p World.probe [])
    (found : exports World.probe p = some cells) :
    EntryExports.resolve p.entry link.linked = .ok cells := by
  rw [exports, link.equation, readExports] at found
  cases h : EntryExports.resolve p.entry link.linked <;> simp [h, Except.toOption] at found
  rw [found]

private theorem probeScopes {p : Program} (link : CheckedLink p w d) (probe : CheckedLink p World.probe []) :
    link.linked = probe.linked := by
  have eq := link.equation.symm.trans (probe.forWorld w d).equation
  exact (Res.ok.inj eq).1

/-- When every original namespace is the entry on both installations, the
entry comparison on the checked pair covers the entire public interface. -/
theorem entryCovers (pair : CheckedProbePair p q) (entry : SameExports p q)
    {originals : List CoreJS.Module} (only : ∀ m ∈ originals, m.name = p.entry ∧ m.name = q.entry) :
    PreservesPublicExports originals p q := by
  intro w d left right m hm cells resolved
  obtain ⟨a, b, before, after, perm⟩ := entry World.probe
  obtain ⟨src, dst⟩ := only m hm
  rw [src, probeScopes left pair.before, resolveChecked pair.before before] at resolved
  cases resolved
  exact ⟨b, by rw [dst, probeScopes right pair.after]; exact resolveChecked pair.after after, perm⟩

private def publicEvidence (pair : CheckedProbePair p q) (originals : List CoreJS.Module)
    (motion : CommonValidator.Result p q)
    (fallback : Thunk (Except Refusal (PLift (SameExports p q ∧ PreservesPublicExports originals p q)))) :
    Except Refusal (PLift (SameExports p q ∧ PreservesPublicExports originals p q)) :=
  if only : ∀ m ∈ originals, m.name = p.entry ∧ m.name = q.entry then
    let entry := (motion.exactLayout []).exports
    .ok ⟨entry, entryCovers pair entry only⟩
  else fallback.get

def certify (s : GraphState) {q} (pair : CheckedProbePair s.installed q) (exports : ExportGate s q) :
    Except Refusal (Certified s q) := do
  let motion ← (CommonValidator.check pair).mapError Refusal.ofReason
  let ⟨entry, others⟩ := (← publicEvidence pair s.before.modules motion exports).down
  return ⟨motion, entry, others⟩

/-- Reuse the successful check on the supplied pair in downstream proofs. -/
theorem certify_motion {s : GraphState} {q} {pair : CheckedProbePair s.installed q}
    {exports : ExportGate s q} {c : Certified s q} (h : certify s pair exports = .ok c) :
    CommonValidator.check pair = .ok c.motion := by
  cases hm : CommonValidator.check pair with
  | error => simp [certify, hm, bind, Except.bind, Except.mapError] at h
  | ok motion =>
    cases he : publicEvidence pair s.before.modules motion exports <;>
      simp [certify, hm, he, bind, Except.bind, Except.mapError, pure, Except.pure] at h
    cases h
    rfl

end EsmSplit.Approaches.Operations.PairedComparison

end
