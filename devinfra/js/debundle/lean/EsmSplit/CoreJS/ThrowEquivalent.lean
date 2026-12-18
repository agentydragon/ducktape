module

public import EsmSplit.CoreJS.AbruptRegion
public import EsmSplit.CoreJS.LinkWorld
public import EsmSplit.CoreJS.LinkedBehavior
public import EsmSplit.CoreJS.LinkedImage
public import EsmSplit.CoreJS.StepWindow
public import EsmSplit.CoreJS.Strength

@[expose] public section

/-! Uncaught exceptions as the host sees them: the thrown value, the output, the
world state, and the heap reachable from the handed objects and the thrown
value. Two programs are throw-equivalent when they can end with the
same such exceptions; with `NormalEquivalent` this gives `Preserves`, which is
closed under composition. A moved unit preserves throws when it completes
normally wherever it runs and the units it crosses ignore its region.

A run that ends `unknown` stops where the model has no semantics: nothing
after that point is modeled. An uncaught engine error (`Val.error`) ends the
same way: its message is model text, while engines print operand-specific
messages, so two such throws are never claimed equal. `Preserves` says nothing
about such runs.
`StopEquivalent` relates them demonically: both programs stop with the same
output, world state and handed heap, so they agree on every effect up to the
stop and nothing is claimed after it. `Strength` records which of these a
check established. -/

namespace CoreJS.LinkedBehavior

variable {W : World}

/-- A run of `units` ends with the uncaught `v`, after the output `out`, in
`world`, with no pending job and the reachable heap `view`. A job holds heap the
view does not root, so a throw with pending jobs is not observed. -/
def ThrowsAt (n : Nat) (units : List LinkedUnit) (s : State W) (v : Val) (out : Array String)
    (world : Host W) (view : HeapNode → Option (Obj ⊕ Binding)) : Prop :=
  (runUnits n units s).ThrowsWith v out world view

/-- The program ends with the uncaught `v`, after the output `out`, in `world`,
with no pending job and the reachable heap `view`, under presentation `display`. An uncaught
engine error is a stop (`StopsWith`), not a throw. -/
def ThrowsWith (w : World) (display : Display) (P : Program) (v : Val) (out : Array String) (world : Host w)
    (view : HeapNode → Option (Obj ⊕ Binding)) : Prop :=
  v.engineError = false ∧ ∃ n, (runProgram w display n P).ThrowsWith v out world view

/-- Both programs can end with the same uncaught exceptions, as the host sees them. A throw with
pending jobs is not observed (`ThrowsWith`). -/
def ThrowEquivalent (worlds : World → Prop) (source candidate : Program) : Prop :=
  ∀ w, worlds w → ∀ display v out (world : Host w) view,
    ThrowsWith w display source v out world view ↔ ThrowsWith w display candidate v out world view

/-- The same normal outcomes and the same uncaught exceptions. A run that ends `violated` broke a
promise the world declares (`World.sealed`); it is outside the declared promises, and neither
relation (nor `StopEquivalent`) constrains it. -/
def Preserves (worlds : World → Prop) (source candidate : Program) : Prop :=
  NormalEquivalent worlds source candidate ∧ ThrowEquivalent worlds source candidate

/-- The program stops (`Res.StopsWith`) after the output `out`, in `world`, with
the handed heap `view`, under presentation `display`. -/
def StopsWith (w : World) (display : Display) (P : Program) (out : Array String) (world : Host w)
    (view : HeapNode → Option (Obj ⊕ Binding)) : Prop :=
  ∃ n, (runProgram w display n P).StopsWith out world view

/-- A stop is a model stop or an uncaught engine error, each at some fuel. -/
theorem stopsWith_iff {w : World} {display : Display} {P : Program} {out : Array String} {world : Host w}
    {view : HeapNode → Option (Obj ⊕ Binding)} :
    StopsWith w display P out world view ↔
      (∃ n why t, runProgram w display n P = .unknown why t ∧ t.out = out ∧ t.world = world ∧
          View t .undef = view) ∨
        ∃ kind msg n t, runProgram w display n P = .throw (.error kind msg) t ∧ t.out = out ∧
          t.world = world ∧ t.jobs = #[] ∧ View t (.error kind msg) = view := by
  simp only [StopsWith, Res.stopsWith_iff, Res.UnknownWith, Res.ThrowsWith]
  constructor
  · rintro ⟨n, ⟨why, t, h⟩ | ⟨kind, msg, t, h⟩⟩
    · exact .inl ⟨n, why, t, h⟩
    · exact .inr ⟨kind, msg, n, t, h⟩
  · rintro (⟨n, why, t, h⟩ | ⟨kind, msg, n, t, h⟩)
    · exact ⟨n, .inl ⟨why, t, h⟩⟩
    · exact ⟨n, .inr ⟨kind, msg, t, h⟩⟩

