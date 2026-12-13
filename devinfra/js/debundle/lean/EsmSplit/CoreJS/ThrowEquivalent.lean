module

public import EsmSplit.CoreJS.LinkedBehavior
public import EsmSplit.CoreJS.OpaqueFrame
public import EsmSplit.CoreJS.Reachability
public import EsmSplit.CoreJS.Schedule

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
`world`, with no pending job and the reachable heap `view`. A job holds heap the
view does not root, so a throw with pending jobs is not observed. -/
def ThrowsAt (n : Nat) (units : List LinkedUnit) (s : State W) (v : Val) (out : Array String)
    (world : Host W) (view : HeapNode → Option (Obj ⊕ Binding)) : Prop :=
  ∃ t, runUnits n units s = .throw v t ∧ t.out = out ∧ t.world = world ∧ t.jobs = #[] ∧ View t v = view

/-- An error the engine raised rather than a value the program threw. -/
def _root_.CoreJS.Val.engineError : Val → Bool
  | .error .. => true
  | _ => false

/-- The program ends with the uncaught `v`, after the output `out`, in `world`,
with no pending job and the reachable heap `view`, under presentation `display`. An uncaught
engine error is a stop (`StopsWith`), not a throw. -/
def ThrowsWith (w : World) (display : Display) (P : Program) (v : Val) (out : Array String) (world : Host w)
    (view : HeapNode → Option (Obj ⊕ Binding)) : Prop :=
  v.engineError = false ∧
    ∃ n t, runProgram w display n P = .throw v t ∧ t.out = out ∧ t.world = world ∧ t.jobs = #[] ∧ View t v = view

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

/-- The result stops after the output `out`, in `world`, with the handed heap
`view`: the model stops (`unknown`), or an engine error goes uncaught with no pending job. Neither
the model text of the reason nor the error's kind and message is an
observation. -/
def _root_.CoreJS.Res.StopsWith (r : Res W Unit) (out : Array String) (world : Host W)
    (view : HeapNode → Option (Obj ⊕ Binding)) : Prop :=
  (∃ why t, r = .unknown why t ∧ t.out = out ∧ t.world = world ∧ View t .undef = view) ∨
    ∃ kind msg t, r = .throw (.error kind msg) t ∧ t.out = out ∧ t.world = world ∧ t.jobs = #[] ∧
      View t (.error kind msg) = view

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
  simp only [StopsWith, Res.StopsWith]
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

/-- What a check established, strongest first. `label` is the verdict's
`guarantee` string, and each constructor is named after it. -/
inductive Strength where
  /-- Equal runs at every bound, in every outcome and state. -/
  | allOutcomes
  /-- `Preserves` and `StopEquivalent`: equal endings, and equal effects up to a stop. -/
  | upToStop
  /-- `Preserves` only: nothing is said about runs that stop. -/
  | endings
  deriving DecidableEq, Repr

def Strength.label : Strength → String
  | .allOutcomes => "all-outcomes"
  | .upToStop => "up-to-stop"
  | .endings => "endings"

/-- The weaker of two strengths. -/
def Strength.meet : Strength → Strength → Strength
  | .endings, _ | _, .endings => .endings
  | .upToStop, _ | _, .upToStop => .upToStop
  | .allOutcomes, .allOutcomes => .allOutcomes

theorem Strength.meet_comm (s t : Strength) : s.meet t = t.meet s := by
  cases s <;> cases t <;> rfl

def Strength.Holds : Strength → (World → Prop) → Program → Program → Prop
  | .allOutcomes, worlds, a, b => ScheduleEquivalent .allOutcomes worlds a b
  | .upToStop, worlds, a, b => Preserves worlds a b ∧ StopEquivalent worlds a b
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

