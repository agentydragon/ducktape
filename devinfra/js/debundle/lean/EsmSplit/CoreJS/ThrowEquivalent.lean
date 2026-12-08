import EsmSplit.CoreJS.LinkedBehavior
import EsmSplit.CoreJS.OpaqueFrame
import EsmSplit.CoreJS.Reachability

/-! Uncaught exceptions as the host sees them: the thrown value, the output, the
world state, and the heap reachable from the handed objects and the thrown
value. Two programs are throw-equivalent when they can end with the
same such exceptions; with `NormalEquivalent` this gives `Preserves`, which is
closed under composition. A moved unit preserves throws when it completes
normally wherever it runs and the units it crosses ignore its region.

A run that ends `unknown` stops where the model has no semantics: nothing
after that point is modeled. `Preserves` says nothing about such runs.
`StopEquivalent` relates them demonically: both programs stop with the same
output, world state and handed heap, so they agree on every effect up to the
stop and nothing is claimed after it. `Strength` records which of these a
check established. -/

namespace CoreJS.LinkedBehavior

variable {W : World}

/-- What a heap node holds. -/
def content (s : State W) : HeapNode → Option (Obj ⊕ Binding)
  | .obj a => (s.objAt a).map .inl
  | .cell a => (s.cellAt a).map .inr

/-- The nodes the host can reach after an uncaught `v`: the handed objects, the
thrown value, and everything they point to. -/
inductive Exposed (s : State W) (v : Val) : HeapNode → Prop where
  | handed {a} : a ∈ s.world.handed → Exposed s v (.obj a)
  | thrown {node} : node ∈ v.nodes → Exposed s v node
  | edge {a b} : Exposed s v a → Edge s a b → Exposed s v b

open Classical in
/-- The heap as the host can observe it after an uncaught `v`. -/
noncomputable def View (s : State W) (v : Val) (node : HeapNode) : Option (Obj ⊕ Binding) :=
  if Exposed s v node then content s node else none

/-- A run of `units` ends with the uncaught `v`, after the output `out`, in
`world`, with the reachable heap `view`. -/
def ThrowsAt (n : Nat) (units : List LinkedUnit) (s : State W) (v : Val) (out : Array String)
    (world : Host W) (view : HeapNode → Option (Obj ⊕ Binding)) : Prop :=
  ∃ t, runUnits n units s = .throw v t ∧ t.out = out ∧ t.world = world ∧ View t v = view

/-- The program ends with the uncaught `v`, after the output `out`, in `world`,
with the reachable heap `view`, under presentation `display`. -/
def ThrowsWith (w : World) (display : Display) (P : Program) (v : Val) (out : Array String) (world : Host w)
    (view : HeapNode → Option (Obj ⊕ Binding)) : Prop :=
  ∃ n t, runProgram w display n P = .throw v t ∧ t.out = out ∧ t.world = world ∧ View t v = view

/-- Both programs can end with the same uncaught exceptions, as the host sees them. An engine error's message is
model text that names a binding by its identity, not by the presentation's display name, so it is not JavaScript's
message; no program can read it (inspecting it ends `unknown`). -/
def ThrowEquivalent (worlds : World → Prop) (source candidate : Program) : Prop :=
  ∀ w, worlds w → ∀ display v out (world : Host w) view,
    ThrowsWith w display source v out world view ↔ ThrowsWith w display candidate v out world view

/-- The same normal outcomes and the same uncaught exceptions. A run that ends `violated` broke a
promise the world declares (`World.sealed`); it is outside the declared promises, and neither
relation (nor `StopEquivalent`) constrains it. -/
def Preserves (worlds : World → Prop) (source candidate : Program) : Prop :=
  NormalEquivalent worlds source candidate ∧ ThrowEquivalent worlds source candidate