/-- Both programs can stop with the same effects: the same output, world
state and heap reachable from the handed objects. Behavior after a stop is
not modeled and not compared. -/
def StopEquivalent (worlds : World → Prop) (source candidate : Program) : Prop :=
  ∀ w, worlds w → ∀ display out (world : Host w) view,
    StopsWith w display source out world view ↔ StopsWith w display candidate out world view

theorem Preserves.refl (worlds : World → Prop) (P : Program) : Preserves worlds P P :=
  ⟨fun _ _ _ _ => Iff.rfl, fun _ _ _ _ _ _ _ => Iff.rfl⟩

theorem Preserves.trans {worlds : World → Prop} {a b c : Program} (ab : Preserves worlds a b)
    (bc : Preserves worlds b c) : Preserves worlds a c :=
  ⟨fun w hw d final => (ab.1 w hw d final).trans (bc.1 w hw d final),
    fun w hw d v out world view => (ab.2 w hw d v out world view).trans (bc.2 w hw d v out world view)⟩

theorem Preserves.symm {worlds : World → Prop} {a b : Program} (ab : Preserves worlds a b) :
    Preserves worlds b a :=
  ⟨fun w hw d final => (ab.1 w hw d final).symm,
    fun w hw d v out world view => (ab.2 w hw d v out world view).symm⟩

/-- Equal runs at every bound preserve normal completions and uncaught throws. -/
theorem preserves_of_runs {worlds : World → Prop} {a b : Program}
    (runs : ScheduleEquivalent .allOutcomes worlds a b) :
    Preserves worlds a b := by
  refine ⟨ScheduleEquivalent.of_allOutcomes .normalCompletion runs, ?_⟩
  intro w hw display v out world view
  simp only [ThrowsWith, runs w hw display]

theorem StopEquivalent.refl (worlds : World → Prop) (P : Program) : StopEquivalent worlds P P :=
  fun _ _ _ _ _ _ => Iff.rfl

theorem StopEquivalent.trans {worlds : World → Prop} {a b c : Program}
    (ab : StopEquivalent worlds a b) (bc : StopEquivalent worlds b c) : StopEquivalent worlds a c :=
  fun w hw d out world view => (ab w hw d out world view).trans (bc w hw d out world view)

theorem StopEquivalent.symm {worlds : World → Prop} {a b : Program} (ab : StopEquivalent worlds a b) :
    StopEquivalent worlds b a :=
  fun w hw d out world view => (ab w hw d out world view).symm

