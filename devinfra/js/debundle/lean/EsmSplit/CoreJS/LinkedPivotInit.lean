import EsmSplit.CoreJS.LinkedPivotReads
import EsmSplit.CoreJS.QuietAhead

/-! A reading pivot cannot throw at its new position. Each binding it reads
exists in the linked state, and its declaring unit runs earlier. The other
earlier units are isolated from that binding's region, so they keep it as it
is. Once the declarer has completed, the binding is initialized, and a ready
initializer over initialized bindings does not throw. -/

namespace CoreJS.LinkedBehavior

/-- `u` is a lexical allocation-only declaration of the binding at `c`. -/
def declaresCell (c : Addr) (u : LinkedUnit) : Bool :=
  match u.stmt with
  | .decl kind x e => kind != .var && e.allocOnly && u.env.vars.lookup x == some c
  | _ => false

theorem declaresCell_spec {c : Addr} {u : LinkedUnit} (h : declaresCell c u = true) :
    ∃ kind x e, u.stmt = .decl kind x e ∧ kind ≠ .var ∧ e.allocOnly = true ∧
      u.env.vars.lookup x = some c := by
  unfold declaresCell at h
  split at h
  · rename_i kind x e hs
    simp only [Bool.and_eq_true, bne_iff_ne, ne_eq, beq_iff_eq] at h
    exact ⟨kind, x, e, hs, h.1.1, h.1.2, h.2⟩
  · contradiction

/-- A lexical declaration of a ready initializer whose reads all resolve outside its region. -/
def readyPivot (u : LinkedUnit) : Bool :=
  match u.stmt with
  | .decl kind _ e =>
    kind != .var && e.ready && e.allocOnly &&
      e.readsNow.all fun z => (u.env.vars.lookup z).any (·.region != u.id + 1)
  | _ => false

theorem readyPivot_spec {u : LinkedUnit} (h : readyPivot u = true) :
    ∃ kind x e, u.stmt = .decl kind x e ∧ kind ≠ .var ∧ e.ready = true ∧ e.allocOnly = true ∧
      ∀ z ∈ e.readsNow, ∃ c, u.env.vars.lookup z = some c ∧ c ∈ foreignReads u := by
  unfold readyPivot at h
  split at h
  · rename_i kind x e hs
    simp only [Bool.and_eq_true, bne_iff_ne, ne_eq, List.all_eq_true] at h
    refine ⟨kind, x, e, hs, h.1.1.1, h.1.1.2, h.1.2, fun z hz => ?_⟩
    have found := h.2 z hz
    cases hl : u.env.vars.lookup z with
    | none => simp [hl] at found
    | some c =>
      refine ⟨c, rfl, ?_⟩
      simp only [hl, Option.any_some, bne_iff_ne, ne_eq] at found
      obtain ⟨id, stmt, env⟩ := u
      simp only [LinkedUnit.stmt] at hs
      subst hs
      simp only [foreignReads, List.mem_filter, List.mem_filterMap, bne_iff_ne, ne_eq]
      exact ⟨⟨z, hz, hl⟩, found⟩
  · contradiction

/-- The binding at `c` exists in the linked state, and is initialized there
(a `var`) or by its own region's lexical declaration among the units placed
before the pivot. Every other unit of that region declares it too. -/
def cellReady {w : World} (ready : State w) (pre : List LinkedUnit) (c : Addr) : Bool :=
  (ready.cellAt c).isSome &&
    ((ready.cellAt c).any (·.value.isSome) ||
      pre.any fun u => u.id + 1 == c.region && declaresCell c u) &&
    pre.all fun u => u.id + 1 != c.region || declaresCell c u

def CellInit {w : World} (s : State w) (c : Addr) : Prop :=
  ∃ b v, s.cellAt c = some b ∧ b.value = some v

theorem cellReady_spec {w : World} {ready : State w} {pre : List LinkedUnit} {c : Addr}
    (h : cellReady ready pre c = true) :
    (∃ b, ready.cellAt c = some b) ∧
      (CellInit ready c ∨ pre.any (fun u => u.id + 1 == c.region && declaresCell c u) = true) ∧
      ∀ u ∈ pre, u.id + 1 = c.region → declaresCell c u = true := by
  simp only [cellReady, Bool.and_eq_true, Bool.or_eq_true, List.all_eq_true, bne_iff_ne,
    ne_eq] at h
  obtain ⟨⟨present, initial⟩, owners⟩ := h
  refine ⟨Option.isSome_iff_exists.mp present, ?_, fun u hu owner => ?_⟩
  · rcases initial with here | later
    · left
      cases hc : ready.cellAt c with
      | none => simp [hc] at here
      | some b =>
        simp only [hc, Option.any_some, Option.isSome_iff_exists] at here
        obtain ⟨v, hv⟩ := here
        exact ⟨b, v, hc, hv⟩
    · exact Or.inr later
  · rcases owners u hu with away | declares
    · exact (away owner).elim
    · exact declares

