module

public import Checker.Initializer.Startup
public import EsmSplit.CoreJS.AbruptRegion

@[expose] public section

namespace Debundle.Checker.InitializerStartup

open CoreJS CoreJS.LinkedBehavior JobObservation

inductive Phase where
  | suffix | drain
  deriving DecidableEq

/-- Preserve model, world and unanswered-reference reasons distinctly;
an engine throw remains a throw with its actual value. -/
inductive Cause where
  | raised (v : Val)
  | model (msg : String)
  | world (msg : String)
  | unanswered (ref : HostRef)
  deriving DecidableEq

def Cause.reason : UnknownReason → Cause
  | .model m => .model m
  | .world m => .world m
  | .unansweredHostRef r => .unanswered r

def Cause.root : Cause → Val
  | .raised v => v
  | _ => .undef

def Cause.result (c : Cause) (s : State w) : Res w Unit :=
  match c with
  | .raised v => .throw v s
  | .model m => .unknown (.model m) s
  | .world m => .unknown (.world m) s
  | .unanswered r => .unknown (.unansweredHostRef r) s

theorem Cause.reason_result (r : UnknownReason) (s : State w) :
    (Cause.reason r).result s = .unknown r s := by cases r <;> rfl

/-- Only a normally completed schedule can stop in the checkpoint. -/
inductive Halt (p : Program) (w : World) (d : Display) (cause : Cause) (s : State w) : Phase → Prop where
  | suffix (ended : beforeJobs w d referenceFuel p = cause.result s) : Halt p w d cause s .suffix
  | drain {paused} (ready : beforeJobs w d referenceFuel p = .ok () paused)
      (ended : Machine.drainJobs referenceFuel referenceFuel paused = cause.result s) : Halt p w d cause s .drain

theorem Halt.run {p w d c s phase} (h : Halt p w d c s phase) :
    Machine.runProgram w d referenceFuel p = c.result s := by
  rw [MachineCheckpoint.finish]
  cases h with
  | suffix ended => rw [ended]; cases c <;> rfl
  | drain ready ended => rw [ready]; exact ended

def Cause.traceStop : Cause → GraphTraceStop
  | .raised v => .threw v
  | .model m => .unknown (.model m)
  | .world m => .unknown (.world m)
  | .unanswered r => .unknown (.unansweredHostRef r)

/-- Recover the synchronous unit and its exact stopped state from the
production trace. A saved job can remain in that state. -/
theorem Halt.suffixUnit {p w d c s} (h : Halt p w d c s .suffix) (link : CheckedLink p w d) :
    ∃ n u, machineTrace referenceFuel 0 (unitsOf link.linked) link.ready =
      .stopped n s u c.traceStop := by
  cases h with
  | suffix ended =>
    rw [← machineTrace_beforeJobs link] at ended
    cases trace : machineTrace referenceFuel 0 (unitsOf link.linked) link.ready with
    | normal n t =>
      rw [trace] at ended
      cases c <;> cases ended
    | stopped n t u stop =>
      rw [trace] at ended
      refine ⟨n, u, ?_⟩
      cases c <;> cases stop <;> simp_all [GraphTrace.thenRun, Cause.result, Cause.traceStop]

/-- A checkpoint stop has no failing unit in the production reference trace. -/
theorem Halt.drainReason {p w d c s} (h : Halt p w d c s .drain) (link : CheckedLink p w d) :
    traceStartup link referenceFuel = .drain c.traceStop := by
  have ran := h.run
  cases h with
  | drain ready _ =>
    apply (traceStartup_drain_iff link _).mpr
    refine ⟨⟨_, ready⟩, ?_⟩
    cases c <;> exact ⟨s, ran⟩

theorem Halt.schedule_iff {p w d c s phase} (h : Halt p w d c s phase) :
    (∃ paused, beforeJobs w d referenceFuel p = .ok () paused) ↔ phase = .drain := by
  cases h with
  | suffix ended =>
    rw [ended]
    cases c <;> simp [Cause.result]
  | drain ready _ => exact ⟨fun _ => rfl, fun _ => ⟨_, ready⟩⟩

/-- The CLI's selected world matters: only when the certificate names that
world may it classify a nonempty set of known units as fully covered. -/
theorem Halt.covered_iff {p d c phase} (link : CheckedLink p World.probe []) (ps : List HostPromise)
    (base : World) {s : State (ReferenceRun.select link ps base).1} (h : Halt p (ReferenceRun.select link ps base).1 d c s phase) (ids : List Nat) :
    let run := ReferenceRun.of link ps base d
    run.coverage ids = .covered ↔ ids ≠ [] ∧ (ids.mapM run.positions.get?).isSome ∧ phase = .drain := by
  dsimp only
  have known := ReferenceRun.covered_iff link ps base d ids
  dsimp only at known
  rw [known, h.schedule_iff]

inductive Reached (p : Program) (w : World) (d : Display) where
  | normal (final : State w) (ran : Machine.runProgram w d referenceFuel p = .ok () final)
  | stopped (phase : Phase) (cause : Cause) (final : State w) (halt : Halt p w d cause final phase)