/-- An observation that excludes normal completion of the first computation can
only hold there, or in the continuation after it completes. -/
theorem bind_abrupt {m rest : M W Unit} (P : Res W Unit → Prop)
    (ok_false : ∀ t, ¬ P (.ok () t)) (s : State W) :
    P ((m >>= fun _ => rest) s) ↔ P (m s) ∨ ∃ t, m s = .ok () t ∧ P (rest t) := by
  cases h : m s with
  | ok x t => cases x; simp [M.bind_apply, h, ok_false]
  | throw v t => simp [M.bind_apply, h]
  | unknown why t => simp [M.bind_apply, h]
  | fuel => simp [M.bind_apply, h]
  | violated promise => simp [M.bind_apply, h]

/-- A run of `a ++ b` throws in `a`, or completes `a` and throws in `b`. -/
theorem throwsAt_append {n : Nat} {a b : List LinkedUnit} {s : State W} {v : Val}
    {out : Array String} {world : Host W} {view : HeapNode → Option (Obj ⊕ Binding)} :
    ThrowsAt n (a ++ b) s v out world view ↔
      ThrowsAt n a s v out world view ∨
        ∃ t, runUnits n a s = .ok () t ∧ ThrowsAt n b t v out world view := by
  unfold ThrowsAt
  rw [runUnits_append]
  let observes : Res W Unit → Prop := fun result =>
    ∃ t, result = .throw v t ∧ t.out = out ∧ t.world = world ∧ t.jobs = #[] ∧ View t v = view
  have ok_false : ∀ t, ¬ observes (.ok () t) := by
    intro t
    simp [observes]
  simpa [observes] using (bind_abrupt (m := runUnits n a) (rest := runUnits n b) observes ok_false s)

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
    Access.put (R := fun _ => False) access ⟨away, fun _ _ h => h.elim⟩ H C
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
        (runUnits_preserve n crossed (fun u hu s t f hp step => keep s t f u hu hp step) p0 hcross)
      rw [runUnits_cons_apply, hp] at hrun
      cases hrun
  -- In the candidate the crossed units see the pivot's region replaced.
  obtain ⟨f, H, C, hp⟩ := completes t0 p0
  have candidate : ThrowsAt n ([pivot] ++ crossed) t0 v out world view ↔
      ThrowsAt n crossed t0 v out world view := by
    simp only [List.singleton_append, ThrowsAt, runUnits_cons_apply, hp]
    rw [runUnits_put keep (fun u hu t ht => replace u hu t ht H C) crossed (fun _ h => h) t0 p0]
    constructor
    · rintro ⟨t, hrun, hout, hworld, hjobs, hview⟩
      cases h : runUnits n crossed t0 with
      | throw v' t' =>
        rw [h] at hrun
        simp only [Res.put, Res.throw.injEq] at hrun
        obtain ⟨rfl, rfl⟩ := hrun
        exact ⟨t', rfl, hout, hworld, hjobs, (hidden t0 p0 _ t' h H C).symm.trans hview⟩
      | ok _ _ | unknown _ _ => rw [h] at hrun; simp [Res.put] at hrun
      | fuel => rw [h] at hrun; simp [Res.put] at hrun
      | violated _ => rw [h] at hrun; simp [Res.put] at hrun
    · rintro ⟨t, hrun, hout, hworld, hjobs, hview⟩
      exact ⟨t.put r H C, by rw [hrun]; rfl, hout, hworld, hjobs, (hidden t0 p0 v t hrun H C).trans hview⟩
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
  unfold StopsAt
  rw [runUnits_append]
  let observes : Res W Unit → Prop := fun result =>
    ∃ why t, result = .unknown why t ∧ t.out = out ∧ t.world = world ∧ View t .undef = view
  have ok_false : ∀ t, ¬ observes (.ok () t) := by
    intro t
    simp [observes]
  simpa [observes] using (bind_abrupt (m := runUnits n a) (rest := runUnits n b) observes ok_false s)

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
        (runUnits_preserve n crossed (fun u hu s t f hp step => keep s t f u hu hp step) p0 hcross)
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

end