/-- The program stops (`unknown`) after the output `out`, in `world`, with the
handed heap `view`, under presentation `display`. The model text of the
reason is not an observation. -/
def StopsWith (w : World) (display : Display) (P : Program) (out : Array String) (world : Host w)
    (view : HeapNode → Option (Obj ⊕ Binding)) : Prop :=
  ∃ n why t, runProgram w display n P = .unknown why t ∧ t.out = out ∧ t.world = world ∧
    View t .undef = view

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

/-- Equal runs at every bound preserve every outcome. -/
theorem preserves_of_runs {worlds : World → Prop} {a b : Program}
    (runs : ∀ w, worlds w → ∀ display n, runProgram w display n a = runProgram w display n b) :
    Preserves worlds a b := by
  refine ⟨normalEquivalent_of_bounded fun w hw display n final => by rw [runs w hw display n], ?_⟩
  intro w hw display v out world view
  constructor
  · rintro ⟨n, t, run, rest⟩
    exact ⟨n, t, (runs w hw display n).symm.trans run, rest⟩
  · rintro ⟨n, t, run, rest⟩
    exact ⟨n, t, (runs w hw display n).trans run, rest⟩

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
    (runs : ∀ w, worlds w → ∀ display n, runProgram w display n a = runProgram w display n b) :
    StopEquivalent worlds a b := by
  intro w hw display out world view
  constructor
  · rintro ⟨n, why, t, run, rest⟩
    exact ⟨n, why, t, (runs w hw display n).symm.trans run, rest⟩
  · rintro ⟨n, why, t, run, rest⟩
    exact ⟨n, why, t, (runs w hw display n).trans run, rest⟩

/-- What a check established, strongest first. -/
inductive Strength where
  /-- Equal runs at every bound, in every outcome and state. -/
  | runs
  /-- `Preserves` and `StopEquivalent`: equal endings, and equal effects up to a stop. -/
  | stops
  /-- `Preserves` only: nothing is said about runs that stop. -/
  | endings
  deriving DecidableEq, Repr

def Strength.label : Strength → String
  | .runs => "all-outcomes"
  | .stops => "up-to-stop"
  | .endings => "endings"

/-- The weaker of two strengths. -/
def Strength.meet : Strength → Strength → Strength
  | .endings, _ | _, .endings => .endings
  | .stops, _ | _, .stops => .stops
  | .runs, .runs => .runs

theorem Strength.meet_comm (s t : Strength) : s.meet t = t.meet s := by
  cases s <;> cases t <;> rfl

def Strength.Holds : Strength → (World → Prop) → Program → Program → Prop
  | .runs, worlds, a, b => ∀ w, worlds w → ∀ display n, runProgram w display n a = runProgram w display n b
  | .stops, worlds, a, b => Preserves worlds a b ∧ StopEquivalent worlds a b
  | .endings, worlds, a, b => Preserves worlds a b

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
  | runs => exact fun w hw d n => (ab w hw d n).trans (bc w hw d n)
  | stops => exact ⟨ab.1.trans bc.1, ab.2.trans bc.2⟩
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

