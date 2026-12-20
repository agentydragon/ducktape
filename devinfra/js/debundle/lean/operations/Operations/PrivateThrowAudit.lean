module

public import Operations.PrivateThrowEntry
public import Operations.SharedPrefix
public import Operations.Machine.Prefix
public import EsmSplit.CoreJS.VisibleFrameCheck
public import EsmSplit.CoreJS.Equivalence.SuspendingEquivalence

public section

namespace EsmSplit.Approaches.Operations.PrivateThrow
open CoreJS CoreJS.LinkedBehavior CoreJS.LinkedBehavior.JobObservation

/-- Evidence refers to the exact returned states, including pending work. -/
structure Paired (a b : Res w Unit) : Prop where
  observed : ∃ v s t, a = .throw v s ∧ b = .throw v t ∧ snapshot s v = snapshot t v

theorem ExitFrame.paired (frame : ExitFrame v s t) : Paired (.throw v s) (.throw v t) := by
  obtain ⟨_, h, hv⟩ := frame
  exact ⟨v, s, t, rfl, rfl, h.snapshot_eq hv⟩

/-- Fresh links install the same display and host state in each world.
A checked prefix must account for every other field of the reached state. -/
private theorem ExitFrame.atEntry {s t : State World.probe} (frame : ExitFrame v s t)
    (w : World) (d : Display) : ExitFrame v (linkState w d s) (linkState w d t) := by
  obtain ⟨A, h, hv⟩ := frame
  refine ⟨A, ⟨?_, h.out, rfl, rfl, h.handed, ?_, ?_, ?_, h.objs, h.cells⟩, hv⟩
  · simp only [linkState, h.world]
  · simp [linkState]
  · simp [linkState]
  · intro a b ha edge
    apply h.closed a b ha
    cases edge with
    | obj found mem => exact .obj found mem
    | cell found mem => exact .cell found mem

private theorem Rows.atEntry {s : State World.probe} (rows : Rows s us vs) (w : World) (d : Display) :
    Rows (linkState w d s) us vs := by
  cases rows with
  | swap thrown written bound fresh frame target =>
    exact .swap thrown written bound fresh (frame.atEntry w d) target

private theorem machineStop {arg : Expr} (hit : arg.literalValue? = some v)
    (t : State w) (i k : Nat) (reader : Env) :
    inRegion i (Machine.execStmt (k+4) reader (.throw arg)) t = .throw v {t with region := i+1} := by
  have stop : Machine.execStmt (k+4) reader (.throw arg) {t with region := i+1} =
      .throw v {t with region := i+1} := by
    change ((Machine.run (k+3) (.expr reader arg, [.throwStmt]) >>= Machine.Ret.flow?) _) = _
    rw [Machine.literalStep hit]
    rfl
  rw [inRegion_result, stop]

/-- The same row certificate applies under pending jobs. No entry-world
transport or empty-queue premise is involved in this machine result. -/
theorem Rows.machineFrom {s : State w} (h : Rows s us vs) (k : Nat) :
    Paired (Machine.runUnits (k+4) us s) (Machine.runUnits (k+4) vs s) := by
  cases h with
  | @swap i j arg rhs name v x reader writer c vs thrown written bound _ frame target =>
    rw [← target.runs w (k+2)]
    have write := SharedPrefix.literalWrite (s := s) (id := j) (kind := .const)
      (by decide) bound written (k+2)
    rw [ite_eq_right (by omega)] at write
    simp only [Machine.runUnits, M.bind_apply, machineStop thrown, write]
    exact frame.paired

theorem Rows.machine (h : Rows s us vs) (w : World) (d : Display) (k : Nat) :
    Paired (Machine.runUnits (k+4) us (linkState w d s)) (Machine.runUnits (k+4) vs (linkState w d s)) :=
  (h.atEntry w d).machineFrom k

