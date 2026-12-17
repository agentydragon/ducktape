module

public import EsmSplit.CoreJS.RegionLocal
public import EsmSplit.CoreJS.Runtime.HostInteraction

@[expose] public section

/-! Replacement and preservation laws for stateful computations and host requests. -/

namespace CoreJS

variable {W : World} {α β : Type}

/-- Replace a region in every stateful outcome. Fuel exhaustion has no state. -/
def Res.put (result : Res W α) (r : Nat) (H : Array Obj) (C : Array Binding) : Res W α :=
  match result with
  | .ok a s => .ok a (s.put r H C)
  | .throw v s => .throw v (s.put r H C)
  | .unknown why s => .unknown why (s.put r H C)
  | .fuel => .fuel
  | .violated promise => .violated promise

/-- An initialized, mutable binding: a `var` write to it succeeds. -/
def Writable (s : State W) (a : Addr) : Prop :=
  ∃ old, s.cellAt a = some { value := some old, mutable := true }

/-- The binding at `a` is initialized and mutable in `s`. -/
def writableAt {w : World} (s : State w) (a : Addr) : Bool :=
  (s.cellAt a).any fun b => b.value.isSome && b.mutable

theorem writable_of_writableAt {w : World} {s : State w} {a : Addr} (h : writableAt s a = true) :
    Writable s a := by
  unfold writableAt at h
  cases hc : s.cellAt a with
  | none => simp [hc] at h
  | some b =>
    obtain ⟨value, mutable⟩ := b
    simp only [hc, Option.any_some, Bool.and_eq_true] at h
    obtain ⟨⟨old, rfl⟩, rfl⟩ := And.intro (Option.isSome_iff_exists.mp h.1) h.2
    exact ⟨old, hc⟩

/-- The protected region and read bindings are unchanged; allocation stays in the current region. -/
structure Preserves (r : Nat) (R : Addr → Prop) (s t : State W) : Prop where
  heap : t.heap[r]? = s.heap[r]?
  cells : t.cells[r]? = s.cells[r]?
  reads : ∀ c, R c → t.cellAt c = s.cellAt c
  region : t.region = s.region
  live : ∀ a, (s.cellAt a).isSome → (t.cellAt a).isSome
  sealedProps : ∀ a, a.region ≠ s.region → W.sealedBy a ≠ none →
    (t.objAt a).map Obj.propertySnapshot = (s.objAt a).map Obj.propertySnapshot
  rootOwnAbsent : s.region ≠ 0 → ∀ key promise, (key, promise) ∈ W.absentRootKeys →
    s.RootOwnAbsent key → t.RootOwnAbsent key
  writable : ∀ a, Writable s a → Writable t a
  regions : t.heap.size = s.heap.size ∧ t.cells.size = s.cells.size

/-- Preservation includes exceptions: a conversation can catch them and continue. -/
def Res.Preserves (result : Res W α) (r : Nat) (R : Addr → Prop) (s : State W) : Prop :=
  match result with
  | .ok _ t | .throw _ t | .unknown _ t => CoreJS.Preserves r R s t
  | .fuel => True
  | .violated _ => True

/-- An outcome that does not enter a successful continuation. -/
def Res.Abrupt {α : Type} : Res W α → Prop
  | .ok _ _ => False
  | .throw _ _ | .unknown _ _ | .fuel | .violated _ => True

/-- Re-express an abrupt outcome at another result type. The successful case is an unreachable
placeholder, justified by `Res.Abrupt`. -/
def Res.abruptAs {α β : Type} : Res W α → Res W β
  | .ok _ _ => .fuel
  | .throw v s => .throw v s
  | .unknown why s => .unknown why s
  | .fuel => .fuel
  | .violated promise => .violated promise

/-- Binding carries an abrupt result through unchanged apart from its result type. -/
theorem M.bind_abrupt {α β : Type} {m : M W α} {f : α → M W β} {s : State W}
    (abrupt : (m s).Abrupt) : (m >>= f) s = Res.abruptAs (m s) := by
  cases h : m s with
  | ok a t => simp [h, Res.Abrupt] at abrupt
  | throw v t => simp [M.bind_apply, h, Res.abruptAs]
  | unknown why t => simp [M.bind_apply, h, Res.abruptAs]
  | fuel => simp [M.bind_apply, h, Res.abruptAs]
  | violated promise => simp [M.bind_apply, h, Res.abruptAs]

