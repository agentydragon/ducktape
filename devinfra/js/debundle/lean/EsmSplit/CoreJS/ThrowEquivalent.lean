import EsmSplit.CoreJS.LinkedBehavior
import EsmSplit.CoreJS.OpaqueFrame
import EsmSplit.CoreJS.Reachability

/-! Uncaught exceptions as the host sees them: the thrown value, the output, the
world state, and the heap reachable from the handed objects and the thrown
value. Two programs are throw-equivalent when they can end with the
same such exceptions; with `NormalEquivalent` this gives `Preserves`, which is
closed under composition. A moved unit preserves throws when it completes
normally wherever it runs and the units it crosses ignore its region. -/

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

/-- The same normal outcomes and the same uncaught exceptions. -/
def Preserves (worlds : World → Prop) (source candidate : Program) : Prop :=
  NormalEquivalent worlds source candidate ∧ ThrowEquivalent worlds source candidate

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

theorem runUnits_cons_apply (n : Nat) (u : LinkedUnit) (us : List LinkedUnit) (s : State W) :
    runUnits n (u :: us) s =
      match unitStep n u s with
      | .ok _ t => runUnits n us t
      | .throw v t => .throw v t
      | .unknown why t => .unknown why t
      | .fuel => .fuel := by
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
    | throw | unknown | fuel => rfl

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
    | throw | unknown | fuel => rw [h] at run; cases run

theorem put_out (t : State W) (r : Nat) (H : Array Obj) (C : Array Binding) :
    (t.put r H C).out = t.out := rfl

theorem put_world (t : State W) (r : Nat) (H : Array Obj) (C : Array Binding) :
    (t.put r H C).world = t.world := rfl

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
    · rintro ⟨t, hrun, hout, hworld, hview⟩
      exact ⟨t.put r H C, by rw [hrun]; rfl, hout, hworld, (hidden t0 p0 v t hrun H C).trans hview⟩
  exact source.trans candidate.symm

end CoreJS.LinkedBehavior