/-- Three ticks suffice to reach the throw frame or the declaration
frame, but neither row can terminate before its fourth tick. Monotonicity
covers the shorter budgets even if the target has different linked scopes. -/
private theorem Rows.short {s : State w} (h : Rows s us vs) {n : Nat} (short : n ≤ 3) :
    Machine.runUnits n us s = .fuel ∧ Machine.runUnits n vs s = .fuel := by
  have lower (xs : List LinkedUnit) (hit : Machine.runUnits 3 xs s = .fuel) :
      Machine.runUnits n xs s = .fuel :=
    (Machine.Suspending.runUnits_le short xs s).elim id (·.trans hit)
  cases h with
  | @swap i j arg rhs name v x reader writer c vs thrown written bound _ frame target =>
    apply And.intro <;> apply lower
    · have step : Machine.execStmt 3 reader (.throw arg) {s with region := i+1} = .fuel := by
        change ((Machine.run (1+1) (.expr reader arg, [.throwStmt]) >>= Machine.Ret.flow?) _) = _
        rw [Machine.literalStep thrown]
        rfl
      simp only [Machine.runUnits, M.bind_apply, inRegion_result, step]
    · rw [← target.runs w 1]
      have write := SharedPrefix.literalWrite (s := s) (id := j) (kind := .const)
        (by decide) bound written 1
      simp only [Machine.runUnits, M.bind_apply, write]
      rfl

theorem Checked.endingsAt {pair : CheckedProbePair p q} (h : Checked pair)
    (w : World) (d : Display) (n : Nat) :
    Machine.Suspending.EndingsAt (Machine.runProgram w d n p) (Machine.runProgram w d n q) := by
  apply Machine.Suspending.EndingsAt.of_units (pair.before.forWorld w d) (pair.after.forWorld w d)
  change Machine.Suspending.EndingsAt (Machine.runUnits n (unitsOf pair.before.linked) (linkState w d pair.before.ready))
    (Machine.runUnits n (unitsOf pair.after.linked) (linkState w d pair.after.ready))
  rw [← h.initial]
  by_cases short : n ≤ 3
  · obtain ⟨a, b⟩ := ((h.rows.atEntry w d).short short)
    rw [a, b]
    exact .refl _
  · obtain ⟨k, rfl⟩ : ∃ k, n = k+4 := ⟨n-4, by omega⟩
    obtain ⟨_, _, _, a, b, same⟩ := h.rows.machine w d k
    rw [a, b]
    exact .thrown same

/-- The preview keeps entry export identity alongside both normal and
user-throw observations in every admitted world. -/
theorem Checked.endings {pair : CheckedProbePair p q} (h : Checked pair) (ps : List HostPromise) :
    SameExports p q ∧ Machine.Suspending.Equivalent .endings (HostPromise.Worlds ps) p q :=
  ⟨h.exports, Machine.Suspending.Equivalent.of_endingsAt fun w _ d n => h.endingsAt w d n⟩

/-- Lift the framed exits through both checked links. Abrupt completion skips the
checkpoint, so its pending jobs are observed in the state that actually threw. -/
theorem Checked.exits {pair : CheckedProbePair p q} (h : Checked pair) (w : World) (d : Display) :
    ∃ v s t, Machine.Suspending.Ends w d p (.throw v s) ∧
      Machine.Suspending.Ends w d q (.throw v t) ∧ snapshot s v = snapshot t v := by
  obtain ⟨v,s,t,left,right,same⟩ := h.rows.machine w d 0
  refine ⟨v,s,t, ⟨4, ?_, by simp⟩, ⟨4, ?_, by simp⟩, same⟩
  · simp only [Machine.runProgram, M.bind_apply, link_from_probe pair.before w d, left]
  · simp only [Machine.runProgram, M.bind_apply, link_from_probe pair.after w d, ← h.initial, right]