theorem StopEquivalent.mono {worlds worlds' : World → Prop} {a b : Program}
    (h : StopEquivalent worlds a b) (sub : ∀ w, worlds' w → worlds w) : StopEquivalent worlds' a b :=
  fun w hw => h w (sub w hw)

/-- Equal runs at every bound stop with the same effects. -/
theorem stopEquivalent_of_runs {worlds : World → Prop} {a b : Program}
    (runs : ScheduleEquivalent .allOutcomes worlds a b) :
    StopEquivalent worlds a b := by
  intro w hw display out world view
  simp only [StopsWith, runs w hw display]

def Strength.Holds : Strength → (World → Prop) → Program → Program → Prop
  | .allOutcomes, worlds, a, b => ScheduleEquivalent .allOutcomes worlds a b
  | .upToStop, worlds, a, b => Preserves worlds a b ∧ StopEquivalent worlds a b
  | .endings, worlds, a, b => Preserves worlds a b

/-- Lift the three up-to-stop observations from the actual linked schedules.
The rows may have different private state, and only need agree above their bound. -/
theorem CheckedProbePair.upToStop_of_above (pair : CheckedProbePair p q)
    (initial : pair.before.ready = pair.after.ready) (bound : Nat) {worlds : World → Prop}
    (agree : ∀ w, worlds w → ∀ d k,
      let run := fun us => runUnits (k+bound) us (linkState w d pair.before.ready)
      let a := run (unitsOf pair.before.linked)
      let b := run (unitsOf pair.after.linked)
      (∀ t, a = .ok () t ↔ b = .ok () t) ∧
      (∀ v out host view, a.ThrowsWith v out host view ↔ b.ThrowsWith v out host view) ∧
      (∀ out host view, a.StopsWith out host view ↔ b.StopsWith out host view)) :
    Strength.upToStop.Holds worlds p q := by
  have bridge {w} (d : Display) (Q : Res w Unit → Prop) (noFuel : ¬ Q .fuel)
      (rows : ∀ k, let run := fun us => runUnits (k+bound) us (linkState w d pair.before.ready)
        Q (run (unitsOf pair.before.linked)) ↔ Q (run (unitsOf pair.after.linked))) :
      (∃ n, Q (runProgram w d n p)) ↔ ∃ n, Q (runProgram w d n q) := by
    apply observations_iff_of_agree_above bound Q noFuel
    intro n enough
    obtain ⟨k, rfl⟩ : ∃ k, n = k+bound := ⟨n-bound, by omega⟩
    rw [run_after_link _ (pair.before.forWorld w d), run_after_link _ (pair.after.forWorld w d)]
    simpa only [CheckedLink.forWorld, ← initial] using rows k
  refine ⟨⟨?_, ?_⟩, ?_⟩
  · intro w hw d t
    exact bridge d (fun r => r = .ok () t ∧ Res.ok () t ≠ .fuel) (by simp)
      fun k => and_congr_left fun _ => (agree w hw d k).1 t
  · intro w hw d v out host view
    exact and_congr_right fun _ => bridge d (fun r => r.ThrowsWith v out host view)
      (by simp [Res.ThrowsWith]) fun k => (agree w hw d k).2.1 v out host view
  · intro w hw d out host view
    exact bridge d (fun r => r.StopsWith out host view) (by simp [Res.StopsWith])
      fun k => (agree w hw d k).2.2 out host view

theorem Strength.Holds.preserves {s : Strength} {worlds : World → Prop} {a b : Program}
    (h : s.Holds worlds a b) : Preserves worlds a b := by
  cases s
  · exact preserves_of_runs h
  · exact h.1
  · exact h

/-- Weaken to the given strength. -/
theorem Strength.Holds.weaken {s : Strength} {worlds : World → Prop} {a b : Program}
    (h : s.Holds worlds a b) : ∀ t : Strength, (s.meet t).Holds worlds a b := by
  intro t
  cases s <;> cases t <;> simp only [Strength.meet, Strength.Holds] at h ⊢
  all_goals first
    | exact h
    | exact preserves_of_runs h
    | exact h.1
    | exact ⟨preserves_of_runs h, stopEquivalent_of_runs h⟩

theorem Strength.Holds.refl (s : Strength) (worlds : World → Prop) (P : Program) : s.Holds worlds P P := by
  cases s
  · exact fun _ _ _ _ => rfl
  · exact ⟨Preserves.refl worlds P, StopEquivalent.refl worlds P⟩
  · exact Preserves.refl worlds P

theorem Strength.Holds.symm {s : Strength} {worlds : World → Prop} {a b : Program}
    (h : s.Holds worlds a b) : s.Holds worlds b a := by
  cases s
  · exact fun w hw d n => (h w hw d n).symm
  · exact ⟨h.1.symm, h.2.symm⟩
  · exact Preserves.symm h

theorem Strength.Holds.trans_same {s : Strength} {worlds : World → Prop} {a b c : Program}
    (ab : s.Holds worlds a b) (bc : s.Holds worlds b c) : s.Holds worlds a c := by
  cases s with
  | allOutcomes => exact fun w hw d n => (ab w hw d n).trans (bc w hw d n)
  | upToStop => exact ⟨ab.1.trans bc.1, ab.2.trans bc.2⟩
  | endings => exact ab.trans bc

theorem Strength.Holds.trans {s t : Strength} {worlds : World → Prop} {a b c : Program}
    (ab : s.Holds worlds a b) (bc : t.Holds worlds b c) : (s.meet t).Holds worlds a c := by
  apply Strength.Holds.trans_same (ab.weaken t)
  rw [Strength.meet_comm]
  exact bc.weaken s

theorem Strength.Holds.mono {s : Strength} {worlds worlds' : World → Prop} {a b : Program}
    (h : s.Holds worlds a b) (sub : ∀ w, worlds' w → worlds w) : s.Holds worlds' a b := by
  cases s
  · exact fun w hw => h w (sub w hw)
  · exact ⟨⟨fun w hw => h.1.1 w (sub w hw), fun w hw => h.1.2 w (sub w hw)⟩, h.2.mono sub⟩
  · exact ⟨fun w hw => h.1 w (sub w hw), fun w hw => h.2 w (sub w hw)⟩

/-- A run of `a ++ b` throws in `a`, or completes `a` and throws in `b`. -/
theorem throwsAt_append {n : Nat} {a b : List LinkedUnit} {s : State W} {v : Val}
    {out : Array String} {world : Host W} {view : HeapNode → Option (Obj ⊕ Binding)} :
    ThrowsAt n (a ++ b) s v out world view ↔
      ThrowsAt n a s v out world view ∨
        ∃ t, runUnits n a s = .ok () t ∧ ThrowsAt n b t v out world view := by
  unfold ThrowsAt
  rw [runUnits_append]
  exact M.then_abrupt_iff (fun r => r.ThrowsWith v out world view) (by simp [Res.ThrowsWith]) s

/-- Normal endpoints account for observations in the suffix. Inside the
window the pivot completes on either side, so only the crossed block can
produce an abrupt observation. Each observer supplies its own hiding law. -/
private theorem pivot_abrupt (n r : Nat) (pre crossed suffix : List LinkedUnit) (pivot : LinkedUnit)
    (P : State W → Prop) (s : State W) (hprefix : ∀ t, runUnits n pre s = .ok () t → P t)
    (hkeep : ∀ u ∈ crossed, ∀ t t' f, P t → unitStep n u t = .ok f t' → P t')
    (hcomm :
      ∀ u ∈ crossed,
        CommuteOn P (unitStep n pivot) (unitStep n u) ∧
          CommuteOn P (unitStep n u) (unitStep n pivot))
    (completes : ∀ t, P t → ∃ f H C, unitStep n pivot t = .ok f (t.put r H C))
    (replace : ∀ u ∈ crossed, ∀ t, P t → ∀ H C,
      unitStep n u (t.put r H C) = (unitStep n u t).put r H C)
    (observe : Res W Unit → Prop) (noOk : ∀ t, ¬ observe (.ok () t))
    (hidden : ∀ t, P t → ∀ H C,
      observe ((runUnits n crossed t).put r H C) ↔ observe (runUnits n crossed t)) :
    observe (runUnits n (pre ++ crossed ++ [pivot] ++ suffix) s) ↔
      observe (runUnits n (pre ++ [pivot] ++ crossed ++ suffix) s) := by
  have append (a b : List LinkedUnit) (t : State W) :
      observe (runUnits n (a ++ b) t) ↔ observe (runUnits n a t) ∨
        ∃ u, runUnits n a t = .ok () u ∧ observe (runUnits n b u) := by
    rw [runUnits_append]
    exact M.then_abrupt_iff observe noOk t
  have same (t : State W) := runUnits_pivot n pre crossed [] pivot P s t hprefix hkeep hcomm
  simp only [List.append_nil] at same
  rw [append (pre ++ crossed ++ [pivot]) suffix, append (pre ++ [pivot] ++ crossed) suffix]
  refine or_congr ?_ (exists_congr fun t => and_congr_left fun _ => (same t).symm)
  rw [List.append_assoc pre crossed, List.append_assoc pre [pivot],
    append pre (crossed ++ [pivot]), append pre ([pivot] ++ crossed)]
  refine or_congr Iff.rfl (exists_congr fun t => and_congr_right fun reached => ?_)
  have ht := hprefix t reached
  obtain ⟨f, H, C, hp⟩ := completes t ht
  rw [append crossed [pivot]]
  simp only [List.singleton_append, runUnits_cons_apply n pivot crossed t, hp]
  have transport := StepWindow.put (runUnits n) (unitStep n) (fun _ _ => rfl) rfl crossed
    hkeep (fun u hu z hz => replace u hu z hz H C) t ht
  rw [transport, hidden t ht H C]
  refine ⟨?_, Or.inl⟩
  rintro (h | ⟨u, ran, observed⟩)
  · exact h
  · obtain ⟨_, _, _, done⟩ := completes u (runUnits_preserve n crossed hkeep ht ran)
    rw [runUnits_cons_apply, done] at observed
    exact (noOk _ observed).elim

/-- A unit that completes normally by replacing its region, moved across units
that ignore that region, ends with the same uncaught exceptions. -/
theorem runUnits_pivot_throw (n r : Nat) (pre crossed suffix : List LinkedUnit) (pivot : LinkedUnit)
    (P : State W → Prop) (s : State W) (hprefix : ∀ t, runUnits n pre s = .ok () t → P t)
    (hkeep : ∀ u ∈ crossed, ∀ t t' f, P t → unitStep n u t = .ok f t' → P t')
    (hcomm :
      ∀ u ∈ crossed,
        CommuteOn P (unitStep n pivot) (unitStep n u) ∧
          CommuteOn P (unitStep n u) (unitStep n pivot))
    (completes : ∀ t, P t → ∃ f H C, unitStep n pivot t = .ok f (t.put r H C))
    (replace : ∀ u ∈ crossed, ∀ t, P t → ∀ H C,
      unitStep n u (t.put r H C) = (unitStep n u t).put r H C)
    (hidden : ∀ t, P t → ∀ v t', runUnits n crossed t = .throw v t' → ∀ H C,
      View (t'.put r H C) v = View t' v)
    (v : Val) (out : Array String) (world : Host W) (view : HeapNode → Option (Obj ⊕ Binding)) :
    ThrowsAt n (pre ++ crossed ++ [pivot] ++ suffix) s v out world view ↔
      ThrowsAt n (pre ++ [pivot] ++ crossed ++ suffix) s v out world view := by
  apply pivot_abrupt n r pre crossed suffix pivot P s hprefix hkeep hcomm completes replace
    (fun result => result.ThrowsWith v out world view) (by simp [Res.ThrowsWith])
  intro t ht H C
  cases run : runUnits n crossed t with
  | throw x u =>
    by_cases eq : x = v
    · subst x
      simp [Res.ThrowsWith, Res.put, hidden t ht v u run H C]
      rfl
    · simp [Res.ThrowsWith, Res.put, eq]
  | _ => simp [Res.ThrowsWith, Res.put]

/-- A run of `units` stops after the output `out`, in `world`, with the handed
heap `view`. -/
def StopsAt (n : Nat) (units : List LinkedUnit) (s : State W) (out : Array String)
    (world : Host W) (view : HeapNode → Option (Obj ⊕ Binding)) : Prop :=
  (runUnits n units s).UnknownWith out world view

/-- A run of `a ++ b` stops in `a`, or completes `a` and stops in `b`. -/
theorem stopsAt_append {n : Nat} {a b : List LinkedUnit} {s : State W}
    {out : Array String} {world : Host W} {view : HeapNode → Option (Obj ⊕ Binding)} :
    StopsAt n (a ++ b) s out world view ↔
      StopsAt n a s out world view ∨ ∃ t, runUnits n a s = .ok () t ∧ StopsAt n b t out world view := by
  unfold StopsAt
  rw [runUnits_append]
  exact M.then_abrupt_iff (fun r => r.UnknownWith out world view) (by simp [Res.UnknownWith]) s

/-- A unit that completes normally by replacing its region, moved across units
that ignore that region, stops with the same effects: a crossed unit that
stops sees the region replaced, which the handed heap cannot reach. -/
theorem runUnits_pivot_stop (n r : Nat) (pre crossed suffix : List LinkedUnit) (pivot : LinkedUnit)
    (P : State W → Prop) (s : State W) (hprefix : ∀ t, runUnits n pre s = .ok () t → P t)
    (hkeep : ∀ u ∈ crossed, ∀ t t' f, P t → unitStep n u t = .ok f t' → P t')
    (hcomm :
      ∀ u ∈ crossed,
        CommuteOn P (unitStep n pivot) (unitStep n u) ∧
          CommuteOn P (unitStep n u) (unitStep n pivot))
    (completes : ∀ t, P t → ∃ f H C, unitStep n pivot t = .ok f (t.put r H C))
    (replace : ∀ u ∈ crossed, ∀ t, P t → ∀ H C,
      unitStep n u (t.put r H C) = (unitStep n u t).put r H C)
    (hidden : ∀ t, P t → ∀ why t', runUnits n crossed t = .unknown why t' → ∀ H C,
      View (t'.put r H C) .undef = View t' .undef)
    (out : Array String) (world : Host W) (view : HeapNode → Option (Obj ⊕ Binding)) :
    StopsAt n (pre ++ crossed ++ [pivot] ++ suffix) s out world view ↔
      StopsAt n (pre ++ [pivot] ++ crossed ++ suffix) s out world view := by
  apply pivot_abrupt n r pre crossed suffix pivot P s hprefix hkeep hcomm completes replace
    (fun result => result.UnknownWith out world view) (by simp [Res.UnknownWith])
  intro t ht H C
  cases run : runUnits n crossed t with
  | unknown why u =>
    simp [Res.UnknownWith, Res.put, and_assoc, hidden t ht why u run H C]
    rfl
  | _ => simp [Res.UnknownWith, Res.put]

end CoreJS.LinkedBehavior

end