/-- A run of `a ++ b` throws in `a`, or completes `a` and throws in `b`. -/
theorem throwsAt_append {n : Nat} {a b : List LinkedUnit} {s : State W} {v : Val}
    {out : Array String} {world : Host W} {view : HeapNode → Option (Obj ⊕ Binding)} :
    ThrowsAt n (a ++ b) s v out world view ↔
      ThrowsAt n a s v out world view ∨
        ∃ t, runUnits n a s = .ok () t ∧ ThrowsAt n b t v out world view := by
  induction a generalizing s with
  | nil =>
    simp only [List.nil_append, ThrowsAt]
    constructor
    · intro h; exact Or.inr ⟨s, rfl, h⟩
    · rintro (⟨t, h, _⟩ | ⟨t, h, rest⟩)
      · cases h
      · cases h; exact rest
  | cons u us ih =>
    simp only [List.cons_append, ThrowsAt, runUnits_cons_apply]
    cases h : unitStep n u s with
    | ok f t =>
      simp only []
      exact ih (s := t)
    | throw v' t =>
      simp only [Res.throw.injEq]
      constructor
      · rintro ⟨t', ⟨rfl, rfl⟩, rest⟩; exact Or.inl ⟨t, ⟨rfl, rfl⟩, rest⟩
      · rintro (⟨t', ⟨rfl, rfl⟩, rest⟩ | ⟨t', bad, _⟩)
        · exact ⟨t, ⟨rfl, rfl⟩, rest⟩
        · cases bad
    | unknown why t =>
      simp only []
      constructor
      · rintro ⟨_, bad, _⟩; cases bad
      · rintro (⟨_, bad, _⟩ | ⟨_, bad, _⟩) <;> cases bad
    | fuel =>
      simp only []
      constructor
      · rintro ⟨_, bad, _⟩; cases bad
      · rintro (⟨_, bad, _⟩ | ⟨_, bad, _⟩) <;> cases bad
    | violated _ =>
      simp only []
      constructor
      · rintro ⟨_, bad, _⟩; cases bad
      · rintro (⟨_, bad, _⟩ | ⟨_, bad, _⟩) <;> cases bad