def Site.observe {p w d id} {link : CheckedLink p w d} (site : Site link (budget+21) id) {v : Val}
    (step : ∀ k, Machine.run (budget+20) (.expr site.env site.body,k) site.start =
      Machine.run (budget+15) (.ret (.val v),k) site.start) : Except String (Reached p w d) := do
  match written : initVar site.env site.dest v site.start with
  | .ok () bound =>
    let next := {bound with region := 0}
    have reached : beforeJobs w d referenceFuel p = Machine.runUnits referenceFuel site.tail next := by
      change beforeJobs w d (budget+21) p = _
      rw [site.beforeDrain step]
      simp only [M.bind_apply, written, modifyState]
      rfl
    match suffix : Machine.runUnits referenceFuel site.tail next with
    | .throw v s => return .stopped .suffix (.raised v) s (.suffix (reached.trans suffix))
    | .unknown r s => return .stopped .suffix (.reason r) s (.suffix
        ((reached.trans suffix).trans (Cause.reason_result r s).symm))
    | .ok () paused =>
      have ready := reached.trans suffix
      match drained : Machine.drainJobs referenceFuel referenceFuel paused with
      | .ok () final => return .normal final (by rw [MachineCheckpoint.finish, ready]; exact drained)
      | .throw v s => return .stopped .drain (.raised v) s (.drain ready drained)
      | .unknown r s => return .stopped .drain (.reason r) s (.drain ready
          (drained.trans (Cause.reason_result r s).symm))
      | .fuel => throw "initializer drain exhausted fuel"
      | .violated why => throw s!"initializer drain violated {why}"
    | .fuel => throw "initializer suffix exhausted fuel"
    | .violated why => throw s!"initializer suffix violated {why}"
  | _ => throw "initializer destination did not bind"

structure Stopped (before after : Program) (w : World) (d : Display) (q : Nat) where
  phase : Phase
  cause : Cause
  original : State w
  candidate : State w
  left : Halt before w d cause original phase
  right : Halt after w d cause candidate phase
  projected : original = candidate.put q #[] #[]
  observed : snapshot original cause.root = snapshot candidate cause.root

theorem Stopped.noCompletion {p r w d q} (h : Stopped p r w d q) (ps : List HostPromise) :
    ¬ StartupCompletes ps r d w referenceFuel := by
  rintro ⟨_, final, completed⟩
  rw [h.right.run] at completed
  generalize h.cause = c at completed
  cases c <;> cases completed

/-- Require a closed envelope for host-visible *and queued* roots. Identical
job arrays alone do not protect objects reachable from a saved frame. -/
def snapshot? {w : World} (s : State w) (v : Val) (q : Nat) :
    Option (PLift (snapshot (s.put q #[] #[]) v = snapshot s v)) := do
  let .isFalse nonzero := decEq q 0 | none
  let allowed := fun (n : HeapNode) => n.addr.region != q
  if closed : accessOk s [] allowed then
    if vis : v.nodes.all allowed then
      if roots : s.jobs.all (fun j => j.nodes.all allowed) then
        let A := fun n => allowed n = true
        have realm (node : HeapNode) (zero : node.addr.region = 0) : A node := by
          exact bne_iff_ne.mpr fun eq => nonzero (eq.symm.trans zero)
        have away (n : HeapNode) (h : A n) : n.addr.region ≠ q := by simpa [A, allowed] using h
        have access : Access [] A s := accessOk_sound closed
        have visible := view_put access realm (List.all_eq_true.mp vis) away (#[] : Array Obj) (#[] : Array CoreJS.Binding)
        have retained := retainedView_eraseRow (A := A)
          (by simpa only [Array.all_eq_true_iff_forall_mem, List.all_eq_true] using roots) access.closed away
        return ⟨by simp only [snapshot, visible, retained]; rfl⟩
  none

inductive Outcome (p r : Program) (w : World) (d : Display) (q : Nat) where
  | completed (certificate : Completed p r w d q)
  | stopped (diagnostic : Stopped p r w d q)

def observe {prior : InitializerOutput.ReadbackContext} (out : InitializerOutput.Readback prior)
    (w : World) [DecidableEq w.σ] (d : Display) :
    Except String (Outcome prior.installed out.next.installed w d (out.helperId.toNat+1)) := do
  let q := out.helperId.toNat+1
  let src ← site? (out.linked.before.forWorld w d) (budget+21) out.siteId
  let dst ← site? (out.linked.after.forWorld w d) (budget+21) out.siteId
  let hit ← pivot out w d src dst
  match ← src.observe hit.left, ← dst.observe hit.right with
  | .normal s left, .normal t right =>
    let some ⟨same⟩ := StateMatch.state s (t.put q #[] #[]) | throw "initializer checkpoint differs"
    return .completed ⟨s, t, left, right, same⟩
  | .stopped stage c s left, .stopped stage' c' t right =>
    if eq : stage = stage' ∧ c = c' then
      let some ⟨same⟩ := StateMatch.state s (t.put q #[] #[]) | throw "initializer stopped states differ"
      let some ⟨snap⟩ := snapshot? t c.root q | throw "initializer private row reaches a stop observation"
      return .stopped ⟨stage, c, s, t, left, eq.1.symm ▸ eq.2.symm ▸ right, same, same.symm ▸ snap⟩
    else throw "initializer stop phase or raw cause differs"
  | _, _ => throw "initializer outcomes differ"

end Debundle.Checker.InitializerStartup

end