/-- The checked facts that keep a reading pivot out of every TDZ. -/
structure CheckedInit {w : World} (ready : State w) (pre : List LinkedUnit) (pivot : LinkedUnit) :
    Prop where
  pivotReady : readyPivot pivot = true
  cells : ∀ c ∈ foreignReads pivot, cellReady ready pre c = true

theorem CheckedInit.forWorld {ready : State World.probe} {pre pivot}
    (checks : CheckedInit ready pre pivot) (w : World) :
    CheckedInit (linkState w ready) pre pivot :=
  ⟨checks.pivotReady, checks.cells⟩

def checkInit? {w : World} (ready : State w) (pre : List PreparedUnit) (pivot : LinkedUnit) :
    Option (PLift (CheckedInit ready (pre.map (·.unit)) pivot)) :=
  if hp : readyPivot pivot = true then
    if hc : (foreignReads pivot).all (cellReady ready (pre.map (·.unit))) then
      some ⟨hp, fun c hc' => List.all_eq_true.mp hc c hc'⟩
    else none
  else none


/-- A unit isolated from the binding's region keeps the binding as it is. -/
theorem isolated_cellAt {w : World} {q n : Nat} (hq : q ≠ 0) {u : LinkedUnit}
    (safe : IsolatedUnit q u) {s t : State w} {f : Flow} (access : Access [] (Outside q) s)
    (run : runUnit n u.env u.id u.stmt s = .ok f t) {c : Addr} (hc : c.region = q) :
    t.cellAt c = s.cellAt c := by
  have frame :=
    (evaluatorFrames w hq (R := fun _ => False) (fun _ _ h => h) n).stmt [] _ u.stmt safe.2
  rw [capture_faithful n u.env u.stmt u.stmt.free (fun _ h => h)] at frame
  obtain ⟨v, hv, rfl⟩ := runUnit_ok run
  have keeps := frame.preserves { s with region := u.id + 1 }
    ⟨access.handed, access.supplied, fun src dst hsrc edge => by
      cases edge with
      | obj ho hm => exact access.closed _ _ hsrc (.obj ho hm)
      | cell hc' hm => exact access.closed _ _ hsrc (.cell hc' hm)⟩ safe.1
  rw [hv] at keeps
  change (v.cells[c.region]?).bind (·[c.index]?) = (s.cells[c.region]?).bind (·[c.index]?)
  rw [hc, keeps.cells]

/-- Through the prefix the read binding exists, the region stays closed, and
the binding is initialized once its declarer has run. -/
theorem prefix_init {w : World} {q n : Nat} (hq : q ≠ 0) {c : Addr} (hc : c.region = q)
    (pre : List LinkedUnit) (units : ∀ u ∈ pre, PrefixUnit q u)
    (owners : ∀ u ∈ pre, u.id + 1 = q → declaresCell c u = true) :
    ∀ (us : List LinkedUnit), (∀ u ∈ us, u ∈ pre) → ∀ (s t : State w),
      Access [] (Outside q) s → (∃ b, s.cellAt c = some b) →
        runUnits n us s = .ok () t →
          (CellInit s c ∨ us.any (fun u => u.id + 1 == q && declaresCell c u) = true) →
            CellInit t c := by
  intro us
  induction us with
  | nil =>
    intro _ s t _ _ run init
    cases run
    simpa using init
  | cons u us ih =>
    intro inPre s t access present run init
    obtain ⟨flow, mid, step, tail⟩ := bind_ok run
    have hu := inPre u List.mem_cons_self
    rcases units u hu with isolated | ⟨owner, owns⟩
    · have same := isolated_cellAt hq isolated access step hc
      refine ih (fun v hv => inPre v (List.mem_cons_of_mem _ hv)) mid t
        (isolated_access hq isolated access step) (by rw [same]; exact present) tail ?_
      rcases init with ⟨b, v, hb, hv⟩ | declares
      · exact Or.inl ⟨b, v, by rw [same]; exact hb, hv⟩
      · simp only [List.any_cons, Bool.or_eq_true] at declares
        rcases declares with here | later
        · simp only [Bool.and_eq_true, beq_iff_eq] at here
          exact (isolated.1 here.1).elim
        · exact Or.inr later
    · obtain ⟨kind, x, e, hs, hk, ha, hl⟩ := declaresCell_spec (owners u hu owner)
      obtain ⟨b, hb⟩ := present
      obtain ⟨v, hv, rfl⟩ := runUnit_ok step
      have hv' : execStmt n u.env (.decl kind x e) { s with region := u.id + 1 } = .ok flow v := by
        rw [← hs]; exact hv
      obtain ⟨b', value, hb', hval⟩ := decl_initializes (s := { s with region := u.id + 1 }) hk ha hl hb hv'
      have accessMid : Access [] (Outside q) { v with region := 0 } := by
        have before : Access [] (Outside (u.id + 1)) s := by rw [owner]; exact access
        have after := owns.access before step
        rw [owner] at after
        exact after
      exact ih (fun v hv => inPre v (List.mem_cons_of_mem _ hv)) _ t accessMid ⟨b', hb'⟩ tail
        (Or.inl ⟨b', value, hb', hval⟩)

