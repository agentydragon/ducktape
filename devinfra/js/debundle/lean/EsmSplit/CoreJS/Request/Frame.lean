module

public import EsmSplit.CoreJS.Reachability

@[expose] public section

/-!
# Reachability frames for binding requests and own keys

The proofs apply to actual `perform` requests. Their premises describe the stored pointer graph, not the effect of
running a request. All stateful outcomes preserve the graph invariant; exceptions retain safe thrown values.
-/

namespace CoreJS

variable {W : World} {α β : Type}

def Res.Accessible (result : Res W α) (cells : List (Option Addr)) (A : HeapNode → Prop)
    (P : α → Prop) : Prop :=
  match result with
  | .ok a s => P a ∧ Access cells A s
  | .throw v s => SafeVal A v ∧ Access cells A s
  | .unknown _ s => Access cells A s
  | .fuel => True
  | .violated _ => True

/-- A bind preserves the request envelope when its successful result satisfies the continuation
precondition. Abrupt outcomes keep their existing envelope information. -/
theorem Res.Accessible.bind {cells : List (Option Addr)} {A : HeapNode → Prop} {P : α → Prop}
    {Q : β → Prop} {m : M W α} {f : α → M W β} {s : State W}
    (hm : (m s).Accessible cells A P)
    (hf : ∀ a t, m s = .ok a t → P a → (f a t).Accessible cells A Q) :
    ((m >>= f) s).Accessible cells A Q := by
  rw [M.bind_apply]
  cases h : m s with
  | ok a t =>
    simp only [h, Res.Accessible] at hm
    exact hf a t h hm.1
  | throw v t => simpa only [h, Res.Accessible] using hm
  | unknown why t => simpa only [h, Res.Accessible] using hm
  | fuel => trivial
  | violated promise => trivial

/-- Catching a throw keeps the result safe and retains the request envelope; an unknown result
continues to bypass the caller exactly as it does in `attempt`. -/
theorem Res.Accessible.attempt {cells : List (Option Addr)} {A : HeapNode → Prop} {P : α → Prop}
    {m : M W α} {s : State W} (hm : (m s).Accessible cells A P) :
    (CoreJS.attempt m s).Accessible cells A
      (fun result => match result with | .ok a => P a | .error v => SafeVal A v) := by
  unfold CoreJS.attempt
  cases h : m s with
  | ok a t => simpa only [h, Res.Accessible] using hm
  | throw v t => simpa only [h, Res.Accessible] using hm
  | unknown why t => simpa only [h, Res.Accessible] using hm
  | fuel => trivial
  | violated promise => trivial

/-- The computation runs, and allocates, in region `g`: never the protected
region `r`, and one of the regions `G` whose fresh records the envelope admits. -/
def Runs (G : Nat → Prop) (r g : Nat) : Prop :=
  g ≠ r ∧ G g

/-- A frame on states with a closed capability envelope, with a successful-result postcondition for composition.
`G` bounds the running region: a non-maximal envelope admits fresh records only there. -/
structure ReachFrame (G : Nat → Prop) (r : Nat) (R : Addr → Prop) (cells : List (Option Addr))
    (A : HeapNode → Prop) (P : α → Prop) (m : M W α) : Prop where
  replace : ∀ s H C, Access cells A s → Runs G r s.region → m (s.put r H C) = (m s).put r H C
  preserves : ∀ s, Access cells A s → Runs G r s.region → (m s).Preserves r R s
  accessible : ∀ s, Access cells A s → Runs G r s.region → (m s).Accessible cells A P

/-- Project the common replacement and preservation obligations at one framed state. -/
theorem ReachFrame.framesAt {G : Nat → Prop} {r : Nat} {R : Addr → Prop}
    {cells : List (Option Addr)} {A : HeapNode → Prop} {P : α → Prop} {m : M W α}
    (frame : ReachFrame G r R cells A P m) (s : State W) (access : Access cells A s)
    (runs : Runs G r s.region) : FramesAt r R m s :=
  ⟨fun H C => frame.replace s H C access runs, frame.preserves s access runs⟩

/-- A successful crossed unit preserves the condition needed at the next swap. -/
theorem ReachFrame.runUnit_access {r R cells A Q n j env st}
    (hf : ReachFrame G r R cells A Q (execStmt n env st : M W Flow)) (hj : Runs G r (j + 1)) {s t : State W}
    {f : Flow} (hs : Access cells A s) (run : runUnit n env j st s = .ok f t) :
    Access cells A t := by
  obtain ⟨u, hu, rfl⟩ := runUnit_ok run
  have hp := hf.accessible _ (hs.withRegion _) hj
  rw [hu] at hp
  exact hp.2.withRegion 0

/-- Both orders have the same successful outcomes from states with the required capability envelope. -/
theorem ReachFrame.local_commuteOn {n i j : Nat} {e1 e2 : Env} {st1 st2 : Stmt} {R cells A Q}
    (hf : ReachFrame G (i + 1) R cells A Q (execStmt n e2 st2 : M W Flow)) (hij : i ≠ j)
    (hg : G (j + 1)) (hl : Local (i + 1) R (execStmt n e1 st1 : M W Flow)) :
    CommuteOn (Access cells A) (runUnit n e1 i st1 : M W Flow) (runUnit n e2 j st2) ∧
      CommuteOn (Access cells A) (runUnit n e2 j st2 : M W Flow) (runUnit n e1 i st1) := by
  have hj : Runs G (i + 1) (j + 1) := ⟨by omega, hg⟩
  have frame (s : State W) (hs : Access cells A s) :
    FramesAt (i + 1) R (execStmt n e2 st2) { s with region := j + 1 } :=
    hf.framesAt _ (hs.withRegion _) hj
  exact ⟨local_frame_units_commuteOn hl frame, frame_local_units_commuteOn hl frame⟩

