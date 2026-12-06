import EsmSplit.CoreJS.HiddenRegion
import EsmSplit.CoreJS.LinkedPivotInit
import EsmSplit.CoreJS.ReadyCompletion
import EsmSplit.CoreJS.ThrowEquivalent

/-! A checked pivot preserves uncaught exceptions as well as normal outcomes,
given that it completes from every state its frame allows between units: the
rows of its region as linked, and its read bindings initialized. -/

namespace CoreJS.LinkedBehavior

variable {W : World}

theorem runUnit_region {n id : Nat} {env : Env} {st : Stmt} {s t : State W} {f : Flow}
    (run : runUnit n env id st s = .ok f t) : t.region = 0 := by
  obtain ⟨v, _, rfl⟩ := runUnit_ok run
  rfl

/-- What the pivot needs of a binding it reads: initialized, and `keyable`
when read as a computed key. -/
def ReadReady (pivot : LinkedUnit) (s : State W) (a : Addr) : Prop :=
  CellInit s a ∧ (a ∈ keyCells pivot → KeyCell s a)

/-- Between units: the region is reset, the pivot's rows are as linked, and
its read bindings are ready. -/
def PivotReady (ready : State W) (pivot : LinkedUnit) (reads : List Addr) (s : State W) : Prop :=
  s.region = 0 ∧ s.heap[pivot.id + 1]? = ready.heap[pivot.id + 1]? ∧
    s.cells[pivot.id + 1]? = ready.cells[pivot.id + 1]? ∧ ∀ a ∈ reads, ReadReady pivot s a

theorem put_region {s : State W} (h : s.region = 0) (r : Nat) (H : Array Obj)
    (C : Array Binding) :
    ({ ({ s with region := r } : State W).put r H C with region := 0 } : State W) = s.put r H C := by
  cases s
  simp only at h
  subst h
  rfl

theorem CommuteOn.mono {α β : Type} {P Q : State W → Prop} {A : M W α} {B : M W β}
    (h : CommuteOn P A B) (imp : ∀ s, Q s → P s) : CommuteOn Q A B :=
  fun s hs => h s (imp s hs)

/-- The frame facts a checked reading pivot gives `runUnits_pivot_throw` and
`runUnits_pivot_stop`, between units of the window. -/
private structure PivotWindow (n : Nat) (ready : State W) (pre crossed : List LinkedUnit)
    (pivot : LinkedUnit) (P : State W → Prop) : Prop where
  start : ∀ t, runUnits n pre ready = .ok () t → P t
  keep : ∀ u ∈ crossed, ∀ t t' f, P t → unitStep n u t = .ok f t' → P t'
  comm : ∀ u ∈ crossed,
    CommuteOn P (unitStep n pivot) (unitStep n u) ∧ CommuteOn P (unitStep n u) (unitStep n pivot)
  completes : ∀ t, P t → ∃ f H C, unitStep n pivot t = .ok f (t.put (pivot.id + 1) H C)
  replace : ∀ u ∈ crossed, ∀ t, P t → ∀ H C,
    unitStep n u (t.put (pivot.id + 1) H C) = (unitStep n u t).put (pivot.id + 1) H C

private theorem checkedReads_window {ready : State W} {pre crossed : List LinkedUnit}
    {pivot : LinkedUnit} {reads : List Addr} {A : HeapNode → Prop} (n : Nat)
    (localStep : Local (pivot.id + 1) (· ∈ reads) (execStmt n pivot.env pivot.stmt : M W Flow))
    (checks : CheckedReads ready pre crossed pivot reads A) (region0 : ready.region = 0)
    (hinit : ∀ t, runUnits n pre ready = .ok () t → ∀ a ∈ reads, ReadReady pivot t a)
    (completes : ∀ t : State W, PivotReady ready pivot reads t →
      ∃ f u, execStmt n pivot.env pivot.stmt { t with region := pivot.id + 1 } = .ok f u) :
    PivotWindow n ready pre crossed pivot
      (fun s => ReadsAccess reads A s ∧ PivotReady ready pivot reads s) where
  start := by
    intro t run
    obtain ⟨_, heap, cells, region⟩ := KeptPivot.prefix checks.pivot pre
      (fun u hu => List.mem_append_left _ hu) ready t checks.pivot.access run
    exact ⟨checks.prefix n t run, region region0, heap, cells, hinit t run⟩
  keep := by
    intro u hu t t' f ht run
    obtain ⟨_, heap, cells, region⟩ := checks.pivot.step (List.mem_append_right _ hu) ht.1.1 run
    obtain ⟨_, heap0, cells0, init⟩ := ht.2
    refine ⟨checks.keep n u hu t t' f ht.1 run, region, heap.trans heap0,
      cells.trans cells0, fun a ha => ?_⟩
    have region := checks.regions a ha
    have same := isolated_cellAt region.nonzero (region.crossed u hu) (ht.1.2 a ha) run rfl
    obtain ⟨⟨b, x, hb, hx⟩, key⟩ := init a ha
    refine ⟨⟨b, x, same.trans hb, hx⟩, fun hk => ?_⟩
    obtain ⟨b', x', hb', hx', keyable⟩ := key hk
    exact ⟨b', x', same.trans hb', hx', keyable⟩
  comm u hu :=
    ⟨CommuteOn.mono (local_frame_units_commuteOn localStep (checks.frame n hu)) fun _ h => h.1,
      CommuteOn.mono (frame_local_units_commuteOn localStep (checks.frame n hu)) fun _ h => h.1⟩
  completes := by
    intro t ht
    obtain ⟨f, u, hu⟩ := completes t ht.2
    obtain ⟨H, C, rfl, _⟩ := localStep _ _ f u (Sees.refl rfl) hu
    refine ⟨f, H, C, ?_⟩
    rw [← put_region ht.2.1]
    exact runUnit_of hu
  replace u hu t ht H C := FramesAt.runUnit_replace (checks.frame n hu t ht.1) H C