theorem Checked.equivalent {pair : CheckedProbePair p q} (h : Checked pair) (ps : List HostPromise) :
    Machine.Suspending.Equivalent .upToStop (HostPromise.Worlds ps) p q := by
  apply (h.endings ps).2.withStop
  intro w _ d obs
  obtain ⟨_,_,_,left,right,same⟩ := h.exits w d
  rw [Machine.Suspending.reaches_iff left, Machine.Suspending.reaches_iff right]
  simp only [Observes, same]

private instance : DecidableEq World.probe.σ := inferInstanceAs (DecidableEq Unit)

/-- A checked initializer can take longer than the throw. Compare the
two terminal observations at sufficient fuel, without requiring the
short runs to line up. -/
theorem pairedEquivalent (pair : CheckedProbePair p q) (ps : List HostPromise) (k : Nat)
    (runs : ∀ w d, Paired (Machine.runUnits k (unitsOf pair.before.linked) (linkState w d pair.before.ready))
      (Machine.runUnits k (unitsOf pair.after.linked) (linkState w d pair.after.ready))) :
    Machine.Suspending.Equivalent .upToStop (HostPromise.Worlds ps) p q := by
  have exits (w : World) (d : Display) :
      ∃ v s t, Machine.Suspending.Ends w d p (.throw v s) ∧
        Machine.Suspending.Ends w d q (.throw v t) ∧ snapshot s v = snapshot t v := by
    obtain ⟨v,s,t,left,right,same⟩ := runs w d
    refine ⟨v,s,t, ⟨k, ?_, by simp⟩, ⟨k, ?_, by simp⟩, same⟩
    · simp only [Machine.runProgram, M.bind_apply, link_from_probe pair.before w d, left]
    · simp only [Machine.runProgram, M.bind_apply, link_from_probe pair.after w d, right]
  constructor
  · intro w _ d t
    obtain ⟨_,_,_,l,r,_⟩ := exits w d
    exact iff_of_false (fun h => by cases l.unique h) (fun h => by cases r.unique h)
  · intro exit w _ d obs
    obtain ⟨_,_,_,l,r,same⟩ := exits w d
    rw [Machine.Suspending.reaches_iff l, Machine.Suspending.reaches_iff r]
    simp only [Observes, same]

/-- Run the moved initializer in its own environment. Only accept a
literal throw when the actual allocation and write stay private. -/
def prefix? (pair : CheckedProbePair p q) (ps : List HostPromise) (steps : Option (List Nat)) :
    Option (PLift (Machine.Suspending.Equivalent .upToStop (HostPromise.Worlds ps) p q)) := do
  guard (steps == some [0])
  let ⟨initial⟩ ← StateMatch.probe pair.before.ready pair.after.ready
  match left : unitsOf pair.before.linked with
  | [(i,.throw arg,reader),u] =>
    let ⟨v,thrown⟩ ← arg.literalValue?.attach
    let ⟨target⟩ ← (MachineExchange.checkOrdered [u,(i,.throw arg,reader)] (unitsOf pair.after.linked)).toOption
    let init ← MachinePrefix.ordinary? false pair.before.ready u
    let ⟨frame⟩ ← (VisibleFrame.check (fun n => n.addr.region == globalObject.region) [] [v]
      {pair.before.ready with region := i+1} {init.next with region := i+1}).toOption
    have hidden : ExitFrame v {pair.before.ready with region := i+1} {init.next with region := i+1} :=
      ⟨_, frame.toVisibleFrame, frame.values v (by simp)⟩
    return ⟨by
      apply pairedEquivalent pair ps (init.threshold+4)
      intro w d
      rw [left, ← initial, ← target.runs w (init.threshold+2)]
      have moved := init.run (init.threshold+4) w trivial d
      rw [ite_eq_right (by omega)] at moved
      simp only [Machine.runUnits, M.bind_apply, machineStop thrown, moved]
      exact (hidden.atEntry w d).paired⟩
  | _ => none

end EsmSplit.Approaches.Operations.PrivateThrow
end
