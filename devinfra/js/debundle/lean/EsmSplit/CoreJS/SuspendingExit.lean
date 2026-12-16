module

public import EsmSplit.CoreJS.JobObservation
public import EsmSplit.CoreJS.SuspendingEquivalence

@[expose] public section

namespace CoreJS.Machine.Suspending

open LinkedBehavior LinkedBehavior.JobObservation

variable {worlds : World → Prop} {p q : Program} {w : World} {d : Display}

/-- With an empty FIFO, a user throw exposes the value, output, host
state and reachable heap of the same production run. -/
theorem user_empty {v : Val} {out world view} :
    Reaches w d p (.user v) ⟨out, world, view, #[], fun _ => none⟩ ↔
      v.engineError = false ∧ ∃ n t, runProgram true w d n p = .throw v t ∧
        t.out = out ∧ t.world = world ∧ t.jobs = #[] ∧ View t v = view := by
  rw [reaches_iff_run]
  constructor
  · rintro ⟨n, seen⟩
    cases run : runProgram true w d n p with
    | throw x t =>
      rw [run] at seen
      simp only [Observes, snapshot_empty] at seen
      split at seen
      · cases seen.1
      · rename_i user
        cases seen.1
        exact ⟨Bool.eq_false_iff.mpr user, n, t, run, seen.2⟩
    | _ => simp [run, Observes] at seen
  · rintro ⟨user, n, t, run, effects⟩
    exact ⟨n, by rw [run]; exact ⟨by simp [user], snapshot_empty.mpr effects⟩⟩

/-- A normal production run has drained the FIFO. Abrupt exits can leave
jobs behind, whether they happen during initialization or in the drain. -/
def EmptyAtExit (worlds : World → Prop) (p : Program) : Prop :=
  ∀ w, worlds w → ∀ d n, match runProgram true w d n p with
    | .throw _ t | .unknown _ t => t.jobs = #[]
    | _ => True

/-- The model-stop branch of `Res.StopsWith` does not inspect pending
jobs. Recover it only when the machine has left no pending work. -/
theorem stop_empty (empty : EmptyAtExit worlds p) (hw : worlds w) {out world view} :
    Reaches w d p .stop ⟨out, world, view, #[], fun _ => none⟩ ↔
      ∃ n, (runProgram true w d n p).StopsWith out world view := by
  rw [reaches_iff_run]
  apply exists_congr
  intro n
  apply JobObservation.stop_empty (point := .completed)
  intro why s hit
  have done := empty w hw d n
  rwa [hit] at done

private theorem canonical (empty : EmptyAtExit worlds p) (hw : worlds w)
    {exit} {obs : Snapshot w} (seen : Reaches w d p exit obs) :
    obs = ⟨obs.out, obs.world, obs.visible, #[], fun _ => none⟩ := by
  obtain ⟨n, hit⟩ := reaches_iff_run.mp seen
  have done := empty w hw d n
  cases run : runProgram true w d n p <;> simp only [run, Observes] at hit done
  all_goals first | contradiction | rw [← hit.2]; exact snapshot_empty.mpr ⟨rfl, rfl, done, rfl⟩

/-- If both programs have empty queues on abrupt exits, their full
up-to-stop comparison reduces to the synchronous views above. Normal
completion still compares the entire post-drain state. -/
theorem equivalent_of_empty (left : EmptyAtExit worlds p) (right : EmptyAtExit worlds q) :
    Equivalent .upToStop worlds p q ↔ SameNormal worlds p q ∧
      ∀ w, worlds w → ∀ d exit out world view,
        (Reaches w d p exit ⟨out, world, view, #[], fun _ => none⟩ ↔
         Reaches w d q exit ⟨out, world, view, #[], fun _ => none⟩) := by
  refine ⟨fun h => ⟨h.1, fun w hw d exit _ _ _ => h.2 exit w hw d _⟩, ?_⟩
  rintro ⟨normal, same⟩
  refine ⟨normal, ?_⟩
  intro exit w hw d obs
  constructor
  · intro seen
    have shape := canonical left hw seen
    rw [shape] at seen ⊢
    exact (same w hw d exit _ _ _).mp seen
  · intro seen
    have shape := canonical right hw seen
    rw [shape] at seen ⊢
    exact (same w hw d exit _ _ _).mpr seen

end CoreJS.Machine.Suspending

end