/-- A checked reading pivot that completes ends with the same uncaught
exceptions in both orders. With no reads this is the plain pivot. -/
theorem checkedReads_throw {ready : State W} {pre crossed suffix : List LinkedUnit}
    {pivot : LinkedUnit} {reads : List Addr} {A : HeapNode → Prop} (n : Nat)
    (localStep : Local (pivot.id + 1) (· ∈ reads) (execStmt n pivot.env pivot.stmt : M W Flow))
    (checks : CheckedReads ready pre crossed pivot reads A) (region0 : ready.region = 0)
    (hinit : ∀ t, runUnits n pre ready = .ok () t → ∀ a ∈ reads, ReadReady pivot t a)
    (completes : ∀ t : State W, PivotReady ready pivot reads t →
      ∃ f u, execStmt n pivot.env pivot.stmt { t with region := pivot.id + 1 } = .ok f u)
    (v : Val) (out : Array String) (world : Host W) (view : HeapNode → Option (Obj ⊕ Binding)) :
    ThrowsAt n (pre ++ crossed ++ [pivot] ++ suffix) ready v out world view ↔
      ThrowsAt n (pre ++ [pivot] ++ crossed ++ suffix) ready v out world view := by
  have window := checkedReads_window n localStep checks region0 hinit completes
  have hidden : ∀ t, ReadsAccess reads A t ∧ PivotReady ready pivot reads t →
      ∀ v t', runUnits n crossed t = .throw v t' → ∀ H C,
        View (t'.put (pivot.id + 1) H C) v = View t' v := by
    intro t ht v t' run H C
    obtain ⟨access, safe⟩ := KeptPivot.throw checks.pivot crossed
      (fun u hu => List.mem_append_right _ hu) t t' v ht.1.1 run
    exact view_put access safe checks.pivot.away H C
  exact runUnits_pivot_throw n (pivot.id + 1) pre crossed suffix pivot _ ready window.start
    window.keep window.comm window.completes window.replace hidden v out world view

/-- A checked reading pivot that completes stops with the same effects in both
orders: a crossed unit that stops cannot reach the pivot's region from the
handed objects. -/
theorem checkedReads_stop {ready : State W} {pre crossed suffix : List LinkedUnit}
    {pivot : LinkedUnit} {reads : List Addr} {A : HeapNode → Prop} (n : Nat)
    (localStep : Local (pivot.id + 1) (· ∈ reads) (execStmt n pivot.env pivot.stmt : M W Flow))
    (checks : CheckedReads ready pre crossed pivot reads A) (region0 : ready.region = 0)
    (hinit : ∀ t, runUnits n pre ready = .ok () t → ∀ a ∈ reads, ReadReady pivot t a)
    (completes : ∀ t : State W, PivotReady ready pivot reads t →
      ∃ f u, execStmt n pivot.env pivot.stmt { t with region := pivot.id + 1 } = .ok f u)
    (out : Array String) (world : Host W) (view : HeapNode → Option (Obj ⊕ Binding)) :
    StopsAt n (pre ++ crossed ++ [pivot] ++ suffix) ready out world view ↔
      StopsAt n (pre ++ [pivot] ++ crossed ++ suffix) ready out world view := by
  have window := checkedReads_window n localStep checks region0 hinit completes
  have hidden : ∀ t, ReadsAccess reads A t ∧ PivotReady ready pivot reads t →
      ∀ why t', runUnits n crossed t = .unknown why t' → ∀ H C,
        View (t'.put (pivot.id + 1) H C) .undef = View t' .undef := by
    intro t ht why t' run H C
    have access := KeptPivot.stop checks.pivot crossed
      (fun u hu => List.mem_append_right _ hu) t t' why ht.1.1 run
    exact view_put access (fun _ h => by simp [Val.nodes] at h) checks.pivot.away H C
  exact runUnits_pivot_stop n (pivot.id + 1) pre crossed suffix pivot _ ready window.start
    window.keep window.comm window.completes window.replace hidden out world view

/-- The binding at `a` is initialized and mutable in `s`. -/
def writableAt {w : World} (s : State w) (a : Addr) : Bool :=
  (s.cellAt a).any fun b => b.value.isSome && b.mutable

def initializedAt {w : World} (s : State w) (a : Addr) : Bool :=
  (s.cellAt a).any (·.value.isSome)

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

theorem cellAt_of_rows {w w' : World} {s : State w} {t : State w'} {a : Addr}
    (rows : t.cells[a.region]? = s.cells[a.region]?) : t.cellAt a = s.cellAt a := by
  unfold State.cellAt
  rw [rows]

/-- A declaration resolves its binding; a `var` binding is in the pivot's
region, initialized and mutable at link. -/
def declChecked {w : World} (ready : State w) (pivot : LinkedUnit) (kind : DeclKind) (x : Name) :
    Bool :=
  (pivot.env.vars.lookup x).any fun a =>
    kind != .var || (a.region == pivot.id + 1 && writableAt ready a)

theorem declChecked_ready {w w' : World} {ready : State w} {pivot : LinkedUnit} {kind : DeclKind}
    {x : Name} (h : declChecked ready pivot kind x = true) {t : State w'}
    (rows : t.cells[pivot.id + 1]? = ready.cells[pivot.id + 1]?) :
    DeclReady pivot.env kind x t := by
  unfold declChecked at h
  cases hl : pivot.env.vars.lookup x with
  | none => simp [hl] at h
  | some a =>
    simp only [hl, Option.any_some, Bool.or_eq_true, bne_iff_ne, ne_eq, Bool.and_eq_true,
      beq_iff_eq] at h
    refine ⟨a, hl, fun isVar => ?_⟩
    rcases h with notVar | ⟨own, writable⟩
    · exact (notVar isVar).elim
    · obtain ⟨old, hc⟩ := writable_of_writableAt writable
      exact ⟨old, (cellAt_of_rows (own ▸ rows)).trans hc⟩

/-- Every binding the initializer reads is a checked foreign read or a
binding of the pivot's own region initialized at link. -/
def readsChecked {w : World} (ready : State w) (pivot : LinkedUnit) (reads : List Addr)
    (e : Expr) : Bool :=
  e.readsNow.all fun z => (pivot.env.vars.lookup z).any fun c =>
    reads.contains c || (c.region == pivot.id + 1 && initializedAt ready c)

/-- The binding at `a` holds a `keyable` value in `s`. -/
def keyableAt {w : World} (s : State w) (a : Addr) : Bool :=
  (s.cellAt a).any fun b => b.value.any Val.keyable

/-- Every binding the initializer reads as a computed key is a checked
foreign read, or a binding of the pivot's own region `keyable` at link. -/
def keysChecked {w : World} (ready : State w) (pivot : LinkedUnit) (reads : List Addr)
    (e : Expr) : Bool :=
  e.keyReads.all fun z => (pivot.env.vars.lookup z).any fun c =>
    reads.contains c || (c.region == pivot.id + 1 && keyableAt ready c)

/-- A moved unit that completes at every fuel above a bound, from every state
its frame allows between units. -/
def completionChecked (promises : List HostPromise) (ready : State World.probe)
    (reads : List Addr) (pivot : LinkedUnit) : Bool :=
  (ready.heap[pivot.id + 1]?).isSome && (ready.cells[pivot.id + 1]?).isSome &&
    match pivot.stmt with
    | .decl kind x e =>
      declChecked ready pivot kind x &&
        ((e.total && e.allocOnly && readsChecked ready pivot reads e &&
            keysChecked ready pivot reads e) ||
          (pureInitializer? promises e).isSome || (HostPromise.newCollection? promises e).isSome)
    | .opaque _ decls _ _ (.closures fns) =>
      decls.length == fns.length && decls.all fun (x, kind) => declChecked ready pivot kind x
    | .funDecl _ | .varDecl _ => true
    | _ => false

theorem completionChecked_sound {promises : List HostPromise} {ready : State World.probe}
    {reads : List Addr} {pivot : LinkedUnit}
    (h : completionChecked promises ready reads pivot = true) :
    ∃ bound, ∀ w, HostPromise.Worlds promises w → ∀ display n, bound ≤ n →
      ∀ t : State w, PivotReady (linkState w display ready) pivot reads t →
        ∃ f u, execStmt n pivot.env pivot.stmt { t with region := pivot.id + 1 } = .ok f u := by
  unfold completionChecked at h
  simp only [Bool.and_eq_true] at h
  obtain ⟨⟨heapRow, cellRow⟩, h⟩ := h
  have sized : ∀ {w display} (t : State w), PivotReady (linkState w display ready) pivot reads t →
      Sized { t with region := pivot.id + 1 } := by
    intro w display t ht
    obtain ⟨_, heap, cells, _⟩ := ht
    exact ⟨by simpa [heap, linkState] using heapRow, by simpa [cells, linkState] using cellRow,
      Nat.succ_ne_zero _⟩
  split at h
  · rename_i kind x e hs
    simp only [Bool.and_eq_true, Bool.or_eq_true] at h
    obtain ⟨decl, (total | found) | collection⟩ := h
    · obtain ⟨⟨⟨hr, ha⟩, readsOk⟩, keysOk⟩ := total
      refine ⟨e.need + 1, fun w hw display n hn t ht => ?_⟩
      have initialized : Initialized { t with region := pivot.id + 1 } pivot.env e.readsNow := by
        intro z hz
        have found := List.all_eq_true.mp readsOk z hz
        cases hl : pivot.env.vars.lookup z with
        | none => simp [hl] at found
        | some c =>
          simp only [hl, Option.any_some, Bool.or_eq_true, List.contains_iff_mem,
            Bool.and_eq_true, beq_iff_eq] at found
          rcases found with foreign | ⟨own, init⟩
          · obtain ⟨b, v, hb, hv⟩ := (ht.2.2.2 c foreign).1
            exact ⟨c, b, v, rfl, hb, hv⟩
          · unfold initializedAt at init
            cases hc : ready.cellAt c with
            | none => simp [hc] at init
            | some b =>
              simp only [hc, Option.any_some] at init
              obtain ⟨v, hv⟩ := Option.isSome_iff_exists.mp init
              refine ⟨c, b, v, rfl, ?_, hv⟩
              have rows : t.cells[c.region]? = (linkState w display ready).cells[c.region]? := by
                rw [own]; exact ht.2.2.1
              exact (cellAt_of_rows (s := linkState w display ready) rows).trans hc
      have keyed : Keyed { t with region := pivot.id + 1 } pivot.env e.keyReads := by
        intro z hz
        have found := List.all_eq_true.mp keysOk z hz
        cases hl : pivot.env.vars.lookup z with
        | none => simp [hl] at found
        | some c =>
          simp only [hl, Option.any_some, Bool.or_eq_true, List.contains_iff_mem,
            Bool.and_eq_true, beq_iff_eq] at found
          rcases found with foreign | ⟨own, key⟩
          · obtain ⟨b, v, hb, hv, keyable⟩ := (ht.2.2.2 c foreign).2 (mem_keyCells hs hz hl)
            exact ⟨c, b, v, rfl, hb, hv, keyable⟩
          · unfold keyableAt at key
            cases hc : ready.cellAt c with
            | none => simp [hc] at key
            | some b =>
              simp only [hc, Option.any_some] at key
              cases hv : b.value with
              | none => simp [hv] at key
              | some v =>
                simp only [hv, Option.any_some] at key
                refine ⟨c, b, v, rfl, ?_, hv, key⟩
                have rows : t.cells[c.region]? = (linkState w display ready).cells[c.region]? := by
                  rw [own]; exact ht.2.2.1
                exact (cellAt_of_rows (s := linkState w display ready) rows).trans hc
      obtain ⟨f, u, run, _⟩ := decl_completes (kind := kind) (x := x) hr ha hn pivot.env _
        (sized t ht) initialized keyed
        (declChecked_ready decl (t := { t with region := pivot.id + 1 }) ht.2.2.1)
      rw [hs]
      exact ⟨f, u, run⟩
    · obtain ⟨⟨evaluate⟩⟩ := Option.isSome_iff_exists.mp found
      obtain ⟨bound, eventually⟩ := evaluate.2
      refine ⟨bound + 1, fun w hw display n hn t ht => ?_⟩
      obtain ⟨n, rfl⟩ : ∃ m, n = m + 1 := ⟨n - 1, by omega⟩
      obtain ⟨a, hl, writable⟩ :=
        declChecked_ready decl (t := { t with region := pivot.id + 1 }) ht.2.2.1
      obtain ⟨v, hv⟩ := eventually w hw n pivot.env (by omega)
      rw [hs]
      cases kind
      case var =>
        -- The initializer leaves the state as it was, so the binding is still writable.
        obtain ⟨u, run, _⟩ := writeVar_ok v hl (writable rfl) (sized t ht)
        refine ⟨.normal, u, ?_⟩
        rw [show execStmt (n + 1) pivot.env (.decl .var x e) { t with region := pivot.id + 1 } =
          (evalExpr n pivot.env e >>= fun v => writeVar pivot.env x v >>= fun _ => pure Flow.normal)
            { t with region := pivot.id + 1 } from rfl, hv, M.pure_bind, M.bind_apply, run]
        rfl
      all_goals
        obtain ⟨_, u, hu, _, _⟩ := total_initVar (W := w) (env := pivot.env) (x := x)
          (by simp [hl]) v { t with region := pivot.id + 1 } (sized t ht)
        refine ⟨.normal, u, ?_⟩
        rw [show execStmt (n + 1) pivot.env (.decl _ x e) { t with region := pivot.id + 1 } =
          (evalExpr n pivot.env e >>= fun v => initVar pivot.env x v >>= fun _ => pure Flow.normal)
            { t with region := pivot.id + 1 } from rfl, hv, M.pure_bind, M.bind_apply, hu]
        rfl
    · obtain ⟨⟨k, eq, mem⟩, _⟩ := Option.isSome_iff_exists.mp collection
      subst eq
      refine ⟨4, fun w hw display n hn t ht => ?_⟩
      obtain ⟨n, rfl⟩ : ∃ m, n = m + 3 + 1 := ⟨n - 4, by omega⟩
      obtain ⟨a, hl, writable⟩ :=
        declChecked_ready decl (t := { t with region := pivot.id + 1 }) ht.2.2.1
      obtain ⟨v, u, hv, hu, cells⟩ := CollectionKind.evalNew_ok
        (HostPromise.newCollection_read hw mem) n pivot.env _ (sized t ht)
      rw [hs]
      cases kind
      case var =>
        obtain ⟨old, hc⟩ := writable rfl
        obtain ⟨u', run, _⟩ := writeVar_ok v hl ⟨old, by rw [State.cellAt, cells]; exact hc⟩ hu
        refine ⟨.normal, u', ?_⟩
        rw [show execStmt (n + 3 + 1) pivot.env (.decl .var x k.newExpr)
            { t with region := pivot.id + 1 } =
          (evalExpr (n + 3) pivot.env k.newExpr >>= fun v =>
              writeVar pivot.env x v >>= fun _ => pure Flow.normal)
            { t with region := pivot.id + 1 } from rfl, M.bind_apply, hv]
        simp only []
        rw [M.bind_apply, run]
        rfl
      all_goals
        obtain ⟨_, u', run, _, _⟩ := total_initVar (W := w) (env := pivot.env) (x := x)
          (by simp [hl]) v u hu
        refine ⟨.normal, u', ?_⟩
        rw [show execStmt (n + 3 + 1) pivot.env (.decl _ x k.newExpr)
            { t with region := pivot.id + 1 } =
          (evalExpr (n + 3) pivot.env k.newExpr >>= fun v =>
              initVar pivot.env x v >>= fun _ => pure Flow.normal)
            { t with region := pivot.id + 1 } from rfl, M.bind_apply, hv]
        simp only []
        rw [M.bind_apply, run]
        rfl
  · rename_i code decls funs free fns hs
    simp only [Bool.and_eq_true, beq_iff_eq, List.all_eq_true] at h
    obtain ⟨lengths, declsOk⟩ := h
    refine ⟨1, fun w hw display n hn t ht => ?_⟩
    obtain ⟨n, rfl⟩ : ∃ m, n = m + 1 := ⟨n - 1, by omega⟩
    obtain ⟨u, run, _⟩ := initClosures_completes code (opaqueCells pivot.env decls funs free)
      pivot.env decls fns (funs.length + 1) { t with region := pivot.id + 1 } lengths (sized t ht)
      fun x kind hx => declChecked_ready (declsOk (x, kind) hx)
        (t := { t with region := pivot.id + 1 }) ht.2.2.1
    refine ⟨.normal, u, ?_⟩
    rw [hs, show execStmt (n + 1) pivot.env (.opaque code decls funs free (.closures fns))
      { t with region := pivot.id + 1 } =
      (initClosures code (opaqueCells pivot.env decls funs free) pivot.env decls fns
        (funs.length + 1) >>= fun _ => pure Flow.normal) { t with region := pivot.id + 1 } from rfl,
      M.bind_apply, run]
    rfl
  · rename_i hs
    refine ⟨1, fun w hw display n hn t ht => ?_⟩
    obtain ⟨n, rfl⟩ : ∃ m, n = m + 1 := ⟨n - 1, by omega⟩
    rw [hs]
    exact ⟨.normal, _, rfl⟩
  · rename_i hs
    refine ⟨1, fun w hw display n hn t ht => ?_⟩
    obtain ⟨n, rfl⟩ : ∃ m, n = m + 1 := ⟨n - 1, by omega⟩
    rw [hs]
    exact ⟨.normal, _, rfl⟩
  · contradiction

/-- After the prefix, a checked reading pivot's foreign reads are ready. -/
theorem CheckedInit.initialized {w : World} {ready : State w} {pre crossed : List LinkedUnit}
    {pivot : LinkedUnit} {A : HeapNode → Prop}
    (reads : CheckedReads ready pre crossed pivot (foreignReads pivot) A)
    (init : CheckedInit ready pre pivot) (n : Nat) :
    ∀ t, runUnits n pre ready = .ok () t → ∀ c ∈ foreignReads pivot, ReadReady pivot t c := by
  intro t run c hc
  have region := reads.regions c hc
  obtain ⟨present, initial, owners⟩ := cellReady_spec (init.cells c hc)
  refine ⟨prefix_init region.nonzero rfl pre region.pre owners ready t region.access present run
    initial, fun key => ?_⟩
  obtain ⟨keyInitial, keyOwners⟩ := keyCellReady_spec (init.keys c hc key)
  exact prefix_key region.nonzero rfl pre region.pre keyOwners ready t region.access present run
    keyInitial

/-- Agreeing on normal ends and on throws of a block extends to any suffix. -/
theorem throwsAt_append_congr {n : Nat} {a a' suffix : List LinkedUnit} {s : State W}
    (ok : ∀ t, runUnits n a s = .ok () t ↔ runUnits n a' s = .ok () t)
    (thrown : ∀ v out world view,
      ThrowsAt n a s v out world view ↔ ThrowsAt n a' s v out world view)
    (v : Val) (out : Array String) (world : Host W) (view : HeapNode → Option (Obj ⊕ Binding)) :
    ThrowsAt n (a ++ suffix) s v out world view ↔ ThrowsAt n (a' ++ suffix) s v out world view := by
  rw [throwsAt_append, throwsAt_append]
  exact or_congr (thrown v out world view) (exists_congr fun t => and_congr_left fun _ => ok t)

/-- A unit that leaves every reset state as it is can be dropped from a run. -/
theorem runUnits_idle {n : Nat} {pivot : LinkedUnit}
    (idle : ∀ t : State W, t.region = 0 → ∃ f, unitStep n pivot t = .ok f t) :
    ∀ (a b : List LinkedUnit) (s : State W), s.region = 0 →
      runUnits n (a ++ [pivot] ++ b) s = runUnits n (a ++ b) s
  | [], b, s, hs => by
    obtain ⟨f, hf⟩ := idle s hs
    simp only [List.nil_append, List.singleton_append]
    rw [runUnits_cons_apply, hf]
  | u :: a, b, s, hs => by
    simp only [List.cons_append, List.append_assoc] at *
    rw [runUnits_cons_apply, runUnits_cons_apply]
    cases h : unitStep n u s with
    | ok f t =>
      have := runUnits_idle idle a b t (runUnit_region h)
      simp only [List.append_assoc] at this
      exact this
    | throw | unknown | fuel | violated => rfl

theorem Local.of_false {r : Nat} {R : Addr → Prop} {α : Type} {m : M W α}
    (h : Local r (fun _ => False) m) : Local r R m :=
  fun s t a s' hst hm => h s t a s' ⟨hst.region, hst.region', hst.heap, hst.cells, fun _ f => f.elim⟩ hm

/-- Two linked unit lists end normally in the same states at every bound, and
above some bound with the same uncaught exceptions. -/
def RunsAgree (promises : List HostPromise) (ready : State World.probe)
    (a b : List LinkedUnit) : Prop :=
  (∀ w, HostPromise.Worlds promises w → ∀ display n (final : State w),
    runUnits n a (linkState w display ready) = .ok () final ↔ runUnits n b (linkState w display ready) = .ok () final) ∧
  ∃ bound, ∀ w, HostPromise.Worlds promises w → ∀ display n, bound ≤ n →
    ∀ v out (world : Host w) view,
    ThrowsAt n a (linkState w display ready) v out world view ↔
      ThrowsAt n b (linkState w display ready) v out world view

theorem RunsAgree.refl (promises : List HostPromise) (ready : State World.probe)
    (a : List LinkedUnit) : RunsAgree promises ready a a :=
  ⟨fun _ _ _ _ _ => Iff.rfl, 0, fun _ _ _ _ _ _ _ _ _ => Iff.rfl⟩

theorem RunsAgree.trans {promises : List HostPromise} {ready : State World.probe}
    {a b c : List LinkedUnit} (ab : RunsAgree promises ready a b)
    (bc : RunsAgree promises ready b c) : RunsAgree promises ready a c := by
  obtain ⟨okAB, boundAB, throwAB⟩ := ab
  obtain ⟨okBC, boundBC, throwBC⟩ := bc
  refine ⟨fun w hw display n final => (okAB w hw display n final).trans (okBC w hw display n final), max boundAB boundBC,
    fun w hw display n hn v out world view => ?_⟩
  exact (throwAB w hw display n (by omega) v out world view).trans
    (throwBC w hw display n (by omega) v out world view)

theorem RunsAgree.symm {promises : List HostPromise} {ready : State World.probe}
    {a b : List LinkedUnit} (ab : RunsAgree promises ready a b) : RunsAgree promises ready b a := by
  obtain ⟨ok, bound, thrown⟩ := ab
  exact ⟨fun w hw display n final => (ok w hw display n final).symm,
    bound, fun w hw display n hn v out world view => (thrown w hw display n hn v out world view).symm⟩

/-- Equal runs at every bound agree on every outcome. -/
theorem RunsAgree.of_runs {promises : List HostPromise} {ready : State World.probe}
    {a b : List LinkedUnit}
    (runs : ∀ w, HostPromise.Worlds promises w → ∀ display n,
      runUnits n a (linkState w display ready) = runUnits n b (linkState w display ready)) :
    RunsAgree promises ready a b :=
  ⟨fun w hw display n final => by rw [runs w hw display n], 0, fun w hw display n _ v out world view => by
    simp only [ThrowsAt, runs w hw display n]⟩

/-- Above some bound, two linked unit lists stop with the same effects. -/
def StopsAgree (promises : List HostPromise) (ready : State World.probe)
    (a b : List LinkedUnit) : Prop :=
  ∃ bound, ∀ w, HostPromise.Worlds promises w → ∀ display n, bound ≤ n →
    ∀ out (world : Host w) view,
    StopsAt n a (linkState w display ready) out world view ↔
      StopsAt n b (linkState w display ready) out world view

theorem StopsAgree.refl (promises : List HostPromise) (ready : State World.probe)
    (a : List LinkedUnit) : StopsAgree promises ready a a :=
  ⟨0, fun _ _ _ _ _ _ _ _ => Iff.rfl⟩

theorem StopsAgree.trans {promises : List HostPromise} {ready : State World.probe}
    {a b c : List LinkedUnit} (ab : StopsAgree promises ready a b)
    (bc : StopsAgree promises ready b c) : StopsAgree promises ready a c := by
  obtain ⟨boundAB, ab⟩ := ab
  obtain ⟨boundBC, bc⟩ := bc
  exact ⟨max boundAB boundBC, fun w hw display n hn out world view =>
    (ab w hw display n (by omega) out world view).trans (bc w hw display n (by omega) out world view)⟩

theorem StopsAgree.symm {promises : List HostPromise} {ready : State World.probe}
    {a b : List LinkedUnit} (ab : StopsAgree promises ready a b) : StopsAgree promises ready b a := by
  obtain ⟨bound, ab⟩ := ab
  exact ⟨bound, fun w hw display n hn out world view => (ab w hw display n hn out world view).symm⟩

theorem StopsAgree.of_runs {promises : List HostPromise} {ready : State World.probe}
    {a b : List LinkedUnit}
    (runs : ∀ w, HostPromise.Worlds promises w → ∀ display n,
      runUnits n a (linkState w display ready) = runUnits n b (linkState w display ready)) :
    StopsAgree promises ready a b :=
  ⟨0, fun w hw display n _ out world view => by simp only [StopsAt, runs w hw display n]⟩

/-- `RunsAgree`, and when `stops` holds also `StopsAgree`. -/
def Agrees (stops : Bool) (promises : List HostPromise) (ready : State World.probe)
    (a b : List LinkedUnit) : Prop :=
  RunsAgree promises ready a b ∧ (stops = true → StopsAgree promises ready a b)

theorem Agrees.refl (stops : Bool) (promises : List HostPromise) (ready : State World.probe)
    (a : List LinkedUnit) : Agrees stops promises ready a a :=
  ⟨RunsAgree.refl promises ready a, fun _ => StopsAgree.refl promises ready a⟩

theorem Agrees.trans {s t : Bool} {promises : List HostPromise} {ready : State World.probe}
    {a b c : List LinkedUnit} (ab : Agrees s promises ready a b) (bc : Agrees t promises ready b c) :
    Agrees (s && t) promises ready a c :=
  ⟨ab.1.trans bc.1, fun h => by
    simp only [Bool.and_eq_true] at h
    exact (ab.2 h.1).trans (bc.2 h.2)⟩

theorem Agrees.symm {s : Bool} {promises : List HostPromise} {ready : State World.probe}
    {a b : List LinkedUnit} (ab : Agrees s promises ready a b) : Agrees s promises ready b a :=
  ⟨ab.1.symm, fun h => (ab.2 h).symm⟩

theorem Agrees.weaken {promises : List HostPromise} {ready : State World.probe}
    {a b : List LinkedUnit} (ab : RunsAgree promises ready a b) : Agrees false promises ready a b :=
  ⟨ab, fun h => by cases h⟩

theorem Agrees.of_runs {promises : List HostPromise} {ready : State World.probe}
    {a b : List LinkedUnit}
    (runs : ∀ w, HostPromise.Worlds promises w → ∀ display n,
      runUnits n a (linkState w display ready) = runUnits n b (linkState w display ready)) :
    Agrees true promises ready a b :=
  ⟨RunsAgree.of_runs runs, fun _ => StopsAgree.of_runs runs⟩

/-- Two segments with the same normal completions, neither of which throws
after `pre`, end the same runs with the same uncaught exceptions. -/
theorem throwsAt_quiet_segment {n : Nat} {pre a b suffix : List LinkedUnit} (s : State W)
    (quietA : ∀ t, runUnits n pre s = .ok () t → (runUnits n a t).NoThrow)
    (quietB : ∀ t, runUnits n pre s = .ok () t → (runUnits n b t).NoThrow)
    (ok : ∀ (t u : State W), runUnits n a t = .ok () u ↔ runUnits n b t = .ok () u)
    (v : Val) (out : Array String) (world : Host W)
    (view : HeapNode → Option (Obj ⊕ Binding)) :
    ThrowsAt n (pre ++ a ++ suffix) s v out world view ↔
      ThrowsAt n (pre ++ b ++ suffix) s v out world view := by
  rw [List.append_assoc, List.append_assoc, throwsAt_append, throwsAt_append]
  refine or_congr Iff.rfl (exists_congr fun t => and_congr_right fun ht => ?_)
  have dropA : ¬ ThrowsAt n a t v out world view := fun ⟨u, run, _⟩ => by
    have := quietA t ht; rw [run] at this; exact this
  have dropB : ¬ ThrowsAt n b t v out world view := fun ⟨u, run, _⟩ => by
    have := quietB t ht; rw [run] at this; exact this
  rw [throwsAt_append, throwsAt_append]
  simp only [dropA, dropB, false_or]
  exact exists_congr fun u => and_congr_left fun _ => ok t u

/-- Two segments with the same normal completions, both of which complete
after `pre`, stop with the same effects in any suffix. -/
theorem stopsAt_complete_segment {n : Nat} {pre a b suffix : List LinkedUnit} (s : State W)
    (doneA : ∀ t, runUnits n pre s = .ok () t → ∃ u, runUnits n a t = .ok () u)
    (doneB : ∀ t, runUnits n pre s = .ok () t → ∃ u, runUnits n b t = .ok () u)
    (ok : ∀ (t u : State W), runUnits n a t = .ok () u ↔ runUnits n b t = .ok () u)
    (out : Array String) (world : Host W) (view : HeapNode → Option (Obj ⊕ Binding)) :
    StopsAt n (pre ++ a ++ suffix) s out world view ↔
      StopsAt n (pre ++ b ++ suffix) s out world view := by
  rw [List.append_assoc, List.append_assoc, stopsAt_append, stopsAt_append]
  refine or_congr Iff.rfl (exists_congr fun t => and_congr_right fun ht => ?_)
  have dropA : ¬ StopsAt n a t out world view := fun ⟨_, u, run, _⟩ => by
    obtain ⟨u', h⟩ := doneA t ht; rw [h] at run; cases run
  have dropB : ¬ StopsAt n b t out world view := fun ⟨_, u, run, _⟩ => by
    obtain ⟨u', h⟩ := doneB t ht; rw [h] at run; cases run
  rw [stopsAt_append, stopsAt_append]
  simp only [dropA, dropB, false_or]
  exact exists_congr fun u => and_congr_left fun _ => ok t u

theorem region_reset {s : State W} (h : s.region = 0) (r : Nat) :
    ({ ({ s with region := r } : State W) with region := 0 } : State W) = s := by
  cases s
  simp only at h
  subst h
  rfl

/-- An inert unit leaves every reset state as it is. -/
theorem inert_idle {n : Nat} {u : LinkedUnit} (h : u.stmt.inert = true) (hn : 1 ≤ n) (t : State W)
    (ht : t.region = 0) : ∃ f, unitStep n u t = .ok f t := by
  obtain ⟨m, rfl⟩ : ∃ m, n = m + 1 := ⟨n - 1, by omega⟩
  obtain ⟨id, st, env⟩ := u
  refine ⟨.normal, ?_⟩
  simp only [unitStep, runUnit, inRegion_result]
  cases st <;> simp only [LinkedUnit.stmt, Stmt.inert, Bool.false_eq_true] at h
  case funDecl f =>
    rw [show execStmt (m + 1) env (.funDecl f) { t with region := id + 1 } =
      .ok .normal { t with region := id + 1 } from rfl]
    exact congrArg (Res.ok _) (region_reset ht _)
  case varDecl x =>
    rw [show execStmt (m + 1) env (.varDecl x) { t with region := id + 1 } =
      .ok .normal { t with region := id + 1 } from rfl]
    exact congrArg (Res.ok _) (region_reset ht _)
  case «opaque» code decls funs free action =>
    cases decls with
    | cons _ _ => simp [Stmt.inert] at h
    | nil =>
      cases action with
      | world => simp [Stmt.inert] at h
      | closures fns =>
        cases fns with
        | cons _ _ => simp [Stmt.inert] at h
        | nil =>
          rw [show execStmt (m + 1) env (.opaque code [] funs free (.closures []))
            { t with region := id + 1 } = .ok .normal { t with region := id + 1 } from rfl]
          exact congrArg (Res.ok _) (region_reset ht _)

end CoreJS.LinkedBehavior
