import EsmSplit.CoreJS.LinkedPivotInit
import EsmSplit.CoreJS.ReadyCompletion
import EsmSplit.CoreJS.ThrowEquivalent

/-! A checked pivot preserves uncaught exceptions as well as normal outcomes,
given that it completes from every state its frame allows between units: the
rows of its region as linked, and its read bindings initialized. -/

namespace CoreJS.LinkedBehavior

variable {W : World}

/-- An isolated unit keeps the rows of region `q`. -/
theorem isolated_rows {q n : Nat} (hq : q ≠ 0) {u : LinkedUnit} (safe : IsolatedUnit q u)
    {s t : State W} {f : Flow} (access : Access [] (Outside q) s)
    (run : runUnit n u.env u.id u.stmt s = .ok f t) :
    t.heap[q]? = s.heap[q]? ∧ t.cells[q]? = s.cells[q]? := by
  obtain ⟨_, frame⟩ := isolatedFrame (w := W) hq n safe
  obtain ⟨v, hv, rfl⟩ := runUnit_ok run
  have keeps := frame.preserves { s with region := u.id + 1 } (CoreJS.LinkedBehavior.Access.withRegion access _) safe.1
  rw [hv] at keeps
  exact ⟨keeps.heap, keeps.cells⟩

theorem runUnit_region {n id : Nat} {env : Env} {st : Stmt} {s t : State W} {f : Flow}
    (run : runUnit n env id st s = .ok f t) : t.region = 0 := by
  obtain ⟨v, _, rfl⟩ := runUnit_ok run
  rfl

/-- Between units: the region is reset, the pivot's rows are as linked, and
its read bindings are initialized. -/
def PivotReady (ready : State W) (pivot : LinkedUnit) (reads : List Addr) (s : State W) : Prop :=
  s.region = 0 ∧ s.heap[pivot.id + 1]? = ready.heap[pivot.id + 1]? ∧
    s.cells[pivot.id + 1]? = ready.cells[pivot.id + 1]? ∧ ∀ a ∈ reads, CellInit s a

/-- Units isolated from region `r` keep its rows and reset the region. -/
private theorem prefix_rows {r n : Nat} (hr : r ≠ 0) :
    ∀ (us : List LinkedUnit), (∀ u ∈ us, IsolatedUnit r u) → ∀ (s t : State W),
      Access [] (Outside r) s → runUnits n us s = .ok () t →
        t.heap[r]? = s.heap[r]? ∧ t.cells[r]? = s.cells[r]? ∧ (s.region = 0 → t.region = 0)
  | [], _, s, t, _, run => by cases run; exact ⟨rfl, rfl, id⟩
  | u :: us, iso, s, t, access, run => by
    obtain ⟨flow, mid, step, tail⟩ := bind_ok run
    have isolated := iso u List.mem_cons_self
    obtain ⟨heap, cells⟩ := isolated_rows hr isolated access step
    obtain ⟨heap', cells', region'⟩ := prefix_rows hr us
      (fun v hv => iso v (List.mem_cons_of_mem _ hv)) mid t
      (isolated_access hr isolated access step) tail
    exact ⟨heap'.trans heap, cells'.trans cells, fun _ => region' (runUnit_region step)⟩

private theorem put_region {s : State W} (h : s.region = 0) (r : Nat) (H : Array Obj)
    (C : Array Binding) :
    ({ ({ s with region := r } : State W).put r H C with region := 0 } : State W) = s.put r H C := by
  cases s
  simp only at h
  subst h
  rfl

theorem CommuteOn.mono {α β : Type} {P Q : State W → Prop} {A : M W α} {B : M W β}
    (h : CommuteOn P A B) (imp : ∀ s, Q s → P s) : CommuteOn Q A B :=
  fun s hs => h s (imp s hs)

