module

public import Operations.InstalledExact
public import Operations.CommonValidator
public import Operations.Graph

public section

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.LinkedBehavior

namespace InstalledExact

variable {ps : List HostPromise} {originals : List CoreJS.Module} {p q : Program}

/-- The exact layout already supplies entry export identity. All-original-module
export preservation is a separate gate, even for a checker valid in every world. -/
theorem ofResultFor (r : CommonValidator.ResultFor ps p q)
    (publicNames : PreservesPublicExports originals p q) : InstalledExact ps originals p q :=
  ⟨⟨r.exactLayout.exports, r.checkpoint⟩, publicNames⟩

theorem ofResult (r : CommonValidator.Result p q) (publicNames : PreservesPublicExports originals p q) :
    InstalledExact ps originals p q :=
  ofResultFor (r.restrict ps) publicNames

/-- Compatibility with clients that still require a route. Retain the ready-state
equality from alignment on the observed pair. The evaluator supplies the actual
linked rows, and the unconditional checkpoint supplies the machine certificate.
There is no swap script and no claim that active rows stayed in order. -/
@[expose] def savedSchedule (pair : CheckedProbePair p q) (ready : pair.before.ready = pair.after.ready)
    (r : CommonValidator.Result p q) (ps : List HostPromise) : CheckedSchedule ps p q :=
  let exact := r.exactLayout ps
  let rows := LinkedRows.ofLinks pair.before pair.after
  let cert : rows.Certificate ps .allOutcomes := by
    refine ⟨ready, ps, fun _ hw => hw, .exactRuns ?_⟩
    intro w hw d n
    rw [← rows.left_eq, ← rows.right_eq]
    have runs := exact.rows w hw d n (pair.before.forWorld w d) (pair.after.forWorld w d)
    change runUnits n (unitsOf pair.before.linked) (linkState w d pair.before.ready) =
      runUnits n (unitsOf pair.after.linked) (linkState w d pair.after.ready) at runs
    rwa [← ready] at runs
  ⟨pair, .behavioral .allOutcomes (.linked cert) (.machine ⟨exact.exports, r.checkpoint⟩)⟩

@[simp] theorem savedSchedule_strength (pair : CheckedProbePair p q)
    (ready : pair.before.ready = pair.after.ready) (r : CommonValidator.Result p q) (ps) :
    (savedSchedule pair ready r ps).proof.strength = .allOutcomes := rfl

end InstalledExact

end EsmSplit.Approaches.Operations
end