/-- At its new position, after any successful run of the units placed before
it, a checked reading pivot does not throw. -/
theorem checkedInit_noThrow {w : World} {ready : State w} {pre crossed : List LinkedUnit}
    {pivot : LinkedUnit} (reads : CheckedReads ready pre crossed pivot (foreignReads pivot))
    (init : CheckedInit ready pre pivot) (n : Nat) (t : State w)
    (run : runUnits n pre ready = .ok () t) : (unitStep n pivot t).NoThrow := by
  obtain ⟨kind, x, e, hs, hk, hr, ha, resolved⟩ := readyPivot_spec init.pivotReady
  have initialized : Initialized t pivot.env e.readsNow := by
    intro z hz
    obtain ⟨c, hl, hc⟩ := resolved z hz
    have region := reads.regions c hc
    obtain ⟨present, initial, owners⟩ := cellReady_spec (init.cells c hc)
    obtain ⟨b, v, hb, hv⟩ :=
      prefix_init region.nonzero rfl pre region.pre owners pre (fun _ h => h) ready t
        region.access present run initial
    exact ⟨c, b, v, hl, hb, hv⟩
  unfold unitStep
  apply runUnit_noThrow
  rw [hs]
  exact decl_noThrow (x := x) hk hr ha n pivot.env { t with region := pivot.id + 1 } initialized

/-- Units isolated from region `r` keep every binding there. -/
theorem prefix_cells {w : World} {r n : Nat} (hr : r ≠ 0) :
    ∀ (us : List LinkedUnit), (∀ u ∈ us, IsolatedUnit r u) → ∀ (s t : State w),
      Access [] (Outside r) s → runUnits n us s = .ok () t →
        ∀ c, c.region = r → t.cellAt c = s.cellAt c
  | [], _, s, t, _, run, _, _ => by cases run; rfl
  | u :: us, iso, s, t, access, run, c, hc => by
    obtain ⟨flow, mid, step, tail⟩ := bind_ok run
    have isolated := iso u List.mem_cons_self
    rw [prefix_cells hr us (fun v hv => iso v (List.mem_cons_of_mem _ hv)) mid t
      (isolated_access hr isolated access step) tail c hc]
    exact isolated_cellAt hr isolated access step hc

/-- A `var` declaration of a ready initializer whose binding and reads are
its own, initialized at link (a `var` binding is). -/
def varPivot {w : World} (ready : State w) (u : LinkedUnit) : Bool :=
  let ownInit (a : Addr) : Bool :=
    a.region == u.id + 1 && (ready.cellAt a).any (·.value.isSome)
  match u.stmt with
  | .decl .var x e =>
    e.ready && e.allocOnly &&
      (u.env.vars.lookup x).any (fun a =>
        a.region == u.id + 1 && (ready.cellAt a).any (fun b => b.value.isSome && b.mutable)) &&
      e.readsNow.all fun z => (u.env.vars.lookup z).any ownInit
  | .opaque _ decls _ _ (.closures _) =>
    decls.all fun (x, kind) =>
      kind != .var ||
        (u.env.vars.lookup x).any (fun a =>
          a.region == u.id + 1 && (ready.cellAt a).any (fun b => b.value.isSome && b.mutable))
  | _ => false

private theorem writable_of_ready {w : World} {ready t : State w} {a : Addr} {r : Nat}
    (same : ∀ c, c.region = r → t.cellAt c = ready.cellAt c) (hr : a.region = r)
    (cell : ∃ b, ready.cellAt a = some b ∧ b.value.isSome = true ∧ b.mutable = true) :
    Writable t a := by
  obtain ⟨⟨value, mutable⟩, hb, isInit, isMutable⟩ := cell
  obtain ⟨old, hold⟩ := Option.isSome_iff_exists.mp isInit
  simp only at hold isMutable
  subst hold isMutable
  exact ⟨old, (same a hr).trans hb⟩