/-- A checked reading pivot that completes ends with the same uncaught
exceptions in both orders. With no reads this is the plain pivot. -/
theorem checkedReads_throw {ready : State W} {pre crossed suffix : List LinkedUnit}
    {pivot : LinkedUnit} {reads : List Addr} (n : Nat)
    (localStep : Local (pivot.id + 1) (· ∈ reads) (execStmt n pivot.env pivot.stmt : M W Flow))
    (checks : CheckedReads ready pre crossed pivot reads) (region0 : ready.region = 0)
    (hinit : ∀ t, runUnits n pre ready = .ok () t → ∀ a ∈ reads, CellInit t a)
    (completes : ∀ t : State W, PivotReady ready pivot reads t →
      ∃ f u, execStmt n pivot.env pivot.stmt { t with region := pivot.id + 1 } = .ok f u)
    (v : Val) (out : Array String) (world : Host W) :
    ThrowsAt n (pre ++ crossed ++ [pivot] ++ suffix) ready v out world ↔
      ThrowsAt n (pre ++ [pivot] ++ crossed ++ suffix) ready v out world := by
  have hr : pivot.id + 1 ≠ 0 := by omega
  let P : State W → Prop := fun s => ReadsAccess pivot reads s ∧ PivotReady ready pivot reads s
  have hprefix : ∀ t, runUnits n pre ready = .ok () t → P t := by
    intro t run
    obtain ⟨heap, cells, region⟩ := prefix_rows hr pre
      (fun u hu => checks.pivot.scope u (List.mem_append_left _ hu)) ready t checks.pivot.access run
    exact ⟨checks.prefix n t run, region region0, heap, cells, hinit t run⟩
  have hkeep : ∀ u ∈ crossed, ∀ t t' f, P t → unitStep n u t = .ok f t' → P t' := by
    intro u hu t t' f ht run
    have own := checks.pivot.scope u (List.mem_append_right _ hu)
    obtain ⟨heap, cells⟩ := isolated_rows hr own ht.1.1 run
    obtain ⟨_, heap0, cells0, init⟩ := ht.2
    refine ⟨checks.keep n u hu t t' f ht.1 run, runUnit_region run, heap.trans heap0,
      cells.trans cells0, fun a ha => ?_⟩
    have region := checks.regions a ha
    obtain ⟨b, x, hb, hx⟩ := init a ha
    exact ⟨b, x, (isolated_cellAt region.nonzero (region.crossed u hu) (ht.1.2 a ha) run rfl).trans hb,
      hx⟩
  have hcomm :
      ∀ u ∈ crossed,
        CommuteOn P (unitStep n pivot) (unitStep n u) ∧
          CommuteOn P (unitStep n u) (unitStep n pivot) :=
    fun u hu => ⟨CommuteOn.mono (local_frame_units_commuteOn localStep (checks.frame n hu))
        fun _ h => h.1,
      CommuteOn.mono (frame_local_units_commuteOn localStep (checks.frame n hu)) fun _ h => h.1⟩
  have completes' : ∀ t, P t → ∃ f H C, unitStep n pivot t = .ok f (t.put (pivot.id + 1) H C) := by
    intro t ht
    obtain ⟨f, u, hu⟩ := completes t ht.2
    obtain ⟨H, C, rfl, _⟩ := localStep _ _ f u (Sees.refl rfl) hu
    refine ⟨f, H, C, ?_⟩
    rw [← put_region ht.2.1]
    exact runUnit_of hu
  have replace : ∀ u ∈ crossed, ∀ t, P t → ∀ H C,
      unitStep n u (t.put (pivot.id + 1) H C) = (unitStep n u t).put (pivot.id + 1) H C :=
    fun u hu t ht H C => FramesAt.runUnit_replace (checks.frame n hu t ht.1) H C
  exact runUnits_pivot_throw n (pivot.id + 1) pre crossed suffix pivot P ready hprefix hkeep hcomm
    completes' replace v out world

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

/-- A moved unit that completes at every fuel above a bound, from every state
its frame allows between units. -/
def completionChecked (intrinsics : List StableIntrinsic) (ready : State World.probe)
    (reads : List Addr) (pivot : LinkedUnit) : Bool :=
  (ready.heap[pivot.id + 1]?).isSome && (ready.cells[pivot.id + 1]?).isSome &&
    match pivot.stmt with
    | .decl kind x e =>
      declChecked ready pivot kind x &&
        ((e.total && e.allocOnly && readsChecked ready pivot reads e) ||
          (kind != .var && (pureInitializer? intrinsics e).isSome))
    | .opaque _ decls _ _ (.closures fns) =>
      decls.length == fns.length && decls.all fun (x, kind) => declChecked ready pivot kind x
    | .funDecl _ | .varDecl _ => true
    | _ => false

