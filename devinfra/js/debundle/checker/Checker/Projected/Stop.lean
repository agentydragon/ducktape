module

public import Checker.SharedPrefix
public import EsmSplit.CoreJS.VisibleFrameCheck
public import EsmSplit.CoreJS.Equivalence.SuspendingEquivalence

public section

namespace Debundle.Checker.HostRotation
open CoreJS CoreJS.LinkedBehavior CoreJS.LinkedBehavior.JobObservation

variable {w : World} {a b : Res w Unit}

/-- Compare every visible exit, retaining the complete state when a
continuation can run. This makes no demand on exhausted budgets. -/
structure SameAt (a b : Res w Unit) : Prop where
  normal : ∀ t, a = .ok () t ↔ b = .ok () t
  visible : ∀ exit obs, Observes a exit obs ↔ Observes b exit obs

theorem SameAt.refl (a : Res w Unit) : SameAt a a :=
  ⟨fun _ => Iff.rfl,fun _ _ => Iff.rfl⟩

theorem SameAt.bind (h : SameAt a b) (k : Unit → M w Unit) : SameAt (a.bindM k) (b.bindM k) := by
  cases a with
  | ok _ t =>
    rw [(h.normal t).mp rfl]
    exact .refl _
  | _ =>
    cases b with
    | ok _ t => cases (h.normal t).mpr rfl
    | _ => exact h

/-- A visible exit must account for all reachable and queued roots in
both final states. No equality of private storage is required. -/
inductive ExitFrame (v : Val) (s t : State w) : Prop where
  | intro (A : HeapNode → Prop) (frame : VisibleFrame A s t) (value : SafeVal A v)

/-- Fresh links install the same display and host state in each world.
A checked prefix must account for every other field of the reached state. -/
theorem ExitFrame.atEntry {s t : State World.probe} (frame : ExitFrame v s t)
    (w : World) (d : Display) : ExitFrame v (linkState w d s) (linkState w d t) := by
  obtain ⟨A, h, hv⟩ := frame
  refine ⟨A, ⟨?_, h.out, rfl, rfl, h.realm, h.handed, ?_, ?_, ?_, h.objs, h.cells⟩, hv⟩
  · simp only [linkState, h.world]
  · simp [linkState]
  · simp [linkState]
  · intro a b ha edge
    apply h.closed a b ha
    cases edge with
    | obj found mem => exact .obj found mem
    | cell found mem => exact .cell found mem

private theorem machineStop {arg : Expr} (hit : arg.literalValue? = some v)
    (t : State w) (i k : Nat) (reader : Env) :
    inRegion i (Machine.execStmt (k+4) reader (.throw arg)) t = .throw v {t with region := i+1} := by
  have stop : Machine.execStmt (k+4) reader (.throw arg) {t with region := i+1} =
      .throw v {t with region := i+1} := by
    change ((Machine.run (k+3) (.expr reader arg, [.throwStmt]) >>= Machine.Ret.flow?) _) = _
    rw [Machine.literalStep hit]
    rfl
  rw [inRegion_result, stop]

theorem SameAt.ofThrow {v : Val} {s t : State w} (frame : ExitFrame v s t) :
    SameAt (.throw v s : Res w Unit) (.throw v t) := by
  obtain ⟨_, h, hv⟩ := frame
  exact ⟨fun _ => by simp, fun _ _ => by simp only [Observes, h.snapshot_eq hv]⟩

/-- A literal throw ends the module body in every engine, so the rest of
the schedule never runs. A model stop does not: the engine may continue
past an operation the model cannot answer. -/
structure Terminal (us : List LinkedUnit) where
  value : Val
  region : Nat
  run : ∀ {w} (s : State w) n, 4 ≤ n →
    Machine.runUnits n us s = .throw value {s with region}

/-- This is a single machine step. It does not constrain the lengths or
operations of the already evaluated prefix or the unreachable tail. -/
def terminal? : (us : List LinkedUnit) → Option (Terminal us)
  | (i, .throw arg, reader) :: _ => do
    let ⟨v, hit⟩ ← arg.literalValue?.attach
    return ⟨v, i+1, by
      intro w s n enough
      obtain ⟨k, rfl⟩ : ∃ k, n = k+4 := ⟨n-4, by omega⟩
      simp only [Machine.runUnits, M.bind_apply, machineStop hit]⟩
  | _ => none

private instance : DecidableEq World.probe.σ := inferInstanceAs (DecidableEq Unit)

def compareTerminal? (s t : State World.probe) (xs ys : List LinkedUnit) :
    Option (PLift (∀ w d n, 4 ≤ n → SameAt (Machine.runUnits n xs (linkState w d s))
      (Machine.runUnits n ys (linkState w d t)))) := do
  let l ← terminal? xs
  let r ← terminal? ys
  let .isTrue same := decEq l.value r.value | none
  let ⟨frame⟩ ← (VisibleFrame.check (fun n => n.addr.region == 0) (fun _ zero => by simp [zero]) [] [l.value]
    {s with region := l.region} {t with region := r.region}).toOption
  have hidden : ExitFrame l.value {s with region := l.region} {t with region := r.region} :=
    ⟨_, frame.toVisibleFrame, frame.values l.value (by simp)⟩
  return ⟨by
    intro w d n enough
    rw [l.run _ n enough, r.run _ n enough, ← same]
    exact .ofThrow (hidden.atEntry w d)⟩

end Debundle.Checker.HostRotation
end
