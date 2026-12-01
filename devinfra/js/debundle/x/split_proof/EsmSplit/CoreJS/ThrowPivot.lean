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

end CoreJS.LinkedBehavior