/-- A computation outside region `r` ignores replacements of that region and preserves the cells `R`.
The allocation guard is needed because requests can allocate objects in the current region. -/
structure Frames (r : Nat) (R : Addr → Prop) (m : M W α) : Prop where
  replace : ∀ s H C, s.region ≠ r → m (s.put r H C) = (m s).put r H C
  preserves : ∀ s, s.region ≠ r → (m s).Preserves r R s

theorem Preserves.refl (r : Nat) (R : Addr → Prop) (s : State W) : Preserves r R s s :=
  ⟨rfl, rfl, fun _ _ => rfl, rfl, fun _ h => h, fun _ _ _ => rfl, fun _ _ _ _ h => h,
      fun _ h => h, ⟨rfl, rfl⟩⟩

theorem Preserves.trans {r : Nat} {R : Addr → Prop} {s t u : State W} (h : Preserves r R s t)
    (h' : Preserves r R t u) : Preserves r R s u :=
  ⟨h'.heap.trans h.heap, h'.cells.trans h.cells, fun c hc => (h'.reads c hc).trans (h.reads c hc),
    h'.region.trans h.region, (fun a ha => h'.live a (h.live a ha)),
    (fun a outside isSealed => (h'.sealedProps a (h.region.symm ▸ outside) isSealed).trans (h.sealedProps a outside isSealed)),
    (fun active key promise offered absent => h'.rootOwnAbsent (h.region.symm ▸ active) key promise offered
      (h.rootOwnAbsent active key promise offered absent)),
    (fun a ha => h'.writable a (h.writable a ha)),
    ⟨h'.regions.1.trans h.regions.1, h'.regions.2.trans h.regions.2⟩⟩

theorem Res.Preserves.trans {r : Nat} {R : Addr → Prop} {s t : State W} {result : Res W α}
    (h : CoreJS.Preserves r R s t) (h' : result.Preserves r R t) : result.Preserves r R s := by
  cases result <;> simp only [Res.Preserves] at *
  all_goals
    first
    | exact h.trans h'
    | trivial

/-- A property of every stateful result, with no requirement for outcomes without a state. -/
def Res.StateOutcome {α : Type} (P : State W → Prop) : Res W α → Prop
  | .ok _ t | .throw _ t | .unknown _ t => P t
  | .fuel | .violated _ => True

/-- Project a state property from every stateful outcome recorded by `Res.Preserves`. -/
theorem Res.Preserves.mapState {r : Nat} {R : Addr → Prop} {s : State W} {result : Res W α}
    {P : State W → Prop} (preserves : result.Preserves r R s)
    (property : ∀ t, CoreJS.Preserves r R s t → P t) : result.StateOutcome P := by
  revert preserves
  cases result with
  | ok _ t => intro preserves; exact property t preserves
  | throw _ t => intro preserves; exact property t preserves
  | unknown _ t => intro preserves; exact property t preserves
  | fuel => intro _; trivial
  | violated _ => intro _; trivial

/-- A bind preserves `s` if its first result preserves from `s` and each successful continuation
preserves from its result state. -/
theorem Res.Preserves.bind {r : Nat} {R : Addr → Prop} {m : M W α} {f : α → M W β} {s : State W}
    (hm : (m s).Preserves r R s)
    (hf : ∀ a t, m s = .ok a t → CoreJS.Preserves r R s t → (f a t).Preserves r R t) :
    ((m >>= f) s).Preserves r R s := by
  cases h : m s with
  | ok a t =>
    rw [M.bind_apply, h]
    simp only [h, Res.Preserves] at hm
    exact Res.Preserves.trans hm (hf a t h hm)
  | throw v t =>
    have abrupt : (m s).Abrupt := by simp [h, Res.Abrupt]
    have preserved : CoreJS.Preserves r R s t := by simpa [h, Res.Preserves] using hm
    rw [M.bind_abrupt abrupt]
    simpa [h, Res.abruptAs, Res.Preserves] using preserved
  | unknown why t =>
    have abrupt : (m s).Abrupt := by simp [h, Res.Abrupt]
    have preserved : CoreJS.Preserves r R s t := by simpa [h, Res.Preserves] using hm
    rw [M.bind_abrupt abrupt]
    simpa [h, Res.abruptAs, Res.Preserves] using preserved
  | fuel | violated _ =>
    have abrupt : (m s).Abrupt := by simp [h, Res.Abrupt]
    rw [M.bind_abrupt abrupt]
    simp [h, Res.abruptAs, Res.Preserves]

/-- Catching a throw changes the value outcome, but preserves the same state guarantee. -/
theorem Res.Preserves.attempt {r : Nat} {R : Addr → Prop} {m : M W α} {s : State W}
    (hm : (m s).Preserves r R s) : (CoreJS.attempt m s).Preserves r R s := by
  unfold CoreJS.attempt
  cases h : m s with
  | ok a t => simpa only [h, Res.Preserves] using hm
  | throw v t => simpa only [h, Res.Preserves] using hm
  | unknown why t => simpa only [h, Res.Preserves] using hm
  | fuel => trivial
  | violated promise => trivial

theorem frames_pure (r : Nat) (R : Addr → Prop) (a : α) : Frames r R (pure a : M W α) :=
  ⟨fun _ _ _ _ => rfl, fun s _ => Preserves.refl r R s⟩

theorem frames_throwVal (r : Nat) (R : Addr → Prop) (v : Val) : Frames r R (throwVal v : M W α) :=
  ⟨fun _ _ _ _ => rfl, fun s _ => Preserves.refl r R s⟩

theorem frames_unknown (r : Nat) (R : Addr → Prop) (why : String) :
    Frames r R (unknown why : M W α) :=
  ⟨fun _ _ _ _ => rfl, fun s _ => Preserves.refl r R s⟩

theorem frames_worldUnknown (r : Nat) (R : Addr → Prop) (why : String) :
    Frames r R (worldUnknown why : M W α) :=
  ⟨fun _ _ _ _ => rfl, fun s _ => Preserves.refl r R s⟩

theorem frames_outOfFuel (r : Nat) (R : Addr → Prop) : Frames r R (outOfFuel : M W α) :=
  ⟨fun _ _ _ _ => rfl, fun _ _ => trivial⟩

theorem Frames.bind {r : Nat} {R : Addr → Prop} {m : M W α} {f : α → M W β} (hm : Frames r R m)
    (hf : ∀ a, (∃ s t, s.region ≠ r ∧ m s = .ok a t) → Frames r R (f a)) :
    Frames r R (m >>= f) := by
  constructor
  · intro s H C hr
    rw [M.bind_apply, M.bind_apply, hm.replace s H C hr]
    have hp := hm.preserves s hr
    cases h : m s with
    | ok a t =>
      simp only [h, Res.Preserves] at hp
      exact (hf a ⟨s, t, hr, h⟩).replace t H C (hp.region ▸ hr)
    | throw v t => rfl
    | unknown why t => rfl
    | fuel => rfl
    | violated _ => rfl
  · intro s hr
    exact Res.Preserves.bind (hm.preserves s hr) (fun a t h hp =>
      (hf a ⟨s, t, hr, h⟩).preserves t (hp.region ▸ hr))

theorem Frames.bind' {r : Nat} {R : Addr → Prop} {m : M W α} {f : α → M W β} (hm : Frames r R m)
    (hf : ∀ a, Frames r R (f a)) : Frames r R (m >>= f) :=
  hm.bind fun a _ => hf a

theorem Frames.attempt {r : Nat} {R : Addr → Prop} {m : M W α} (hm : Frames r R m) :
    Frames r R (CoreJS.attempt m) := by
  constructor
  · intro s H C hr
    unfold CoreJS.attempt
    rw [hm.replace s H C hr]
    cases m s <;> rfl
  · intro s hr
    exact Res.Preserves.attempt (hm.preserves s hr)

/-- Frame a request that reports either its normal result or its caught throw to the conversation. -/
theorem Frames.request {r : Nat} {R : Addr → Prop} {α β : Type} {m : M W α}
    {resume : Except Val α → M W β} (hm : Frames r R m)
    (hf : ∀ result, Frames r R (resume result)) :
    Frames r R (CoreJS.attempt m >>= resume) :=
  hm.attempt.bind' hf

theorem frames_talk (r : Nat) (R : Addr → Prop) (told : Told) :
    Frames r R (talk told : M W Request) :=
  ⟨fun _ _ _ _ => rfl, fun _ _ => ⟨rfl, rfl, fun _ _ => rfl, rfl, fun _ h => h, fun _ _ _ => rfl, fun _ _ _ _ h => h,
      fun _ h => h, ⟨rfl, rfl⟩⟩⟩

theorem frames_toW (r : Nat) (R : Addr → Prop) (v : Val) : Frames r R (toW v : M W WVal) := by
  cases v <;>
    try
      first
      | exact frames_pure r R _
      | exact frames_unknown r R _
  case symbol id => cases id <;> exact frames_unknown r R _
  case obj a =>
    constructor
    · intro s H C hr
      simp only [toW, State.put]
      split <;> rfl
    · intro s hr
      simp only [toW]
      split <;> exact ⟨rfl, rfl, fun _ _ => rfl, rfl, fun _ h => h, fun _ _ _ => rfl, fun _ _ _ _ h => h,
      fun _ h => h, ⟨rfl, rfl⟩⟩

theorem frames_fromW (r : Nat) (R : Addr → Prop) (v : WVal) : Frames r R (fromW v : M W Val) := by
  cases v with
  | prim => exact frames_pure r R _
  | handle k =>
    constructor
    · intro s H C hr
      simp only [fromW, State.put]
      split <;> rfl
    · intro s hr
      simp only [fromW]
      split <;> exact Preserves.refl r R s
  | error => exact frames_pure r R _
  | host | wellKnownSymbol => exact frames_pure r R _

theorem frames_toldOf (r : Nat) (R : Addr → Prop) (result : Except Val Told) :
    Frames r R (toldOf result : M W Told) := by
  cases result with
  | ok told => exact frames_pure r R told
  | error v => exact (frames_toW r R v).bind' fun _ => frames_pure r R _

/-- Reading another region is unaffected by replacing the protected region. -/
theorem frames_readCell (r : Nat) (R : Addr → Prop) (a : Addr) (ha : a.region ≠ r) :
    Frames r R (readCell a : M W Val) := by
  constructor
  · intro s H C hr
    have hc : (s.put r H C).cellAt a = s.cellAt a := by
      rw [State.cellAt_put]; simp [ha]
    simp only [readCell, M.bind_apply, getState]
    rw [hc]
    cases s.cellAt a with
    | none => rfl
    | some binding =>
      rcases binding with ⟨value, mutable⟩
      cases value <;> rfl
  · intro s hr
    simp only [readCell, M.bind_apply, getState]
    cases s.cellAt a with
    | none => exact Preserves.refl r R s
    | some binding =>
      rcases binding with ⟨value, mutable⟩
      cases value <;> exact Preserves.refl r R s

/-- Equal replacements transfer to another array where the replaced index has the same validity. -/
theorem set!_congr_view {α : Type} {xs ys : Array α} {r : Nat} {a b : α} (hv : xs[r]? = ys[r]?)
    (he : xs.set! r a = xs.set! r b) : ys.set! r a = ys.set! r b := by
  by_cases hr : r < xs.size
  · have hab : a = b := by
      have h := congrArg (fun zs => zs[r]?) he
      simpa only [set!_getElem?, ↓reduceIte, hr, Option.some.injEq] using h
    rw [hab]
  · have hy : ¬r < ys.size := fun h => hr ((lt_iff_of_getElem? hv).2 h)
    apply Array.ext_getElem?
    intro j
    rw [set!_getElem?, set!_getElem?]
    simp [hy]

theorem State.put_congr_view {s t : State W} {r : Nat} {H H' : Array Obj} {C C' : Array Binding}
    (hh : s.heap[r]? = t.heap[r]?) (hc : s.cells[r]? = t.cells[r]?)
    (he : s.put r H C = s.put r H' C') : t.put r H C = t.put r H' C' := by
  have hH := set!_congr_view hh (congrArg State.heap he)
  have hC := set!_congr_view hc (congrArg State.cells he)
  simp only [State.put]
  rw [hH, hC]

/-- The two observations needed for a swap, required only at its starting state. -/
structure FramesAt (r : Nat) (R : Addr → Prop) (m : M W α) (s : State W) : Prop where
  replace : ∀ H C, m (s.put r H C) = (m s).put r H C
  preserves : (m s).Preserves r R s

theorem Frames.atState {r R} {m : M W α} (hf : Frames r R m) (s : State W) (hr : s.region ≠ r) :
    FramesAt r R m s :=
  ⟨fun H C => hf.replace s H C hr, hf.preserves s hr⟩

end CoreJS

end