/-- A checked `var` pivot does not throw from a state that keeps the linked
bindings of its region: its binding and the bindings it reads. -/
theorem varPivot_noThrow {w : World} {ready : State w} {pivot : LinkedUnit}
    (ok : varPivot ready pivot = true) (n : Nat) {t : State w}
    (same : ∀ c, c.region = pivot.id + 1 → t.cellAt c = ready.cellAt c) :
    (unitStep n pivot t).NoThrow := by
  unfold varPivot at ok
  split at ok
  · rename_i x e hs
    simp only [Bool.and_eq_true, List.all_eq_true, Option.any_eq_true, beq_iff_eq] at ok
    obtain ⟨⟨⟨hr, ha⟩, a, hl, hown, cell⟩, reads⟩ := ok
    unfold unitStep
    apply runUnit_noThrow
    rw [hs]
    refine varDecl_noThrow (s := { t with region := pivot.id + 1 }) hr ha n pivot.env ?_ hl ?_
    · intro z hz
      obtain ⟨c, hlc, hcr, init⟩ := reads z hz
      obtain ⟨b, hb, hv⟩ := init
      obtain ⟨v, hv⟩ := Option.isSome_iff_exists.mp hv
      exact ⟨c, b, v, hlc, (same c hcr).trans hb, hv⟩
    · exact writable_of_ready same hown cell
  · rename_i code decls funs free fns hs
    simp only [List.all_eq_true, Bool.or_eq_true, bne_iff_ne, ne_eq, Option.any_eq_true,
      Bool.and_eq_true, beq_iff_eq] at ok
    unfold unitStep
    apply runUnit_noThrow
    rw [hs]
    cases n with
    | zero => unfold execStmt; trivial
    | succ n =>
      unfold execStmt
      refine noThrow_bind (initClosures_noThrow _ _ _ _ _ _ _ fun x hx => ?_)
        fun _ _ _ => noThrow_pure _ _
      rcases ok (x, .var) hx with away | ⟨a, hl, hown, cell⟩
      · exact (away rfl).elim
      · exact ⟨a, hl, writable_of_ready same hown cell⟩
  · contradiction

/-- A checked `var` pivot does not throw after any successful run of the
units before it: they are isolated from its region, so its binding and the
bindings it reads keep their linked values. -/
theorem checkedVar_noThrow {w : World} {ready : State w} {pre crossed : List LinkedUnit}
    {pivot : LinkedUnit} (checks : CheckedPivot ready pre crossed pivot)
    (ok : varPivot ready pivot = true) (n : Nat) (t : State w)
    (run : runUnits n pre ready = .ok () t) : (unitStep n pivot t).NoThrow :=
  varPivot_noThrow ok n (prefix_cells (n := n) (by omega : pivot.id + 1 ≠ 0) pre
    (fun u hu => checks.scope u (List.mem_append_left _ hu)) ready t checks.access run)

/-- A lexical declaration whose initializer evaluates without touching state. -/
def pureDecl (intrinsics : List StableIntrinsic) : Stmt → Bool
  | .decl kind _ e => kind != .var && (pureInitializer? intrinsics e).isSome
  | _ => false

theorem pureDecl_noThrow {intrinsics : List StableIntrinsic} {st : Stmt}
    (h : pureDecl intrinsics st = true) {w : World} (hw : StableIntrinsic.Worlds intrinsics w)
    (n : Nat) (env : Env) (s : State w) : (execStmt n env st s).NoThrow := by
  cases st <;> simp only [pureDecl, Bool.false_eq_true] at h
  rename_i kind x e
  simp only [Bool.and_eq_true, bne_iff_ne, ne_eq] at h
  obtain ⟨⟨evaluate⟩⟩ := Option.isSome_iff_exists.mp h.2
  cases n with
  | zero => unfold execStmt; trivial
  | succ n =>
    cases kind
    case var => exact (h.1 rfl).elim
    all_goals
      unfold execStmt
      refine noThrow_bind ?_ fun v s1 _ =>
        noThrow_bind (neverThrows_initVar _ _ _ s1) fun _ _ _ => noThrow_pure _ _
      rcases evaluate.1 w hw n env with fuel | ⟨v, value⟩
      · rw [fuel]; trivial
      · rw [value]; trivial

end CoreJS.LinkedBehavior
