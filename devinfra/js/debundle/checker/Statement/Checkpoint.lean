module

public import CoreJS.Machine.Basic
public import CoreJS.State.Transition
public import CoreJS.Fuel.Suspending

@[expose] public section

namespace Debundle.Checker

open CoreJS

/-- Machine checkpoint immediately before the FIFO drain. A throw keeps the
pending queue; no handler is run by a read of this checkpoint. -/
def beforeJobs (w : World) (d : Display) (fuel : Nat) (p : Program) : Res w Unit :=
  (do
    let linked ← link p
    Machine.runUnits fuel (unitsOf linked)) (initialState w p.regions d)

/-- Startup ends with `r`, before any queued job, once the step bound is large enough. -/
def StartupEnds (w : World) (d : Display) (p : Program) (r : Res w Unit) : Prop :=
  ∃ n, beforeJobs w d n p = r ∧ r ≠ .fuel

theorem beforeJobs_mono {w : World} {d : Display} {p : Program} {n m : Nat} {r : Res w Unit}
    (ran : beforeJobs w d n p = r) (nf : r ≠ .fuel) (le : n ≤ m) : beforeJobs w d m p = r := by
  have more : (beforeJobs w d n p).le (beforeJobs w d m p) :=
    M.le_bind (M.le_refl (link p)) (fun linked => Machine.Suspending.runUnits_le le (unitsOf linked)) (initialState w p.regions d)
  exact (more.resolve_left fun e => nf (ran.symm.trans e)).symm.trans ran

namespace MachineCheckpoint

variable {w : World} {d : Display} {fuel : Nat} {p q : Program} {s t : State w} {error : Option Val}

/-- Factor the suspending machine at the end of module evaluation. Only
a normal return supplies a state to the production FIFO drain. -/
theorem finish (w : World) (d : Display) (fuel : Nat) (p : Program) :
    Machine.runProgram w d fuel p =
      (beforeJobs w d fuel p).bindM (fun _ => Machine.drainJobs fuel fuel) := by
  simp only [Machine.runProgram, beforeJobs, M.bind_apply]
  cases link p (initialState w p.regions d) <;> rfl

/-- The jobs start from equal states, so whole runs end alike as well, stops included. -/
theorem transfer (same : ∀ r, StartupEnds w d p r → StartupEnds w d q r) {r : Res w Unit}
    (ends : Machine.Suspending.Ends w d p r) : Machine.Suspending.Ends w d q r := by
  obtain ⟨n, ran, nf⟩ := ends
  rw [finish] at ran
  cases start : beforeJobs w d n p with
  | fuel => rw [start] at ran; exact (nf ran.symm).elim
  | ok a s =>
    obtain ⟨m, other, _⟩ := same _ ⟨n, start, nofun⟩
    rw [start] at ran
    refine ⟨max n m, ?_, nf⟩
    rw [finish, beforeJobs_mono other nofun (Nat.le_max_right n m)]
    have le := Nat.le_max_left n m
    exact ((Machine.Suspending.drainJobs_le le le s).resolve_left fun e => nf (ran.symm.trans e)).symm.trans ran
  | _ =>
    obtain ⟨m, other, _⟩ := same _ ⟨n, start, nofun⟩
    rw [start] at ran
    exact ⟨m, by rw [finish, other]; exact ran, nf⟩

end MachineCheckpoint

end Debundle.Checker

end
