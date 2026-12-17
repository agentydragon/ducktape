module

public import Operations.PrivateThrow
public import Operations.SharedPrefix
public import EsmSplit.CoreJS.CapturedRun
public import EsmSplit.CoreJS.ThrowEquivalent

public section

namespace EsmSplit.Approaches.Operations.PrivateThrow
open CoreJS CoreJS.LinkedBehavior CoreJS.LinkedBehavior.JobObservation

private theorem noView {s : State w} (empty : s.world.handed = #[]) (msg : JSString) :
    View s (.str msg) = fun _ => none := by
  have absent {node} (ex : Exposed s (.str msg) node) : False := by
    induction ex with
    | handed mem => simp [empty] at mem
    | thrown mem => simp [Val.nodes] at mem
    | edge _ _ ih => exact ih
  funext node
  exact ite_eq_right absent

/-- The private binding can differ at exit; the output, host state, job
queue and both reachable views must agree. -/
structure Paired (a b : Res w Unit) : Prop where
  observed : ∃ msg s t, a = .throw (.str msg) s ∧ b = .throw (.str msg) t ∧
    snapshot s (.str msg) = snapshot t (.str msg)

private theorem pair (s : State w) (empty : s.world.handed = #[]) (jobs : s.jobs = #[])
    (msg : JSString) (i : Nat) (c : Addr) (v : Bool) :
    Paired (.throw (.str msg) {s with region := i+1})
      (.throw (.str msg) {s.assign c (.bool v) with region := i+1}) := by
  refine ⟨msg, _, _, rfl, rfl, ?_⟩
  simp only [snapshot, noView (s := {s with region := i+1}) empty,
    noView (s := {s.assign c (.bool v) with region := i+1}) empty,
    retainedView_empty (s := {s with region := i+1}) jobs,
    retainedView_empty (s := {s.assign c (.bool v) with region := i+1}) jobs]
  rfl

theorem Rows.machine (h : Rows s us vs) (w : World) (d : Display) (k : Nat) :
    Paired (Machine.runUnits (k+4) us (linkState w d s)) (Machine.runUnits (k+4) vs (linkState w d s)) := by
  cases h with
  | @swap i j msg name v reader writer c vs bound _ roots target =>
    rw [← target.runs w (k+2)]
    let start := linkState w d s
    have write := SharedPrefix.literalWrite (s := start) (id := j) (kind := .const) (e := .bool v)
      (by decide) bound rfl (k+2)
    rw [ite_eq_right (by omega)] at write
    have stop (t : State w) : inRegion i (Machine.execStmt (k+4) reader (.throw (.str msg))) t =
        .throw (.str msg) {t with region := i+1} := by rfl
    simp only [Machine.runUnits, M.bind_apply, stop, write, start]
    exact pair start roots rfl msg i c v

private theorem Rows.runs (h : Rows s us vs) (w : World) (d : Display) (k : Nat) :
    Paired (runUnits (k+2) us (linkState w d s)) (runUnits (k+2) vs (linkState w d s)) := by
  cases h with
  | @swap i j msg name v reader writer c vs bound _ roots target =>
    rw [← runUnits_same (k+2) target.same]
    let start := linkState w d s
    have write : runUnit (k+2) writer j (.decl .const name (.bool v)) start =
        .ok .normal {start.assign c (.bool v) with region := 0} := by
      simp only [runUnit, inRegion_result, execStmt, evalExpr, pure_bind, initVar, bound]
      rfl
    have stop (t : State w) : runUnit (k+2) reader i (.throw (.str msg)) t =
        .throw (.str msg) {t with region := i+1} := by rfl
    simp only [runUnits, M.bind_apply, write, stop, start]
    exact pair start roots rfl msg i c v

theorem Checked.holds {pair : CheckedProbePair p q} (h : Checked pair) (ps : List HostPromise) :
    Strength.upToStop.Holds (HostPromise.Worlds ps) p q := by
  have bridge (w : World) (d : Display) (Q : Res w Unit → Prop) (noFuel : ¬ Q .fuel)
      (congr : ∀ {a b}, Paired a b → (Q a ↔ Q b)) :
      (∃ n, Q (runProgram w d n p)) ↔ ∃ n, Q (runProgram w d n q) := by
    apply observations_iff_of_agree_above 2 Q noFuel
    intro n enough
    obtain ⟨k,rfl⟩ : ∃ k, n = k+2 := ⟨n-2, by omega⟩
    rw [run_after_link _ (pair.before.forWorld w d), run_after_link _ (pair.after.forWorld w d)]
    change Q (runUnits _ _ (linkState w d pair.before.ready)) ↔ Q (runUnits _ _ (linkState w d pair.after.ready))
    rw [← h.initial]
    exact congr (h.rows.runs w d k)
  refine ⟨⟨?_,?_⟩,?_⟩
  · intro w _ d final
    apply bridge w d (fun r => r = .ok () final ∧ Res.ok () final ≠ .fuel) (by simp)
    rintro _ _ ⟨msg,s,t,rfl,rfl,_⟩
    simp
  · intro w _ d v out world view
    apply and_congr_right
    intro _
    apply bridge w d (fun r => r.ThrowsWith v out world view) (by simp [Res.ThrowsWith])
    rintro _ _ ⟨msg,s,t,rfl,rfl,same⟩
    by_cases eq : v = .str msg
    · subst v
      simpa [Res.ThrowsWith, ← snapshot_empty] using
        (show (snapshot s (.str msg) = ⟨out,world,view,#[],fun _ => none⟩) ↔
          (snapshot t (.str msg) = ⟨out,world,view,#[],fun _ => none⟩) by rw [same])
    · simp [Res.ThrowsWith, Ne.symm eq]
  · intro w _ d out world view
    apply bridge w d (fun r => r.StopsWith out world view) (by simp [Res.StopsWith])
    rintro _ _ ⟨msg,s,t,rfl,rfl,_⟩
    simp [Res.StopsWith]

end EsmSplit.Approaches.Operations.PrivateThrow
end