/-- Crossed units that ignore a replaced region carry the replacement through every outcome. -/
theorem runUnits_put {n r : Nat} {P : State W → Prop} {H : Array Obj} {C : Array Binding}
    {crossed : List LinkedUnit}
    (keep : ∀ t t' f u, u ∈ crossed → P t → unitStep n u t = .ok f t' → P t')
    (replace : ∀ u ∈ crossed, ∀ t, P t → unitStep n u (t.put r H C) = (unitStep n u t).put r H C) :
    ∀ (us : List LinkedUnit), (∀ u ∈ us, u ∈ crossed) → ∀ t, P t →
      runUnits n us (t.put r H C) = (runUnits n us t).put r H C
  | [], _, t, _ => rfl
  | u :: us, mem, t, ht => by
    have hu := mem u List.mem_cons_self
    rw [runUnits_cons_apply, runUnits_cons_apply, replace u hu t ht]
    cases h : unitStep n u t with
    | ok f t' =>
      exact runUnits_put keep replace us (fun v hv => mem v (List.mem_cons_of_mem _ hv)) t'
        (keep t t' f u hu ht h)
    | throw | unknown | fuel | violated => rfl

theorem runUnits_keep {n : Nat} {P : State W → Prop} {crossed : List LinkedUnit}
    (keep : ∀ t t' f u, u ∈ crossed → P t → unitStep n u t = .ok f t' → P t') :
    ∀ (us : List LinkedUnit), (∀ u ∈ us, u ∈ crossed) → ∀ t t', P t →
      runUnits n us t = .ok () t' → P t'
  | [], _, t, t', ht, run => by cases run; exact ht
  | u :: us, mem, t, t', ht, run => by
    rw [runUnits_cons_apply] at run
    cases h : unitStep n u t with
    | ok f t1 =>
      rw [h] at run
      exact runUnits_keep keep us (fun v hv => mem v (List.mem_cons_of_mem _ hv)) t1 t'
        (keep t t1 f u (mem u List.mem_cons_self) ht h) run
    | throw | unknown | fuel | violated => rw [h] at run; cases run

/-- Every exposed node lies in a closed envelope that holds the thrown value. -/
theorem Exposed.envelope {A : HeapNode → Prop} {t : State W} {v : Val} (access : Access [] A t)
    (safe : SafeVal A v) {node : HeapNode} (h : Exposed t v node) : A node := by
  induction h with
  | handed ha => exact access.handed _ ha
  | thrown hn => exact safe _ hn
  | edge _ he ih => exact access.closed _ _ ih he

/-- Replacing a region the envelope avoids keeps the edges out of the envelope. -/
private theorem edge_put {A : HeapNode → Prop} {t : State W} {r : Nat}
    (away : ∀ node, A node → node.addr.region ≠ r) {H : Array Obj} {C : Array Binding}
    {a b : HeapNode} (ha : A a) : Edge (t.put r H C) a b ↔ Edge t a b := by
  have hr := away a ha
  constructor
  · intro edge
    cases edge with
    | obj ho hm =>
      simp only [HeapNode.addr] at hr
      rw [State.objAt_put, ite_eq_right hr] at ho
      exact .obj ho hm
    | cell hc hm =>
      simp only [HeapNode.addr] at hr
      rw [State.cellAt_put, ite_eq_right hr] at hc
      exact .cell hc hm
  · intro edge
    cases edge with
    | obj ho hm =>
      simp only [HeapNode.addr] at hr
      exact .obj (by rw [State.objAt_put, ite_eq_right hr]; exact ho) hm
    | cell hc hm =>
      simp only [HeapNode.addr] at hr
      exact .cell (by rw [State.cellAt_put, ite_eq_right hr]; exact hc) hm

/-- Replacing a region that neither the handed objects nor the thrown value can
reach leaves the view unchanged. -/
theorem view_put {A : HeapNode → Prop} {t : State W} {v : Val} {r : Nat}
    (access : Access [] A t) (safe : SafeVal A v) (away : ∀ node, A node → node.addr.region ≠ r)
    (H : Array Obj) (C : Array Binding) : View (t.put r H C) v = View t v := by
  have access' : Access [] A (t.put r H C) :=
    ⟨access.handed, access.supplied,
      fun a b ha he => access.closed a b ha ((edge_put away ha).mp he)⟩
  have forward {node} (h : Exposed (t.put r H C) v node) : Exposed t v node := by
    induction h with
    | handed ha => exact .handed ha
    | thrown hn => exact .thrown hn
    | edge ha he ih =>
      exact .edge ih ((edge_put away (ha.envelope access' safe)).mp he)
  have backward {node} (h : Exposed t v node) : Exposed (t.put r H C) v node := by
    induction h with
    | handed ha => exact .handed ha
    | thrown hn => exact .thrown hn
    | edge ha he ih =>
      exact .edge ih ((edge_put away (ha.envelope access safe)).mpr he)
  funext node
  unfold View
  by_cases h : Exposed t v node
  · have hr := away node (h.envelope access safe)
    simp only [backward h, h, ↓reduceIte]
    cases node with
    | obj a =>
      simp only [HeapNode.addr] at hr
      simp only [content, State.objAt_put, hr, ↓reduceIte]
    | cell a =>
      simp only [HeapNode.addr] at hr
      simp only [content, State.cellAt_put, hr, ↓reduceIte]
  · have h' : ¬Exposed (t.put r H C) v node := fun h' => h (forward h')
    simp only [h, h', ↓reduceIte]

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
  have keep : ∀ t t' f u, u ∈ crossed → P t → unitStep n u t = .ok f t' → P t' :=
    fun t t' f u hu ht h => hkeep u hu t t' f ht h
  have same (t : State W) := runUnits_pivot n pre crossed [] pivot P s t hprefix hkeep hcomm
  simp only [List.append_nil] at same
  rw [throwsAt_append (a := pre ++ crossed ++ [pivot]) (b := suffix),
    throwsAt_append (a := pre ++ [pivot] ++ crossed) (b := suffix)]
  refine or_congr ?_ (exists_congr fun t => and_congr_left fun _ => (same t).symm)
  rw [List.append_assoc pre crossed, List.append_assoc pre [pivot],
    throwsAt_append (a := pre) (b := crossed ++ [pivot]),
    throwsAt_append (a := pre) (b := [pivot] ++ crossed)]
  refine or_congr Iff.rfl (exists_congr fun t0 => and_congr_right fun hpre => ?_)
  have p0 := hprefix t0 hpre
  -- The source cannot throw at the pivot: after the crossed units it completes.
  have source : ThrowsAt n (crossed ++ [pivot]) t0 v out world view ↔
      ThrowsAt n crossed t0 v out world view := by
    rw [throwsAt_append (a := crossed) (b := [pivot])]
    refine ⟨?_, Or.inl⟩
    rintro (h | ⟨t1, hcross, t, hrun, _⟩)
    · exact h
    · obtain ⟨f, H, C, hp⟩ := completes t1
        (runUnits_keep keep crossed (fun _ h => h) t0 t1 p0 hcross)
      rw [runUnits_cons_apply, hp] at hrun
      cases hrun
  -- In the candidate the crossed units see the pivot's region replaced.
  obtain ⟨f, H, C, hp⟩ := completes t0 p0
  have candidate : ThrowsAt n ([pivot] ++ crossed) t0 v out world view ↔
      ThrowsAt n crossed t0 v out world view := by
    simp only [List.singleton_append, ThrowsAt, runUnits_cons_apply, hp]
    rw [runUnits_put keep (fun u hu t ht => replace u hu t ht H C) crossed (fun _ h => h) t0 p0]
    constructor
    · rintro ⟨t, hrun, hout, hworld, hview⟩
      cases h : runUnits n crossed t0 with
      | throw v' t' =>
        rw [h] at hrun
        simp only [Res.put, Res.throw.injEq] at hrun
        obtain ⟨rfl, rfl⟩ := hrun
        exact ⟨t', rfl, hout, hworld, (hidden t0 p0 _ t' h H C).symm.trans hview⟩
      | ok _ _ | unknown _ _ => rw [h] at hrun; simp [Res.put] at hrun
      | fuel => rw [h] at hrun; simp [Res.put] at hrun
      | violated _ => rw [h] at hrun; simp [Res.put] at hrun
    · rintro ⟨t, hrun, hout, hworld, hview⟩
      exact ⟨t.put r H C, by rw [hrun]; rfl, hout, hworld, (hidden t0 p0 v t hrun H C).trans hview⟩
  exact source.trans candidate.symm

/-- A run of `units` stops after the output `out`, in `world`, with the handed
heap `view`. -/
def StopsAt (n : Nat) (units : List LinkedUnit) (s : State W) (out : Array String)
    (world : Host W) (view : HeapNode → Option (Obj ⊕ Binding)) : Prop :=
  ∃ why t, runUnits n units s = .unknown why t ∧ t.out = out ∧ t.world = world ∧
    View t .undef = view

/-- A run of `a ++ b` stops in `a`, or completes `a` and stops in `b`. -/
theorem stopsAt_append {n : Nat} {a b : List LinkedUnit} {s : State W}
    {out : Array String} {world : Host W} {view : HeapNode → Option (Obj ⊕ Binding)} :
    StopsAt n (a ++ b) s out world view ↔
      StopsAt n a s out world view ∨ ∃ t, runUnits n a s = .ok () t ∧ StopsAt n b t out world view := by
  induction a generalizing s with
  | nil =>
    simp only [List.nil_append, StopsAt]
    constructor
    · intro h; exact Or.inr ⟨s, rfl, h⟩
    · rintro (⟨_, t, h, _⟩ | ⟨t, h, rest⟩)
      · cases h
      · cases h; exact rest
  | cons u us ih =>
    simp only [List.cons_append, StopsAt, runUnits_cons_apply]
    cases h : unitStep n u s with
    | ok f t =>
      simp only []
      exact ih (s := t)
    | throw v t =>
      simp only []
      constructor
      · rintro ⟨_, _, bad, _⟩; cases bad
      · rintro (⟨_, _, bad, _⟩ | ⟨_, bad, _⟩) <;> cases bad
    | unknown why t =>
      simp only [Res.unknown.injEq]
      constructor
      · rintro ⟨why', t', ⟨rfl, rfl⟩, rest⟩; exact Or.inl ⟨why, t, ⟨rfl, rfl⟩, rest⟩
      · rintro (⟨why', t', ⟨rfl, rfl⟩, rest⟩ | ⟨t', bad, _⟩)
        · exact ⟨why, t, ⟨rfl, rfl⟩, rest⟩
        · cases bad
    | fuel =>
      simp only []
      constructor
      · rintro ⟨_, _, bad, _⟩; cases bad
      · rintro (⟨_, _, bad, _⟩ | ⟨_, bad, _⟩) <;> cases bad
    | violated _ =>
      simp only []
      constructor
      · rintro ⟨_, _, bad, _⟩; cases bad
      · rintro (⟨_, _, bad, _⟩ | ⟨_, bad, _⟩) <;> cases bad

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
  have keep : ∀ t t' f u, u ∈ crossed → P t → unitStep n u t = .ok f t' → P t' :=
    fun t t' f u hu ht h => hkeep u hu t t' f ht h
  have same (t : State W) := runUnits_pivot n pre crossed [] pivot P s t hprefix hkeep hcomm
  simp only [List.append_nil] at same
  rw [stopsAt_append (a := pre ++ crossed ++ [pivot]) (b := suffix),
    stopsAt_append (a := pre ++ [pivot] ++ crossed) (b := suffix)]
  refine or_congr ?_ (exists_congr fun t => and_congr_left fun _ => (same t).symm)
  rw [List.append_assoc pre crossed, List.append_assoc pre [pivot],
    stopsAt_append (a := pre) (b := crossed ++ [pivot]),
    stopsAt_append (a := pre) (b := [pivot] ++ crossed)]
  refine or_congr Iff.rfl (exists_congr fun t0 => and_congr_right fun hpre => ?_)
  have p0 := hprefix t0 hpre
  -- The source cannot stop at the pivot: after the crossed units it completes.
  have source : StopsAt n (crossed ++ [pivot]) t0 out world view ↔
      StopsAt n crossed t0 out world view := by
    rw [stopsAt_append (a := crossed) (b := [pivot])]
    refine ⟨?_, Or.inl⟩
    rintro (h | ⟨t1, hcross, why, t, hrun, _⟩)
    · exact h
    · obtain ⟨f, H, C, hp⟩ := completes t1
        (runUnits_keep keep crossed (fun _ h => h) t0 t1 p0 hcross)
      rw [runUnits_cons_apply, hp] at hrun
      cases hrun
  -- In the candidate the crossed units see the pivot's region replaced.
  obtain ⟨f, H, C, hp⟩ := completes t0 p0
  have candidate : StopsAt n ([pivot] ++ crossed) t0 out world view ↔
      StopsAt n crossed t0 out world view := by
    simp only [List.singleton_append, StopsAt, runUnits_cons_apply, hp]
    rw [runUnits_put keep (fun u hu t ht => replace u hu t ht H C) crossed (fun _ h => h) t0 p0]
    constructor
    · rintro ⟨why, t, hrun, hout, hworld, hview⟩
      cases h : runUnits n crossed t0 with
      | unknown why' t' =>
        rw [h] at hrun
        simp only [Res.put, Res.unknown.injEq] at hrun
        obtain ⟨rfl, rfl⟩ := hrun
        exact ⟨_, t', rfl, hout, hworld, (hidden t0 p0 _ t' h H C).symm.trans hview⟩
      | ok _ _ | throw _ _ => rw [h] at hrun; simp [Res.put] at hrun
      | fuel => rw [h] at hrun; simp [Res.put] at hrun
      | violated _ => rw [h] at hrun; simp [Res.put] at hrun
    · rintro ⟨why, t, hrun, hout, hworld, hview⟩
      exact ⟨why, t.put r H C, by rw [hrun]; rfl, hout, hworld,
        (hidden t0 p0 why t hrun H C).trans hview⟩
  exact source.trans candidate.symm

end CoreJS.LinkedBehavior
