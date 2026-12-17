module

public import EsmSplit.CoreJS.Eval
public import EsmSplit.CoreJS.StateImage

@[expose] public section

/-!
# CoreJS: generic laws for executing linked schedules

A schedule is a list of linked units. This module describes each unit's
successful step and lifts commutation of individual steps to a reorder
of the schedule. The caller supplies the invariant and its preservation.
-/

namespace CoreJS

variable {W : World}

/-- The units of a list execute in order, propagating any abrupt result from the prefix. -/
theorem runUnits_append (fuel : Nat) (pre suffix : List LinkedUnit) :
    (runUnits fuel (pre ++ suffix) : M W Unit) =
      (runUnits fuel pre >>= fun _ => runUnits fuel suffix) := by
  induction pre with
  | nil => rfl
  | cons unit rest ih =>
    obtain ⟨id, stmt, env⟩ := unit
    simp only [List.cons_append, runUnits, ih, bind_assoc]

/-- Run one linked unit using its original identity and scope. -/
def unitStep (n : Nat) (u : LinkedUnit) : M W Flow :=
  runUnit n u.env u.id u.stmt

/-- At each fuel the unit either exhausts in every reachable state, or
completes after every eligible prefix. -/
def UniformUnit (start : (w : World) → Display → State w) (u : LinkedUnit)
    (eligible : List LinkedUnit → Prop := fun _ => True) : Prop :=
  ∀ w n,
    (∀ display pre (s : State w), runUnits n pre (start w display) = .ok () s →
      unitStep n u s = .fuel) ∨
    (∀ display pre (s : State w), runUnits n pre (start w display) = .ok () s →
      eligible pre → ∃ f t, unitStep n u s = .ok f t)

theorem runUnits_cons_apply (n : Nat) (u : LinkedUnit) (us : List LinkedUnit) (s : State W) :
    runUnits n (u :: us) s =
      match unitStep n u s with
      | .ok _ t => runUnits n us t
      | .throw v t => .throw v t
      | .unknown why t => .unknown why t
      | .fuel => .fuel
      | .violated promise => .violated promise := by
  unfold unitStep
  rw [show runUnits n (u :: us) s = (runUnit n u.env u.id u.stmt >>= fun _ => runUnits n us) s
    from rfl, M.bind_apply]
  cases runUnit n u.env u.id u.stmt s <;> rfl

/-- A successful schedule preserves any state invariant preserved by each of
its units. -/
theorem runUnits_preserve {P : State W → Prop} (n : Nat) (units : List LinkedUnit)
    (keep : ∀ u ∈ units, ∀ s t f, P s → unitStep n u s = .ok f t → P t)
    {s t : State W} (hs : P s) (run : runUnits n units s = .ok () t) : P t := by
  induction units generalizing s with
  | nil =>
    cases run
    exact hs
  | cons head tail ih =>
    obtain ⟨f, u, hr, rest⟩ := bind_ok run
    exact ih (fun z hz => keep z (List.mem_cons_of_mem _ hz))
      (keep head List.mem_cons_self _ _ _ hs hr) rest

theorem runUnits_img (n : Nat) :
    ∀ (us : List LinkedUnit) (X : State W → Prop) (s' : State W),
      (∃ s, X s ∧ runUnits n us s = .ok () s') ↔ us.foldl (fun X u => Img (unitStep n u) X) X s'
  | [], X, s' => by
    simp only [List.foldl]
    constructor
    · rintro ⟨s, hX, h⟩; cases h; exact hX
    · intro hX; exact ⟨s', hX, rfl⟩
  | u :: us, X, s' => by
    rw [List.foldl_cons, ← runUnits_img n us]
    obtain ⟨id, st, env⟩ := u
    simp only [unitStep]
    constructor
    · rintro ⟨s, hX, h⟩
      unfold runUnits at h
      obtain ⟨f, t, ht, h⟩ := bind_ok h
      exact ⟨t, ⟨s, f, hX, ht⟩, h⟩
    · rintro ⟨t, ⟨s, f, hX, ht⟩, h⟩
      refine ⟨s, hX, ?_⟩
      unfold runUnits
      rw [M.bind_apply, ht]
      exact h

/-- A unit can cross a block after a prefix establishes the condition for each successive swap. -/
theorem runUnits_pivot (n : Nat) (pre crossed suffix : List LinkedUnit) (pivot : LinkedUnit)
    (P : State W → Prop) (s s' : State W) (hprefix : ∀ t, runUnits n pre s = .ok () t → P t)
    (hkeep : ∀ u ∈ crossed, ∀ t t' f, P t → unitStep n u t = .ok f t' → P t')
    (hcomm :
      ∀ u ∈ crossed,
        CommuteOn P (unitStep n pivot) (unitStep n u) ∧
          CommuteOn P (unitStep n u) (unitStep n pivot)) :
    runUnits n (pre ++ [pivot] ++ crossed ++ suffix) s = .ok () s' ↔
      runUnits n (pre ++ crossed ++ [pivot] ++ suffix) s = .ok () s' := by
  let step (X : State W → Prop) (u : LinkedUnit) := Img (unitStep n u) X
  have hfold :
    ∀ (us : List LinkedUnit) (X : State W → Prop),
      (∀ t, X t → P t) →
        (∀ u ∈ us, ∀ t t' f, P t → unitStep n u t = .ok f t' → P t') →
        (∀ u ∈ us,
          CommuteOn P (unitStep n pivot) (unitStep n u) ∧
            CommuteOn P (unitStep n u) (unitStep n pivot)) →
        us.foldl step (step X pivot) = step (us.foldl step X) pivot := by
    intro us
    induction us with
    | nil =>
      intros; rfl
    | cons u us ih =>
      intro X hX hk hc
      obtain ⟨hab, hba⟩ := hc u List.mem_cons_self
      simp only [List.foldl_cons]
      rw [show step (step X pivot) u = step (step X u) pivot from img_comm_on hX hab hba]
      refine
        ih (step X u) ?_ (fun v hv => hk v (List.mem_cons_of_mem u hv)) fun v hv =>
          hc v (List.mem_cons_of_mem u hv)
      rintro t' ⟨t, f, ht, hrun⟩
      exact hk u List.mem_cons_self t t' f (hX t ht) hrun
  have hrun (us : List LinkedUnit) (t : State W) :
    runUnits n us s = .ok () t ↔ us.foldl step (· = s) t := by
    rw [← runUnits_img]
    exact ⟨fun h => ⟨s, rfl, h⟩, fun ⟨_, rfl, h⟩ => h⟩
  rw [hrun, hrun]
  simp only [List.foldl_append, List.foldl_cons, List.foldl_nil]
  rw [hfold crossed _ (fun t ht => hprefix t ((hrun pre t).2 ht)) hkeep hcomm]

end CoreJS

end