theorem completionChecked_sound {intrinsics : List StableIntrinsic} {ready : State World.probe}
    {reads : List Addr} {pivot : LinkedUnit}
    (h : completionChecked intrinsics ready reads pivot = true) :
    ∃ bound, ∀ w, StableIntrinsic.Worlds intrinsics w → ∀ n, bound ≤ n →
      ∀ t : State w, PivotReady (linkState w ready) pivot reads t →
        ∃ f u, execStmt n pivot.env pivot.stmt { t with region := pivot.id + 1 } = .ok f u := by
  unfold completionChecked at h
  simp only [Bool.and_eq_true] at h
  obtain ⟨⟨heapRow, cellRow⟩, h⟩ := h
  have sized : ∀ {w} (t : State w), PivotReady (linkState w ready) pivot reads t →
      Sized { t with region := pivot.id + 1 } := by
    intro w t ht
    obtain ⟨_, heap, cells, _⟩ := ht
    exact ⟨by simpa [heap, linkState] using heapRow, by simpa [cells, linkState] using cellRow⟩
  split at h
  · rename_i kind x e hs
    simp only [Bool.and_eq_true, Bool.or_eq_true] at h
    obtain ⟨decl, total | pure⟩ := h
    · obtain ⟨⟨hr, ha⟩, readsOk⟩ := total
      refine ⟨e.need + 1, fun w hw n hn t ht => ?_⟩
      have initialized : Initialized { t with region := pivot.id + 1 } pivot.env e.readsNow := by
        intro z hz
        have found := List.all_eq_true.mp readsOk z hz
        cases hl : pivot.env.vars.lookup z with
        | none => simp [hl] at found
        | some c =>
          simp only [hl, Option.any_some, Bool.or_eq_true, List.contains_iff_mem,
            Bool.and_eq_true, beq_iff_eq] at found
          rcases found with foreign | ⟨own, init⟩
          · obtain ⟨b, v, hb, hv⟩ := ht.2.2.2 c foreign
            exact ⟨c, b, v, rfl, hb, hv⟩
          · unfold initializedAt at init
            cases hc : ready.cellAt c with
            | none => simp [hc] at init
            | some b =>
              simp only [hc, Option.any_some] at init
              obtain ⟨v, hv⟩ := Option.isSome_iff_exists.mp init
              refine ⟨c, b, v, rfl, ?_, hv⟩
              have rows : t.cells[c.region]? = (linkState w ready).cells[c.region]? := by
                rw [own]; exact ht.2.2.1
              exact (cellAt_of_rows (s := linkState w ready) rows).trans hc
      obtain ⟨f, u, run, _⟩ := decl_completes (kind := kind) (x := x) hr ha hn pivot.env _
        (sized t ht) initialized
        (declChecked_ready decl (t := { t with region := pivot.id + 1 }) ht.2.2.1)
      rw [hs]
      exact ⟨f, u, run⟩
    · simp only [Bool.and_eq_true, bne_iff_ne, ne_eq] at pure
      obtain ⟨notVar, found⟩ := pure
      obtain ⟨⟨evaluate⟩⟩ := Option.isSome_iff_exists.mp found
      obtain ⟨bound, eventually⟩ := evaluate.2
      refine ⟨bound + 1, fun w hw n hn t ht => ?_⟩
      obtain ⟨n, rfl⟩ : ∃ m, n = m + 1 := ⟨n - 1, by omega⟩
      obtain ⟨a, hl, _⟩ := declChecked_ready decl (t := { t with region := pivot.id + 1 }) ht.2.2.1
      obtain ⟨v, hv⟩ := eventually w hw n pivot.env (by omega)
      obtain ⟨_, u, hu, _, _⟩ := total_initVar (W := w) (env := pivot.env) (x := x)
        (by simp [hl]) v { t with region := pivot.id + 1 } (sized t ht)
      refine ⟨.normal, u, ?_⟩
      rw [hs]
      cases kind
      case var => exact (notVar rfl).elim
      all_goals
        rw [show execStmt (n + 1) pivot.env (.decl _ x e) { t with region := pivot.id + 1 } =
          (evalExpr n pivot.env e >>= fun v => initVar pivot.env x v >>= fun _ => pure Flow.normal)
            { t with region := pivot.id + 1 } from rfl, hv, M.pure_bind, M.bind_apply, hu]
        rfl
  · rename_i code decls funs free fns hs
    simp only [Bool.and_eq_true, beq_iff_eq, List.all_eq_true] at h
    obtain ⟨lengths, declsOk⟩ := h
    refine ⟨1, fun w hw n hn t ht => ?_⟩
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
    refine ⟨1, fun w hw n hn t ht => ?_⟩
    obtain ⟨n, rfl⟩ : ∃ m, n = m + 1 := ⟨n - 1, by omega⟩
    rw [hs]
    exact ⟨.normal, _, rfl⟩
  · rename_i hs
    refine ⟨1, fun w hw n hn t ht => ?_⟩
    obtain ⟨n, rfl⟩ : ∃ m, n = m + 1 := ⟨n - 1, by omega⟩
    rw [hs]
    exact ⟨.normal, _, rfl⟩
  · contradiction

end CoreJS.LinkedBehavior