/-- Move a local unit across a block with one closed heap envelope. Each crossed
unit may receive different binding cells, all of which must lie inside the envelope. -/
theorem runUnits_reachFrame_pivot (n i : Nat) (env : Env) (st : Stmt) (R : Addr → Prop)
    (A : HeapNode → Prop) (pre crossed suffix : List LinkedUnit) (s s' : State W)
    (localUnit : Local (i + 1) R (execStmt n env st : M W Flow))
    (hprefix : ∀ t, runUnits n pre s = .ok () t → Access [] A t)
    (framed :
      ∀ u ∈ crossed,
        i ≠ u.1 ∧ G (u.1 + 1) ∧
          ∃ cells,
            (∀ a, some a ∈ cells → A (.cell a)) ∧
              ReachFrame G (i + 1) R cells A (fun _ => True) (execStmt n u.2.2 u.2.1 : M W Flow)) :
    runUnits n (pre ++ [(i, st, env)] ++ crossed ++ suffix) s = .ok () s' ↔
      runUnits n (pre ++ crossed ++ [(i, st, env)] ++ suffix) s = .ok () s' := by
  apply runUnits_pivot n pre crossed suffix (i, st, env) (Access [] A) s s' hprefix
  · intro u hu t t' f ht run
    obtain ⟨hij, hg, cells, roots, hf⟩ := framed u hu
    have next :=
      hf.runUnit_access ⟨show u.1 + 1 ≠ i + 1 by omega, hg⟩ (s := t) (ht.withCells roots) run
    exact next.withCells (by simp)
  · intro u hu
    obtain ⟨hij, hg, cells, roots, hf⟩ := framed u hu
    obtain ⟨forward, backward⟩ := hf.local_commuteOn hij hg localUnit
    exact
      ⟨fun t ht => forward t (ht.withCells roots), fun t ht =>
        backward t (ht.withCells roots)⟩

theorem ReachFrame.of_frames {r R cells A P} {m : M W α} (h : Frames r R m)
    (hs : ∀ s, Access cells A s → Runs G r s.region → (m s).Accessible cells A P) :
    ReachFrame G r R cells A P m :=
  ⟨fun s H C _ hr => h.replace s H C hr.1, fun s _ hr => h.preserves s hr.1, hs⟩

/-- Every framed state supplies `cells` inside the envelope. -/
theorem ReachFrame.ofSupplied {r R cells A P} {m : M W α}
    (h : (∀ a, some a ∈ cells → A (.cell a)) → ReachFrame G r R cells A P m) :
    ReachFrame G r R cells A P m :=
  ⟨fun s H C hs hr => (h hs.supplied).replace s H C hs hr,
    fun s hs hr => (h hs.supplied).preserves s hs hr,
    fun s hs hr => (h hs.supplied).accessible s hs hr⟩

theorem ReachFrame.bind {r R cells A P Q} {m : M W α} {f : α → M W β}
    (hm : ReachFrame G r R cells A P m) (hf : ∀ a, P a → ReachFrame G r R cells A Q (f a)) :
    ReachFrame G r R cells A Q (m >>= f) := by
  constructor
  · intro s H C hs hr
    rw [M.bind_apply, M.bind_apply, hm.replace s H C hs hr]
    have hp := hm.preserves s hs hr
    have hv := hm.accessible s hs hr
    cases h : m s with
    | ok a t =>
      simp only [h, Res.Preserves, Res.Accessible] at hp hv
      exact (hf a hv.1).replace t H C hv.2 (hp.region ▸ hr)
    | throw v t => rfl
    | unknown why t => rfl
    | fuel => rfl
    | violated _ => rfl
  · intro s hs hr
    exact Res.Preserves.bind (hm.preserves s hs hr) (fun a t h hp => by
      have hv := hm.accessible s hs hr
      simp only [h, Res.Accessible] at hv
      exact (hf a hv.1).preserves t hv.2 (hp.region ▸ hr))
  · intro s hs hr
    exact Res.Accessible.bind (hm.accessible s hs hr) (fun a t h hp => by
      have hv := hm.accessible s hs hr
      simp only [h, Res.Accessible] at hv
      have preserved := hm.preserves s hs hr
      simp only [h, Res.Preserves] at preserved
      exact (hf a hv.1).accessible t hv.2 (preserved.region ▸ hr))

/-- Catching an exception retains both the state invariant and the safety of the caught value. -/
theorem ReachFrame.attempt {r R cells A P} {m : M W α} (hm : ReachFrame G r R cells A P m) :
    ReachFrame G r R cells A
      (fun result =>
        match result with
        | .ok a => P a
        | .error v => SafeVal A v)
      (CoreJS.attempt m) := by
  constructor
  · intro s H C hs hr
    unfold CoreJS.attempt
    rw [hm.replace s H C hs hr]
    cases m s <;> rfl
  · intro s hs hr
    exact Res.Preserves.attempt (hm.preserves s hs hr)
  · intro s hs hr
    exact Res.Accessible.attempt (hm.accessible s hs hr)

/-- Frame one request/response round trip. A resumed conversation may inspect a successful result
or the safe value of a caught throw; unknown, fuel, and violated outcomes still stop unchanged. -/
theorem ReachFrame.request {r R cells A P Q} {m : M W α} {resume : Except Val α → M W β}
    (hm : ReachFrame G r R cells A P m)
    (hf : ∀ result,
      (match result with | .ok a => P a | .error v => SafeVal A v) →
        ReachFrame G r R cells A Q (resume result)) :
    ReachFrame G r R cells A Q (CoreJS.attempt m >>= resume) :=
  hm.attempt.bind hf

theorem reachFrame_pure (r R cells A) {P : α → Prop} (a : α) (hp : P a) :
    ReachFrame G r R cells A P (pure a : M W α) :=
  .of_frames (frames_pure r R a) (fun _ hs _ => ⟨hp, hs⟩)

/-- Reading a display name allocates nothing and yields a string. -/
theorem reachFrame_displayName {r R cells A} (key : DisplayKey) :
    ReachFrame G r R cells A (SafeVal A)
      (do
        return Val.str ((← getState).display.render key) : M W Val) := by
  refine ⟨fun _ _ _ _ _ => rfl, fun s _ _ => Preserves.refl r R s, fun _ hs _ => ⟨fun _ hn => (by cases hn), hs⟩⟩

theorem ReachFrame.mapM {r R cells A} {P : β → Prop} {f : α → M W β} (xs : List α)
    (frame : ∀ x ∈ xs, ReachFrame G r R cells A P (f x)) :
    ReachFrame G r R cells A (fun ys => ∀ y ∈ ys, P y) (xs.mapM f) := by
  suffices loop :
    ∀ acc : List β,
      (∀ y ∈ acc, P y) → ReachFrame G r R cells A (fun ys => ∀ y ∈ ys, P y) (List.mapM.loop f xs acc)
    from loop [] (by simp)
  induction xs with
  | nil =>
    intro acc hacc
    simp only [List.mapM.loop]
    exact reachFrame_pure r R cells A acc.reverse (fun b hb => hacc b (List.mem_reverse.mp hb))
  | cons x xs ih =>
    intro acc hacc
    simp only [List.mapM.loop]
    exact
      (frame x List.mem_cons_self).bind fun y hy =>
        ih (fun a ha => frame a (List.mem_cons_of_mem _ ha)) (y :: acc) fun b hb => by
          rcases List.mem_cons.mp hb with rfl | hb
          · exact hy
          · exact hacc b hb

theorem reachFrame_unknown (r R cells A) (P : α → Prop) (why : String) :
    ReachFrame G r R cells A P (unknown why : M W α) :=
  .of_frames (frames_unknown r R why) (fun _ hs _ => hs)

theorem reachFrame_lift {r R cells A} {P : α → Prop} (result : Except Abort α)
    (safe : ∀ a, result = .ok a → P a) : ReachFrame G r R cells A P (lift result : M W α) := by
  cases result with
  | ok value => exact reachFrame_pure r R cells A value (safe value rfl)
  | error why =>
    cases why with
    | unknown reason => exact reachFrame_unknown r R cells A P reason
    | error kind message =>
      exact
        ReachFrame.of_frames (frames_throwVal r R (.error kind message))
          (fun _ hs _ => ⟨(fun _ h => by cases h), hs⟩)

theorem reachFrame_fromW (r R cells A) (v : WVal) :
    ReachFrame G r R cells A (SafeVal A) (fromW v : M W Val) := by
  apply ReachFrame.of_frames (frames_fromW r R v)
  intro s hs hr
  cases v with
  | prim p => exact ⟨by cases p <;> simp [SafeVal, Primitive.val, Val.nodes], hs⟩
  | handle k =>
    simp only [fromW]
    split
    · rename_i a ha
      exact ⟨safeVal_obj.2 (hs.handed a (Array.mem_of_getElem? ha)), hs⟩
    · exact hs
  | error => exact ⟨by simp [SafeVal, Val.nodes], hs⟩
  | host | wellKnownSymbol => exact ⟨by simp [SafeVal, Val.nodes], hs⟩

theorem reachFrame_toW (r R cells A) (v : Val) (hv : SafeVal A v) :
    ReachFrame G r R cells A (fun _ => True) (toW v : M W WVal) := by
  apply ReachFrame.of_frames (frames_toW r R v)
  intro s hs hr
  cases v <;>
    try
      first
      | exact ⟨trivial, hs⟩
      | exact hs
  case symbol id => cases id <;> exact hs
  case obj a =>
    simp only [toW]
    split
    · exact ⟨trivial, hs⟩
    · refine ⟨trivial, hs.world _ ?_⟩
      intro b hb
      simp only [Array.mem_push] at hb
      rcases hb with hb | hb
      · exact hs.handed b hb
      · subst b; exact safeVal_obj.1 hv

theorem reachFrame_fromWList (r R cells A) (values : List WVal) :
    ReachFrame G r R cells A (fun vs => ∀ v ∈ vs, SafeVal A v) (values.mapM fromW : M W (List Val)) :=
  ReachFrame.mapM values fun value _ => reachFrame_fromW r R cells A value

theorem reachFrame_toWList {r R cells A} (values : List Val)
    (safe : ∀ v ∈ values, SafeVal A v) :
    ReachFrame G r R cells A (fun _ => True) (values.mapM toW : M W (List WVal)) := by
  simpa using
    (ReachFrame.mapM values fun value member => reachFrame_toW r R cells A value (safe value member))

theorem reachFrame_opaqueCell (r R cells A) (i : Nat) :
    ReachFrame G r R cells A (fun a => A (.cell a)) (opaqueCell cells i : M W Addr) := by
  cases hc : cells[i]? with
  | none =>
    simpa only [opaqueCell, hc] using
      (reachFrame_unknown (W := W) (G := G) r R cells A (fun a => A (.cell a))
        "the world names a binding the code was not handed")
  | some entry =>
    cases entry with
    | none =>
      simpa only [opaqueCell, hc] using
        (reachFrame_unknown (W := W) (G := G) r R cells A (fun a => A (.cell a))
          "the world asks for the binding of a name the program does not declare")
    | some a =>
      constructor
      · intro s H C hs hr; simp only [opaqueCell, hc]; rfl
      · intro s hs hr; simp only [opaqueCell, hc]; exact Preserves.refl r R s
      · intro s hs hr
        simp only [opaqueCell, hc]
        exact ⟨hs.supplied a (List.mem_of_getElem? hc), hs⟩

theorem reachFrame_readCell {r R cells A} (away : Away r R A) (a : Addr) (ha : A (.cell a)) :
    ReachFrame G r R cells A (SafeVal A) (readCell a : M W Val) := by
  apply ReachFrame.of_frames (frames_readCell r R a (away.region _ ha))
  intro s hs hr
  simp only [readCell, M.bind_apply, getState]
  cases hb : s.cellAt a with
  | none => exact ⟨by simp [SafeVal, Val.nodes], hs⟩
  | some binding =>
    rcases binding with ⟨value, mutable⟩
    cases value with
    | none => exact ⟨by simp [SafeVal, Val.nodes], hs⟩
    | some v => exact ⟨hs.value ha hb rfl, hs⟩

theorem reachFrame_setCell {r R cells A} (away : Away r R A) (a : Addr) (ha : A (.cell a)) (v : Val)
    (hv : SafeVal A v) : ReachFrame G r R cells A (fun _ => True) (setCell a v : M W Unit) := by
  constructor
  · intro s H C hs hr
    exact congrArg (Res.ok ()) (State.assign_put s a v (away.region _ ha) H C)
  · intro s hs hr
    exact State.assign_preserves away ha s v
  · intro s hs hr
    exact ⟨trivial, hs.assign a v hv⟩

theorem reachFrame_writeCell {r R cells A} (away : Away r R A) (a : Addr) (ha : A (.cell a))
    (v : Val) (hv : SafeVal A v) :
    ReachFrame G r R cells A (fun _ => True) (writeCell a v : M W Unit) := by
  have hset := reachFrame_setCell (W := W) (G := G) (cells := cells) away a ha v hv
  constructor
  · intro s H C hs hr
    have hc : (s.put r H C).cellAt a = s.cellAt a := by
      have har : a.region ≠ r := away.region _ ha
      rw [State.cellAt_put, ite_eq_right har]
    simp only [writeCell, M.bind_apply, getState]
    rw [hc]
    cases s.cellAt a with
    | none => rfl
    | some b =>
      rcases b with ⟨value, mutable⟩
      cases value with
      | none => rfl
      | some old =>
        cases mutable
        · rfl
        · exact hset.replace s H C hs hr
  · intro s hs hr
    simp only [writeCell, M.bind_apply, getState]
    cases s.cellAt a with
    | none => exact Preserves.refl r R s
    | some b =>
      rcases b with ⟨value, mutable⟩
      cases value with
      | none => exact Preserves.refl r R s
      | some old =>
        cases mutable
        · exact Preserves.refl r R s
        · exact hset.preserves s hs hr
  · intro s hs hr
    simp only [writeCell, M.bind_apply, getState]
    cases s.cellAt a with
    | none => exact ⟨by simp [SafeVal, Val.nodes], hs⟩
    | some b =>
      rcases b with ⟨value, mutable⟩
      cases value with
      | none => exact ⟨by simp [SafeVal, Val.nodes], hs⟩
      | some old =>
        cases mutable
        · exact ⟨by simp [SafeVal, Val.nodes], hs⟩
        · exact hset.accessible s hs hr

theorem ProxySlots.safe {s : State W} {a : Addr} {o : Obj} {p : ProxySlots}
    (hs : Access cells A s) (ha : A (.obj a)) (found : s.objAt a = some o) (slot : o.proxy = some p) :
    A (.obj p.target) ∧ A (.obj p.handler) := by
  constructor <;>
    exact hs.closed _ _ ha (.obj found (by simp [Obj.nodes, slot, ProxySlots.nodes]))

theorem reachFrame_proxyOf {r R cells A} (away : Away r R A) (v : Val) (safe : SafeVal A v) :
    ReachFrame G r R cells A
      (fun result => ∀ p : ProxySlots, result = some p → A (.obj p.target) ∧ A (.obj p.handler))
      (inspectProxy v : M W (Option ProxySlots)) := by
  unfold inspectProxy
  cases v
  case obj a =>
    have ha := safeVal_obj.1 safe
    constructor
    · intro s H C _ _
      change Res.ok ((s.put r H C).proxyOf (.obj a)) (s.put r H C) =
        Res.ok (s.proxyOf (.obj a)) (s.put r H C)
      have excluded : a.region ≠ r := away.region _ ha
      simp [State.proxyOf, State.objAt_put, excluded]
    · intro s _ _
      exact Preserves.refl r R s
    · intro s hs _
      refine ⟨fun p hp => ?_, hs⟩
      unfold State.proxyOf at hp
      cases found : s.objAt a with
      | none => simp [found] at hp
      | some o => exact ProxySlots.safe hs ha found (by simpa [found] using hp)
  all_goals exact reachFrame_pure r R cells A none (by simp)

theorem reachFrame_getNonProxyObj {r R cells A} (away : Away r R A) {a : Addr} (ha : A (.obj a)) :
    ReachFrame G r R cells A (fun o => ∀ n ∈ o.nodes, A n) (getNonProxyObj a : M W Obj) := by
  constructor
  · intro s H C _ _
    have har : a.region ≠ r := away.region _ ha
    have same : (s.put r H C).objAt a = s.objAt a := by rw [State.objAt_put, ite_eq_right har]
    simp only [getNonProxyObj, same]
    cases s.objAt a with
    | none => rfl
    | some o => cases h : o.proxy <;> simp [h, unknown, Res.put]
  · intro s _ _
    simp only [getNonProxyObj]
    cases s.objAt a with
    | none => exact Preserves.refl r R s
    | some o => cases h : o.proxy <;> simpa [h, unknown, Res.Preserves] using Preserves.refl r R s
  · intro s hs _
    simp only [getNonProxyObj]
    cases ho : s.objAt a with
    | none => exact hs
    | some o =>
      cases h : o.proxy
      · simpa [h, Res.Accessible] using And.intro (fun n hn => hs.closed _ _ ha (.obj ho hn)) hs
      · simpa [h, unknown, Res.Accessible] using hs

private theorem modifyObj_replace {r} (a : Addr) (ha : a.region ≠ r) (f : Obj → Obj)
    (s : State W) (H : Array Obj) (C : Array Binding) :
    modifyObj a f (s.put r H C) = (modifyObj a f s).put r H C := by
  have hh : (s.heap.set! r H)[a.region]? = s.heap[a.region]? := by simp [Ne.symm ha]
  simp only [modifyObj, Res.put, State.put]
  rw [modify_eq_set! _ _ _ #[], modify_eq_set! _ _ _ #[], hh, set!_comm _ (Ne.symm ha)]

private theorem objAt_modified (s : State W) (a : Addr) (f : Obj → Obj) :
    ({ s with heap := s.heap.modify a.region (·.modify a.index f) } : State W).objAt a =
      (s.objAt a).map f := by
  simp only [State.objAt, Array.getElem?_modify, ↓reduceIte]
  cases s.heap[a.region]? <;> simp [Array.getElem?_modify]

private theorem modifyObj_preserves {r R} (a : Addr) (ha : a.region ≠ r) (f : Obj → Obj)
    (s : State W) (props : a.region ≠ s.region → W.sealedBy a ≠ none → ∀ o, (f o).propertySnapshot = o.propertySnapshot)
    (root : a = objectProto → s.region ≠ 0 → ∀ key promise o, (key, promise) ∈ W.absentRootKeys →
      s.objAt a = some o → o.proto = none → o.integerView = none → o.proxy = none → o.props.lookup key = none →
      (f o).proto = none ∧ (f o).integerView = none ∧ (f o).proxy = none ∧ (f o).props.lookup key = none) :
    (modifyObj a f s).Preserves r R s := by
  refine ⟨by simp [Array.getElem?_modify, ha], rfl, (fun _ _ => rfl), rfl, (fun _ h => h), ?_, ?_,
    fun _ h => h, ⟨by simp, rfl⟩⟩
  · intro b outside isSealed
    by_cases same : b = a
    · subst b
      change (({ s with heap := _ } : State W).objAt a).map Obj.propertySnapshot = _
      rw [objAt_modified]
      cases h : s.objAt a with
      | none => rfl
      | some o => simp [props outside isSealed o]
    · change (({ s with heap := _ } : State W).objAt b).map Obj.propertySnapshot = _
      rw [objAt_modify _ _ _ _ same]
  · intro active key promise offered ⟨o, found, proto, noView, noProxy, absent⟩
    by_cases same : a = objectProto
    · subst a
      refine ⟨f o, ?_, root rfl active key promise o offered found proto noView noProxy absent⟩
      change ({ s with heap := _ } : State W).objAt objectProto = _
      rw [objAt_modified, found]
      rfl
    · refine ⟨o, ?_, proto, noView, noProxy, absent⟩
      change ({ s with heap := _ } : State W).objAt objectProto = _
      rw [objAt_modify _ _ _ _ (Ne.symm same), found]

theorem frames_modifyObj {r R} (a : Addr) (ha : a.region ≠ r) (f : Obj → Obj)
    (props : W.sealedBy a ≠ none → ∀ o, (f o).propertySnapshot = o.propertySnapshot)
    (root : a = objectProto → ∀ o, (f o).proto = o.proto ∧ (f o).integerView = o.integerView ∧ (f o).proxy = o.proxy ∧ (f o).props = o.props) :
    Frames r R (modifyObj a f : M W Unit) :=
  ⟨fun s H C _ => modifyObj_replace a ha f s H C,
    fun s _ => modifyObj_preserves a ha f s (fun _ => props) fun eq _ _ _ o _ _ hp hi hx hk =>
      ⟨(root eq o).1.trans hp, (root eq o).2.1.trans hi, (root eq o).2.2.1.trans hx, by rw [(root eq o).2.2.2, hk]⟩⟩

private theorem frames_initializeObj {r R} (a : Addr) (ha : a.region ≠ r) (f : Obj → Obj) :
    Frames r R (initializeObj a f : M W Unit) := by
  constructor
  · intro s H C _
    by_cases same : a.region = s.region
    · simpa only [initializeObj, State.put, same, ↓reduceIte] using modifyObj_replace a ha f s H C
    · simp only [initializeObj, State.put, same, ↓reduceIte, Res.put]
  · intro s _
    by_cases same : a.region = s.region
    · simpa only [initializeObj, same, ↓reduceIte] using
        (modifyObj_preserves (r := r) (R := R) a ha f s (fun h => (h same).elim)
          (fun eq active => (active (same.symm.trans (congrArg Addr.region eq))).elim))
    · simpa only [initializeObj, same, ↓reduceIte, Res.Preserves] using Preserves.refl r R s

private theorem modifyObj_accessible {cells A} {s : State W} (hs : Access cells A s)
    (a : Addr) (f : Obj → Obj)
    (edges : ∀ o n, n ∈ (f o).nodes → n ∈ o.nodes ∨ A n) :
    (modifyObj a f s).Accessible cells A (fun _ => True) := by
  refine ⟨trivial, hs.handed, hs.supplied, ?_⟩
  intro node target hn he
  cases he with
  | cell hc hm => exact hs.closed _ _ hn (.cell hc hm)
  | @obj b obj target ho hm =>
    by_cases hba : b = a
    · subst b
      have own :
        ({ s with heap := s.heap.modify a.region (·.modify a.index f) } : State W).objAt a =
          (s.objAt a).map f := by
        simp only [State.objAt, Array.getElem?_modify, ↓reduceIte]
        cases s.heap[a.region]? <;> simp [Array.getElem?_modify]
      rw [own] at ho
      cases old : s.objAt a with
      | none => simp [old] at ho
      | some o =>
        simp only [old, Option.map_some, Option.some.injEq] at ho
        subst obj
        exact (edges o target hm).elim (fun h => hs.closed _ _ hn (.obj old h)) id
    · rw [objAt_modify _ _ _ _ hba] at ho
      exact hs.closed _ _ hn (.obj ho hm)

/-- Raw bookkeeping updates preserve every sealed descriptor. -/
theorem reachFrame_modifyObj {r R cells A} (away : Away r R A) (a : Addr) (ha : A (.obj a))
    (f : Obj → Obj) (edges : ∀ o n, n ∈ (f o).nodes → n ∈ o.nodes ∨ A n)
    (props : W.sealedBy a ≠ none → ∀ o, (f o).propertySnapshot = o.propertySnapshot)
    (root : a = objectProto → ∀ o, (f o).proto = o.proto ∧ (f o).integerView = o.integerView ∧ (f o).proxy = o.proxy ∧ (f o).props = o.props) :
    ReachFrame G r R cells A (fun _ => True) (modifyObj a f : M W Unit) :=
  ReachFrame.of_frames (frames_modifyObj a (away.region _ ha) f props root) fun _ hs _ =>
    modifyObj_accessible hs a f edges

/-- Enqueueing jobs changes only the job queue, which no frame obligation reads. -/
theorem reachFrame_enqueueJobs {r R cells A} (jobs : List Job) :
    ReachFrame G r R cells A (fun _ => True) (enqueueJobs jobs : M W Unit) := by
  refine ⟨fun _ _ _ _ _ => rfl, fun s _ _ => ?_, fun s hs _ => ⟨trivial, ?_⟩⟩
  · exact ⟨rfl, rfl, fun _ _ => rfl, rfl, fun _ h => h, fun _ _ _ => rfl, fun _ _ _ _ h => h, fun _ h => h,
      ⟨rfl, rfl⟩⟩
  · refine ⟨hs.handed, hs.supplied, fun a b ha edge => hs.closed a b ha ?_⟩
    cases edge with
    | obj found member => exact .obj found member
    | cell found member => exact .cell found member

theorem reachFrame_initializeObj {r R cells A} (away : Away r R A) (a : Addr) (ha : A (.obj a))
    (f : Obj → Obj) (edges : ∀ o n, n ∈ (f o).nodes → n ∈ o.nodes ∨ A n) :
    ReachFrame G r R cells A (fun _ => True) (initializeObj a f : M W Unit) := by
  apply ReachFrame.of_frames (frames_initializeObj a (away.region _ ha) f)
  intro s hs _
  by_cases same : a.region = s.region
  · simpa only [initializeObj, same, ↓reduceIte] using modifyObj_accessible hs a f edges
  · exact show Res.Accessible (initializeObj a f s) cells A (fun _ => True) from by
      simp only [initializeObj, same, ↓reduceIte, Res.Accessible]
      exact ⟨trivial, hs⟩

theorem frames_writeObj {r R} (a : Addr) (ha : a.region ≠ r) (f : Obj → Obj) :
    Frames r R (writeObj a f : M W Unit) := by
  constructor
  · intro s H C _
    have guard : (s.put r H C).rootWriteViolation a f = s.rootWriteViolation a f := by
      simp [State.rootWriteViolation, State.objAt_put, ha]
    simp only [writeObj, guard]
    split
    · rfl
    · exact modifyObj_replace a ha (Obj.withWrite f) s H C
  · intro s _
    cases hs : W.sealedBy a with
    | some p => simp [writeObj, hs, violate, Res.Preserves]
    | none =>
      cases allows : s.rootWriteViolation a f with
      | some p => simp [writeObj, hs, allows, violate, Res.Preserves]
      | none =>
        simp only [writeObj, hs, Option.orElse, allows]
        refine modifyObj_preserves a ha (Obj.withWrite f) s (fun _ h => (h hs).elim) ?_
        rintro rfl _ key promise o offered found _ _ _ _
        simpa using State.rootWriteViolation_sound found offered allows

theorem reachFrame_writeObj {r R cells A} (away : Away r R A) (a : Addr) (ha : A (.obj a))
    (f : Obj → Obj) (edges : ∀ o n, n ∈ (f o).nodes → n ∈ o.nodes ∨ A n) :
    ReachFrame G r R cells A (fun _ => True) (writeObj a f : M W Unit) := by
  refine ReachFrame.of_frames (frames_writeObj a (away.region _ ha) f) ?_
  intro s hs _
  unfold writeObj
  split
  · trivial
  · apply modifyObj_accessible hs a _
    intro o n h
    apply edges o n
    unfold Obj.withWrite at h
    split at h
    · exact h
    · simpa only [Obj.nodes, Obj.internalNodes] using h

theorem reachFrame_getForKeyOrder {r R cells A} (away : Away r R A) {a : Addr} (ha : A (.obj a))
    (forInLoop : Bool := false) :
    ReachFrame G r R cells A (fun o => ∀ n ∈ o.nodes, A n) (getForKeyOrder a forInLoop : M W Obj) := by
  unfold getForKeyOrder
  apply (reachFrame_getNonProxyObj away ha).bind
  intro o safe
  split
  · exact reachFrame_unknown r R cells A _ _
  split
  · exact reachFrame_unknown r R cells A _ _
  · exact reachFrame_pure r R cells A o safe

theorem reachFrame_ownKeys {r R cells A} (away : Away r R A) (v : Val) (hv : SafeVal A v) :
    ReachFrame G r R cells A (fun _ => True) (ownKeys v : M W (List PropertyKey)) := by
  cases v <;> try exact reachFrame_unknown r R cells A _ _
  case obj a =>
    exact (reachFrame_getForKeyOrder away (safeVal_obj.1 hv)).bind fun o _ =>
      reachFrame_pure r R cells A o.orderedOwnKeys trivial

/-- The currently proved request family: binding reads and writes, initialization, and own-key enumeration. -/
def Request.bindingOrKeys : Request → Bool
  | .readVar _ | .writeVar _ _ | .initVar _ _ | .keys _ | .stringKeys _ => true
  | _ => false

/-- Actual non-callback requests frame the protected region and retain the capability invariant on every outcome. -/
theorem perform_bindingOrKeys {r R cells A} (away : Away r R A) (call : Call W)
    (construct : Val → List Val → M W Val) (code : Nat) (req : Request)
    (hreq : req.bindingOrKeys = true) :
    ReachFrame G r R cells A (fun _ => True) (perform call construct code cells req) := by
  cases req <;> simp only [Request.bindingOrKeys, Bool.false_eq_true] at hreq
  case readVar i =>
    exact
      (reachFrame_opaqueCell r R cells A i).bind fun a ha =>
        (reachFrame_readCell away a ha).bind fun v hv =>
          (reachFrame_toW r R cells A v hv).bind fun w _ =>
            reachFrame_pure r R cells A (Told.value w) trivial
  case writeVar i w =>
    exact
      (reachFrame_opaqueCell r R cells A i).bind fun a ha =>
        (reachFrame_fromW r R cells A w).bind fun v hv =>
          (reachFrame_writeCell away a ha v hv).bind fun _ _ =>
            reachFrame_pure r R cells A (Told.value (.prim .undef)) trivial
  case initVar i w =>
    exact
      (reachFrame_opaqueCell r R cells A i).bind fun a ha =>
        (reachFrame_fromW r R cells A w).bind fun v hv =>
          (reachFrame_setCell away a ha v hv).bind fun _ _ =>
            reachFrame_pure r R cells A (Told.value (.prim .undef)) trivial
  case stringKeys w =>
    exact (reachFrame_fromW r R cells A w).bind fun v hv =>
      (reachFrame_ownKeys away v hv).bind fun ks _ =>
        reachFrame_pure r R cells A (Told.keys (ks.filterMap PropertyKey.string?)) trivial
  case keys w =>
    apply (reachFrame_fromW r R cells A w).bind
    intro v hv
    apply (reachFrame_ownKeys away v hv).bind
    intro ks _
    split
    · exact reachFrame_pure r R cells A (Told.keys _) trivial
    · exact reachFrame_unknown r R cells A _ _

/-- A read can publish an object handle, initialization can copy that handle into another binding, and a later read
can publish the alias again. The same capability envelope covers the whole sequence, including failed requests. -/
theorem publish_alias_frame {r R cells A} (away : Away r R A) (call : Call W)
    (construct : Val → List Val → M W Val) (code src dst handle : Nat) :
    ReachFrame G r R cells A (fun _ => True)
      (do
        let _ ← perform call construct code cells (.readVar src)
        let _ ← perform call construct code cells (.initVar dst (.handle handle))
        perform call construct code cells (.readVar dst)) :=
  (perform_bindingOrKeys away call construct code (.readVar src) rfl).bind fun _ _ =>
    (perform_bindingOrKeys away call construct code (.initVar dst (.handle handle)) rfl).bind
      fun _ _ => perform_bindingOrKeys away call construct code (.readVar dst) rfl

private theorem reachFrame_talk (r R cells A) (told : Told) :
    ReachFrame G r R cells A (fun req => ∃ state, (W.talk told state).1 = req)
      (talk told : M W Request) := by
  apply ReachFrame.of_frames (frames_talk r R told)
  intro s hs hr
  exact ⟨⟨s.world.state, rfl⟩, hs.world _ hs.handed⟩

private theorem reachFrame_toldOf (r R cells A) (result : Except Val Told)
    (safe :
      match result with
      | .ok _ => True
      | .error v => SafeVal A v) :
    ReachFrame G r R cells A (fun _ => True) (toldOf result : M W Told) := by
  cases result with
  | ok t => exact reachFrame_pure r R cells A t trivial
  | error v =>
    exact
      (reachFrame_toW r R cells A v safe).bind fun w _ =>
        reachFrame_pure r R cells A (Told.threw w) trivial

/-- A whole opaque conversation frames the protected region when the requests this world can issue
preserve the same closed envelope. Returned and thrown object handles resolve inside that envelope.
Exceptions from individual requests can be reported to the world and the conversation can continue. -/
theorem converse_reachFrame (r R cells A) (code n : Nat)
    (requests :
      ∀ k < n,
        ∀ req,
          (∃ msg state, (W.talk msg state).1 = req) →
            ReachFrame G r R cells A (fun _ => True)
              (perform (callFn k) (construct k) code cells req : M W Told))
    (told : Told) : ReachFrame G r R cells A (SafeVal A) (converse n code cells told : M W Val) := by
  induction n generalizing told with
  | zero => exact ReachFrame.of_frames (frames_outOfFuel r R) fun _ _ _ => trivial
  | succ n ih =>
    unfold converse
    apply (reachFrame_talk r R cells A told).bind
    intro req ⟨state, issued⟩
    cases req with
    | done v => exact reachFrame_fromW r R cells A v
    | throw v =>
      exact
        (reachFrame_fromW r R cells A v).bind fun value safe =>
          ReachFrame.of_frames (frames_throwVal r R value) fun _ hs _ => ⟨safe, hs⟩
    | unknown why => exact ReachFrame.of_frames (frames_worldUnknown r R why) fun _ hs _ => hs
    | _ =>
      apply ReachFrame.request (requests n (by omega) _ ⟨told, state, issued⟩)
      intro result safe
      exact
        (reachFrame_toldOf r R cells A result (by cases result <;> exact safe)).bind fun next _ =>
          ih (fun k hk req possible => requests k (by omega) req possible) next

/-- Execute a world-backed statement, including publishing its receiver and handing the conversation
its actual declaration and capture cells. -/
theorem opaque_world_reachFrame (r R A) (n : Nat) (env : Env) (code : Nat)
    (decls : List (Name × DeclKind)) (funs : List OpaqueHoist) (free : List Name)
    (receiver : SafeVal A env.this)
    (requests :
      ∀ k < n,
        ∀ req,
          (∃ msg state, (W.talk msg state).1 = req) →
            ReachFrame G r R (opaqueCells env decls funs free) A (fun _ => True)
              (perform (callFn k) (construct k) code (opaqueCells env decls funs free) req :
                M W Told)) :
    ReachFrame G r R (opaqueCells env decls funs free) A (fun _ => True)
      (execStmt n env (.opaque code decls funs free .world) : M W Flow) := by
  cases n with
  | zero => exact ReachFrame.of_frames (frames_outOfFuel r R) fun _ _ _ => trivial
  | succ n =>
    unfold execStmt
    apply (reachFrame_toW r R _ A env.this receiver).bind
    intro this _
    apply
      (converse_reachFrame r R _ A code n (fun k hk req hp => requests k (by omega) req hp)
          (.run code 0 (.prim .undef) this [] false)).bind
    exact fun _ _ => reachFrame_pure r R _ A Flow.normal trivial

end CoreJS

end
