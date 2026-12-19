module

public import Operations.CommonValidator
public import Operations.GraphTrace

public section

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.LinkedBehavior

/-- Semantic evidence for a particular installed baseline and candidate.
The original modules are the public interface of the uninstalled graph.
This record has no selection, placement, or emission history. -/
structure InstalledExact (ps : List HostPromise) (originals : List CoreJS.Module) (p q : Program) : Prop where
  evaluator : Strength.Holds .allOutcomes (HostPromise.Worlds ps) p q
  machine : MachineFamily.CheckedFor (HostPromise.Worlds ps) p q
  publicExports : PreservesPublicExports originals p q

namespace InstalledExact

variable {ps : List HostPromise} {originals : List CoreJS.Module} {p q : Program}

/-- The exact layout already supplies entry export identity. All-original-module
export preservation is a separate gate, even for a checker valid in every world. -/
theorem ofResultFor (r : CommonValidator.ResultFor ps p q)
    (publicNames : PreservesPublicExports originals p q) : InstalledExact ps originals p q :=
  ⟨r.exactLayout.allOutcomes, ⟨r.exactLayout.exports, r.checkpoint⟩, publicNames⟩

theorem ofResult (r : CommonValidator.Result p q) (publicNames : PreservesPublicExports originals p q) :
    InstalledExact ps originals p q :=
  ofResultFor (r.restrict ps) publicNames

/-- The existing graph startup receipt needs a completed source at the same
display and fuel; machine equality alone also allows matching throws or fuel. -/
theorem startup (c : InstalledExact ps originals p q) {w d n} (source : StartupCompletes ps p d w n) :
    StartupAt ps p q d w n :=
  source.transfer (c.machine.before w source.1 d n)

/-- Transfer an actual original module's live-cell observation before draining
jobs. Namespace uniqueness makes lookup invariant under export permutation. -/
theorem observe (c : InstalledExact ps originals p q) {w d n}
    (hw : HostPromise.Worlds ps w) (before : CheckedLink p w d) (after : CheckedLink q w d)
    {owner : CoreJS.Module} (member : owner ∈ originals) {paused client}
    (source : CheckpointObservation before owner.name n paused client) :
    CheckpointObservation after owner.name n paused client := by
  obtain ⟨hit, rows, resolved, unique, seen⟩ := source
  obtain ⟨published, found, perm⟩ := c.publicExports before after owner member rows resolved
  refine ⟨(c.machine.before w hw d n).symm.trans hit, published, found,
    (perm.map Prod.fst).nodup_iff.mp unique, ?_⟩
  rwa [← funext (EntryExports.lookup_eq_of_perm perm unique)]

/-- Readback consumes an independently established graph and decode. Neither
the prior graph nor a prepared batch can stand in for the resulting layout. -/
theorem readback {s : GraphState} {actual : Except String Program}
    (c : InstalledExact s.promises s.before.modules s.installed s.layout.installed)
    (decoded : actual = .ok s.checked.program)
    (installed : reinstall actual s.templates = .ok s.layout.installed)
    {w n} (source : StartupCompletes s.promises s.installed s.startupDisplay w n) :
    s.Readback false actual :=
  s.readback decoded installed (fun _ => ⟨w, n, c.startup source⟩)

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
