module

public import Operations.SharedPrefix
public import EsmSplit.CoreJS.VisibleFrameCheck
public import EsmSplit.CoreJS.Equivalence.SuspendingEquivalence

public section

namespace EsmSplit.Approaches.Operations.HostRotation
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
  refine ⟨A, ⟨?_, h.out, rfl, rfl, h.handed, ?_, ?_, ?_, h.objs, h.cells⟩, hv⟩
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

/-- A terminal action consumes the rest of its schedule. Distinguish a
thrown undefined from an unresolved import, even though the snapshots
have the same root. -/
@[expose] def Stopped (value : Option Val) (s : State w) (result : Res w Unit) : Prop :=
  match value with
  | some v => result = .throw v s
  | none => ∃ why, result = .unknown why s

theorem Stopped.compare {value : Option Val} {s t : State w}
    (left : Stopped value s a) (right : Stopped value t b)
    (frame : ExitFrame (value.getD .undef) s t) : SameAt a b := by
  obtain ⟨_, h, hv⟩ := frame
  have seen := h.snapshot_eq hv
  cases value with
  | some v =>
    change a = .throw v s at left
    change b = .throw v t at right
    change snapshot s v = snapshot t v at seen
    rw [left, right]
    exact ⟨fun _ => by simp, fun _ _ => by simp only [Observes, seen]⟩
  | none =>
    obtain ⟨_, rfl⟩ := left
    obtain ⟨_, rfl⟩ := right
    change snapshot s .undef = snapshot t .undef at seen
    exact ⟨fun _ => by simp, fun _ _ => by simp only [Observes, seen]⟩

structure Terminal (us : List LinkedUnit) where
  value : Option Val
  region : Nat
  run : ∀ {w} (s : State w) n, 4 ≤ n →
    Stopped value {s with region} (Machine.runUnits n us s)

/-- These are single machine steps. Neither law constrains the lengths
or operations of the already evaluated prefix or the unreachable tail. -/
def terminal? : (us : List LinkedUnit) → Option (Terminal us)
  | (i, .throw arg, reader) :: _ => do
    let ⟨v, hit⟩ ← arg.literalValue?.attach
    return ⟨some v, i+1, by
      intro w s n enough
      obtain ⟨k, rfl⟩ : ∃ k, n = k+4 := ⟨n-4, by omega⟩
      simp only [Stopped, Machine.runUnits, M.bind_apply, machineStop hit]⟩
  | (i, .expr (.prim (.unresolvedImport path name) []), reader) :: tail =>
    some ⟨none, i+1, by
      intro w s n enough
      let us : List LinkedUnit := (i, .expr (.prim (.unresolvedImport path name) []), reader) :: tail
      have hit : ∃ why, Machine.runUnits 4 us s = .unknown why {s with region := i+1} := ⟨_, rfl⟩
      obtain ⟨why, hit⟩ := hit
      have more := Machine.Suspending.runUnits_le enough us s
      rw [hit] at more
      exact ⟨why, (more.resolve_left (by simp)).symm⟩⟩
  | _ => none

private instance : DecidableEq World.probe.σ := inferInstanceAs (DecidableEq Unit)

def compareTerminal? (s t : State World.probe) (xs ys : List LinkedUnit) :
    Option (PLift (∀ w d n, 4 ≤ n → SameAt (Machine.runUnits n xs (linkState w d s))
      (Machine.runUnits n ys (linkState w d t)))) := do
  let l ← terminal? xs
  let r ← terminal? ys
  let .isTrue same := decEq l.value r.value | none
  let v := l.value.getD .undef
  let ⟨frame⟩ ← (VisibleFrame.check (fun n => n.addr.region == globalObject.region) [] [v]
    {s with region := l.region} {t with region := r.region}).toOption
  have hidden : ExitFrame v {s with region := l.region} {t with region := r.region} :=
    ⟨_, frame.toVisibleFrame, frame.values v (by simp)⟩
  return ⟨by
    intro w d n enough
    have right := r.run (linkState w d t) n enough
    rw [← same] at right
    exact (l.run (linkState w d s) n enough).compare right (hidden.atEntry w d)⟩

end EsmSplit.Approaches.Operations.HostRotation
end
