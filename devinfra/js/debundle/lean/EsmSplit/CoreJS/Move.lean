module

public import EsmSplit.CoreJS.MoveLocal

@[expose] public section

namespace CoreJS

variable {W : World}

/-- An inert statement leaves the entire current state intact when it runs. -/
theorem execStmt_inert {env : Env} {st : Stmt} (hst : st.inert = true)
    (n : Nat) (s : State W) : execStmt (n + 1) env st s = .ok .normal s := by
  cases st with
  | «opaque» code decls funs free run =>
    cases decls with
    | cons => simp [Stmt.inert] at hst
    | nil =>
      cases run with
      | world => simp [Stmt.inert] at hst
      | closures fns =>
        cases fns with
        | cons => simp [Stmt.inert] at hst
        | nil =>
          unfold execStmt; rfl
  | _ =>
    first
    | (unfold execStmt; rfl)
    | simp [Stmt.inert] at hst

theorem inert_unit {n id : Nat} {env : Env} {st : Stmt} (hst : st.inert = true) {u s' : State W}
    {f : Flow} (h : runUnit n env id st u = .ok f s') :
    f = .normal ∧
      s' = { u with region := 0 } ∧
      ∀ x : State W, runUnit n env id st x = .ok .normal { x with region := 0 } := by
  obtain ⟨u0, hu0, rfl⟩ := runUnit_ok h
  cases n with
  | zero =>
    unfold execStmt at hu0; cases hu0
  | succ
    n =>
    have hrun : ∀ x : State W, execStmt (n + 1) env st x = .ok .normal x := execStmt_inert hst n
    rw [hrun] at hu0
    cases hu0
    exact ⟨rfl, rfl, fun x => runUnit_of (s := x) (u := { x with region := id + 1 }) (hrun _)⟩

theorem commute_inert {n i j : Nat} {e1 e2 : Env} {st1 st2 : Stmt} (h2 : st2.inert = true) :
    Commute (runUnit n e1 i st1 : M W Flow) (runUnit n e2 j st2) := by
  intro s u s' a b ha hb
  obtain ⟨rfl, rfl, hall⟩ := inert_unit h2 hb
  refine ⟨_, hall s, ?_⟩
  rw [runUnit_region, ha]
  exact congrArg _ (runUnit_region_zero ha)

theorem inert_commute {n i j : Nat} {e1 e2 : Env} {st1 st2 : Stmt} (h1 : st1.inert = true) :
    Commute (runUnit n e1 i st1 : M W Flow) (runUnit n e2 j st2) := by
  intro s u s' a b ha hb
  obtain ⟨rfl, rfl, hall⟩ := inert_unit h1 ha
  rw [runUnit_region] at hb
  refine ⟨s', hb, ?_⟩
  rw [hall s']
  exact congrArg _ (runUnit_region_zero hb).symm

/-! ## Which pairs may change their order -/

theorem mayMove_symm (a b : Stmt) : mayMove a b = mayMove b a := by
  unfold mayMove
  rcases a.allocs with _ | ⟨xs, rs⟩ <;> rcases b.allocs with _ | ⟨ys, rs'⟩ <;>
    simp only [Bool.or_comm, Bool.and_comm]

theorem allocs_eq {s : Stmt} {xs rs : List Name} (h : s.allocs = some (xs, rs)) :
    (∃ k x e, s = .decl k x e ∧ e.allocOnly = true ∧ xs = [x] ∧ rs = e.readsNow) ∨
      ∃ code decls funs free fns,
        s = .opaque code decls funs free (.closures fns) ∧
          xs = decls.map (·.1) ++ funs.map (·.1) ∧ rs = [] := by
  cases s <;> simp only [Stmt.allocs, reduceCtorEq] at h
  case decl k x e =>
    by_cases he : e.allocOnly = true
    · simp only [he, ↓reduceIte, Option.some.injEq, Prod.mk.injEq] at h
      exact .inl ⟨k, x, e, rfl, he, h.1.symm, h.2.symm⟩
    · simp [he] at h
  case «opaque» code decls funs free run =>
    cases run with
    | world => simp at h
    | closures fns =>
      simp only [Option.some.injEq, Prod.mk.injEq] at h
      exact .inr ⟨code, decls, funs, free, fns, rfl, h.1.symm, h.2.symm⟩

theorem decl_binding_names {k : DeclKind} {x z : Name} {e : Expr} :
    z ∈ (Stmt.decl k x e).bindings.map (·.1) ↔ z = x := by
  cases k <;>
    simp [Stmt.bindings, varNamesOf, Stmt.varNames, lexDecls, List.eraseDups, List.eraseDupsBy,
      List.eraseDupsBy.loop]

/-! ## The bindings of the bundle are in the regions of their statements -/

theorem newCells_regions :
    ∀ (bs : List (Name × Binding)) {s s' : State W} {frame : List (Name × Addr)},
      newCells bs s = .ok frame s' → (∀ p ∈ frame, p.2.region = s.region) ∧ s'.region = s.region
  | [], s, s', frame, h => by
    unfold newCells at h; cases h; simp
  | (x, b) :: rest, s, s', frame, h => by
    unfold newCells at h
    obtain ⟨c, t1, hc, h⟩ := bind_ok h
    obtain ⟨tail, t2, ht, h⟩ := bind_ok h
    cases h
    have hc' := newCell_region hc
    have ht1 : t1.region = s.region := by
      unfold newCell at hc; split at hc
      · cases hc; rfl
      · cases hc
    obtain ⟨ih1, ih2⟩ := newCells_regions rest ht
    refine ⟨fun p hp => ?_, ih2.trans ht1⟩
    rcases List.mem_cons.1 hp with rfl | hp
    · exact hc'
    · exact (ih1 p hp).trans ht1

theorem declareTops_regions :
    ∀ (tops : List (Nat × Stmt)) {s s' : State W} {frames : List (Nat × List (Name × Addr))},
      declareTops tops s = .ok frames s' → ∀ q ∈ frames, ∀ p ∈ q.2, p.2.region = q.1 + 1
  | [], s, s', frames, h => by
    unfold declareTops at h; cases h; simp
  | (id, stmt) :: rest, s, s', frames, h => by
    unfold declareTops at h
    obtain ⟨frame, t1, hframe, h⟩ := bind_ok h
    obtain ⟨tail, t2, htail, h⟩ := bind_ok h
    cases h
    intro q hq p hp
    rcases List.mem_cons.1 hq with rfl | hq
    · unfold inRegion at hframe
      obtain ⟨_, u0, hu0, hframe⟩ := bind_ok hframe
      cases hu0
      obtain ⟨fr, u1, hu1, hframe⟩ := bind_ok hframe
      obtain ⟨_, u2, hu2, hframe⟩ := bind_ok hframe
      cases hframe
      exact (newCells_regions _ hu1).1 p hp
    · exact declareTops_regions rest htail q hq p hp

/-- A name of the bundle's scope means the binding of the statement that declares it, in that statement's region. -/
theorem bundleEnv_lookup {ss : List Stmt} {B : EsmSplit.Bundle}
    {frames : List (Nat × List (Name × Addr))} (hfp : FootprintsOfSyntax ss B)
    (hF : FramesOf ((List.range ss.length).zip ss) frames)
    (hreg : ∀ q ∈ frames, ∀ p ∈ q.2, p.2.region = q.1 + 1) (hud : EsmSplit.UniqueDefs B) {z : Name}
    {c : Addr} (h : (bundleEnv ss frames).vars.lookup z = some c) :
    ∃ k < ss.length, z ∈ (B.stmt k).defs ∧ c.region = k + 1 := by
  have hbody : ∀ p, p ∈ (bundleModule ss).body ↔ p.1 < ss.length ∧ ss[p.1]? = some p.2 := by
    intro p
    show p ∈ (List.range ss.length).zip ss ↔ _
    rw [← filterMap_numbered_range, mem_numbered, List.mem_range]
  have h' : ((bundleModule ss).scope frames).lookup z = some c := by simpa [bundleEnv] using h
  by_cases hd : ∃ k < ss.length, z ∈ (B.stmt k).defs
  · obtain ⟨k, hk, hz⟩ := hd
    refine ⟨k, hk, hz, ?_⟩
    rw [scope_lookup_decl hfp hF hud ⟨(k, ss[k]), (hbody _).2 ⟨hk, by simp [hk]⟩, rfl⟩ hk hz] at h'
    cases hl : frames.lookup k with
    | none => simp [frameAt, hl] at h'
    | some fr =>
      simp only [frameAt, hl, Option.getD_some] at h'
      exact hreg (k, fr) (lookup_mem hl) (z, c) (lookup_mem h')
  · rw [scope_lookup_none hfp hF fun p hp hz => hd ⟨p.1, ((hbody p).1 hp).1, hz⟩] at h'
    cases h'

/-! ## Two statements that may move commute in the bundle's scope -/

section commute

variable {ss : List Stmt} {B : EsmSplit.Bundle} {frames : List (Nat × List (Name × Addr))}
  (hfp : FootprintsOfSyntax ss B) (hF : FramesOf ((List.range ss.length).zip ss) frames)
  (hreg : ∀ q ∈ frames, ∀ p ∈ q.2, p.2.region = q.1 + 1) (hud : EsmSplit.UniqueDefs B)

include hfp hF hreg hud

omit hF hreg hud in
/-- The names a statement that only allocates declares are those of its statement. -/
theorem allocs_defs {i : Nat} {s : Stmt} {xs rs : List Name} (hs : ss[i]? = some s)
    (h : s.allocs = some (xs, rs)) {z : Name} : z ∈ (B.stmt i).defs ↔ z ∈ xs := by
  rw [(hfp.2 i _ hs).1 z]
  rcases allocs_eq h with ⟨k, x, e, rfl, -, rfl, -⟩ | ⟨code, decls, funs, free, fns, rfl, rfl, -⟩
  · rw [decl_binding_names]; simp
  · simp [Stmt.bindings, Function.comp_def]

/-- What a statement that only allocates reads, in the bundle's scope. -/
def readCells (env : Env) (rs : List Name) (c : Addr) : Prop :=
  ∃ z ∈ rs, env.vars.lookup z = some c

/-- A name that statement `i` declares means a binding of region `i + 1`. -/
theorem own_region {i : Nat} {s : Stmt} {xs rs : List Name} (hs : ss[i]? = some s)
    (h : s.allocs = some (xs, rs)) {x : Name} (hx : x ∈ xs) :
    ∀ c, (bundleEnv ss frames).vars.lookup x = some c → c.region = i + 1 := by
  intro c hc
  obtain ⟨k', hk', hxk, hr⟩ := bundleEnv_lookup hfp hF hreg hud hc
  have hi : i < ss.length := (List.getElem?_eq_some_iff.1 hs).1
  rw [unique_defs hud (hfp.1 ▸ hk') (hfp.1 ▸ hi) hxk ((allocs_defs hfp hs h).2 hx)] at hr
  exact hr

theorem allocs_unit_local {i : Nat} {s : Stmt} {xs rs : List Name} (hs : ss[i]? = some s)
    (h : s.allocs = some (xs, rs)) (n : Nat) :
    Local (i + 1) (readCells (bundleEnv ss frames) rs)
      (execStmt n (bundleEnv ss frames) s : M W Flow) := by
  have hown : ∀ x ∈ xs, _ := fun x hx => own_region hfp hF hreg hud hs h (x := x) hx
  rcases allocs_eq h with ⟨k, x, e, rfl, he, rfl, rfl⟩ |
    ⟨code, decls, funs, free, fns, rfl, rfl, rfl⟩
  · exact decl_local he n _ k x (fun z hz c hc => Or.inl ⟨z, hz, hc⟩) (hown x List.mem_cons_self)
  · exact closures_local n _ code decls funs free fns fun x hx => hown x (List.mem_append_left _ hx)

theorem readCells_other {i : Nat} {s : Stmt} {ys rs' rs : List Name} (hs : ss[i]? = some s)
    (h : s.allocs = some (ys, rs')) (hy : rs.any ys.contains = false) {c : Addr}
    (hc : readCells (bundleEnv ss frames) rs c) : c.region ≠ i + 1 := by
  obtain ⟨z, hz, hl⟩ := hc
  obtain ⟨k', hk', hzk, hr⟩ := bundleEnv_lookup hfp hF hreg hud hl
  intro heq
  have hk : k' = i := by omega
  subst hk
  have := (allocs_defs hfp hs h).1 hzk
  simp only [List.any_eq_false, List.contains_iff_mem] at hy
  exact absurd this (by simpa using hy z hz)

theorem mayMove_commute {i j : Nat} {a b : Stmt} (hij : i ≠ j) (ha : ss[i]? = some a)
    (hb : ss[j]? = some b) (hm : mayMove a b = true) (n : Nat) :
    Commute (runUnit n (bundleEnv ss frames) i a : M W Flow)
      (runUnit n (bundleEnv ss frames) j b) := by
  unfold mayMove at hm
  cases hai : a.inert
  · cases hbi : b.inert
    · simp only [hai, hbi, Bool.false_or] at hm
      cases hda : a.allocs with
      | none => simp [hda] at hm
      | some p =>
        cases hdb : b.allocs with
        | none => simp [hda, hdb] at hm
        | some q =>
          obtain ⟨xs, rs⟩ := p
          obtain ⟨ys, rs'⟩ := q
          simp only [hda, hdb, Bool.and_eq_true, Bool.not_eq_true'] at hm
          exact
            local_units_commute hij (allocs_unit_local hfp hF hreg hud ha hda n)
              (allocs_unit_local hfp hF hreg hud hb hdb n)
              (fun c hc => readCells_other hfp hF hreg hud hb hdb hm.1 hc)
              (fun c hc => readCells_other hfp hF hreg hud ha hda hm.2 hc)
    · exact commute_inert hbi
  · exact inert_commute hai

end commute

/-! ## Running units in another order -/

/-- A successful swap from a state satisfying `P`. -/
theorem img_comm_on {α β : Type} {P X : State W → Prop} {A : M W α} {B : M W β}
    (hX : ∀ s, X s → P s) (hab : CommuteOn P A B) (hba : CommuteOn P B A) :
    Img B (Img A X) = Img A (Img B X) := by
  funext s'
  apply propext
  constructor
  · rintro ⟨u, b, ⟨s, a, hx, ha⟩, hb⟩
    obtain ⟨u', hb', ha'⟩ := hab s (hX s hx) u s' a b ha hb
    exact ⟨u', a, ⟨s, b, hx, hb'⟩, ha'⟩
  · rintro ⟨u, a, ⟨s, b, hx, hb⟩, ha⟩
    obtain ⟨u', ha', hb'⟩ := hba s (hX s hx) u s' b a hb ha
    exact ⟨u', b, ⟨s, a, hx, ha'⟩, hb'⟩

theorem img_comm {α β : Type} {A : M W α} {B : M W β} (hab : Commute A B) (hba : Commute B A)
    (X : State W → Prop) : Img B (Img A X) = Img A (Img B X) :=
  img_comm_on (P := fun _ => True) (fun _ _ => trivial) (fun s _ => hab s) (fun s _ => hba s)

/-- A unit can cross a block after a prefix establishes the condition for each successive swap. -/
theorem runUnits_pivot (n : Nat) (pre crossed suffix : List LinkedUnit) (pivot : LinkedUnit)
    (P : State W → Prop) (s s' : State W) (hprefix : ∀ t, runUnits n pre s = .ok () t → P t)
    (hkeep : ∀ u ∈ crossed, ∀ t t' f, P t → unitStep n u t = .ok f t' → P t')
    (hcomm :
      ∀ u ∈ crossed,
        CommuteOn P (unitStep n pivot) (unitStep n u) ∧
          CommuteOn P (unitStep n u) (unitStep n pivot)) :
    runUnits n (pre ++ [pivot] ++ crossed ++ suffix) s = .ok () s' ↔
      runUnits n (pre ++ crossed ++ [pivot] ++ suffix) s = .ok () s' := by
  let step (X : State W → Prop) (u : LinkedUnit) := Img (unitStep n u) X
  have hfold :
    ∀ (us : List LinkedUnit) (X : State W → Prop),
      (∀ t, X t → P t) →
        (∀ u ∈ us, ∀ t t' f, P t → unitStep n u t = .ok f t' → P t') →
        (∀ u ∈ us,
          CommuteOn P (unitStep n pivot) (unitStep n u) ∧
            CommuteOn P (unitStep n u) (unitStep n pivot)) →
        us.foldl step (step X pivot) = step (us.foldl step X) pivot := by
    intro us
    induction us with
    | nil =>
      intros; rfl
    | cons u us ih =>
      intro X hX hk hc
      obtain ⟨hab, hba⟩ := hc u List.mem_cons_self
      simp only [List.foldl_cons]
      rw [show step (step X pivot) u = step (step X u) pivot from img_comm_on hX hab hba]
      refine
        ih (step X u) ?_ (fun v hv => hk v (List.mem_cons_of_mem u hv)) fun v hv =>
          hc v (List.mem_cons_of_mem u hv)
      rintro t' ⟨t, f, ht, hrun⟩
      exact hk u List.mem_cons_self t t' f (hX t ht) hrun
  have hrun (us : List LinkedUnit) (t : State W) :
    runUnits n us s = .ok () t ↔ us.foldl step (· = s) t := by
    rw [← runUnits_img]
    exact ⟨fun h => ⟨s, rfl, h⟩, fun ⟨_, rfl, h⟩ => h⟩
  rw [hrun, hrun]
  simp only [List.foldl_append, List.foldl_cons, List.foldl_nil]
  rw [hfold crossed _ (fun t ht => hprefix t ((hrun pre t).2 ht)) hkeep hcomm]

/-- The unit of the bundle with identity `j`. -/
def bundleUnit (ss : List Stmt) (frames : List (Nat × List (Name × Addr))) (j : Nat) : LinkedUnit :=
  (j, (ss[j]?).getD .brk, bundleEnv ss frames)

/-- A proposed move relation is sound when each allowed pair commutes in both directions in every linked scope.
The hypothesis is semantic; it does not assume how a syntax check or footprint certificate established it. -/
def MovesSound (W : World) (ss : List Stmt) (allows : Nat → Nat → Bool) : Prop :=
  ∀ frames (s s' : State W),
    declareTops ((List.range ss.length).zip ss) s = .ok frames s' →
      ∀ n i j,
        i ≠ j →
          allows i j = true →
          Commute (unitStep n (bundleUnit ss frames i) : M W Flow)
              (unitStep n (bundleUnit ss frames j)) ∧
            Commute (unitStep n (bundleUnit ss frames j) : M W Flow)
              (unitStep n (bundleUnit ss frames i))

/-- Independently proved move relations can be combined without changing the reordering argument. -/
theorem MovesSound.or {ss : List Stmt} {a b : Nat → Nat → Bool} (ha : MovesSound W ss a)
    (hb : MovesSound W ss b) : MovesSound W ss (fun i j => a i j || b i j) := by
  intro frames s s' hframes n i j hij h
  simp only [Bool.or_eq_true] at h
  rcases h with h | h
  · exact ha frames s s' hframes n i j hij h
  · exact hb frames s s' hframes n i j hij h

/-- Syntax-based commutation needs only the names and regions of linked frames. -/
theorem mayMove_commutes {ss : List Stmt} {B : EsmSplit.Bundle} (hfp : FootprintsOfSyntax ss B)
    (hud : EsmSplit.UniqueDefs B) (frames : List (Nat × List (Name × Addr)))
    (hF : FramesOf ((List.range ss.length).zip ss) frames)
    (hreg : ∀ q ∈ frames, ∀ p ∈ q.2, p.2.region = q.1 + 1) (n i j : Nat) (hij : i ≠ j)
    (hc : MayMove ss i j = true) :
    Commute (unitStep n (bundleUnit ss frames i) : M W Flow) (unitStep n (bundleUnit ss frames j)) ∧
      Commute (unitStep n (bundleUnit ss frames j) : M W Flow)
        (unitStep n (bundleUnit ss frames i)) := by
  unfold MayMove at hc
  cases ha : ss[i]? with
  | none => simp [ha] at hc
  | some a =>
    cases hb : ss[j]? with
    | none => simp [ha, hb] at hc
    | some b =>
      simp only [ha, hb] at hc
      have hab := mayMove_commute (W := W) hfp hF hreg hud hij ha hb hc n
      have hba :=
        mayMove_commute (W := W) hfp hF hreg hud (Ne.symm hij) hb ha
          (by
            rw [mayMove_symm]; exact hc)
          n
      simpa only [unitStep, bundleUnit, ha, hb, Option.getD_some] using And.intro hab hba

/-- The existing syntax-based relation supplies the semantic move contract. -/
theorem mayMove_sound {ss : List Stmt} {B : EsmSplit.Bundle} (hfp : FootprintsOfSyntax ss B)
    (hud : EsmSplit.UniqueDefs B) : MovesSound W ss (MayMove ss) := by
  intro frames s s' hframes
  exact
    mayMove_commutes hfp hud frames (declareTops_names _ hframes) (declareTops_regions _ hframes)

/-- Reordering needs semantic commutation, independently of the procedure that certifies allowed pairs.
As with `Commute`, the conclusion concerns successful executions; it does not identify abrupt outcomes. -/
theorem reorder_units_of_commute (n : Nat) (units : Nat → LinkedUnit) (allows : Nat → Nat → Bool)
    (hcomm :
      ∀ i j,
        i ≠ j →
          allows i j = true →
          Commute (unitStep n (units i) : M W Flow) (unitStep n (units j)) ∧
            Commute (unitStep n (units j) : M W Flow) (unitStep n (units i)))
    {count : Nat} {ord : List Nat} (hperm : ord.Perm (List.range count))
    (hmove : ord.Pairwise fun a b => a < b ∨ allows a b = true) (s s' : State W) :
    runUnits n (ord.map units) s = .ok () s' ↔
      runUnits n ((List.range count).map units) s = .ok () s' := by
  have key :
    ∀ l : List Nat,
      runUnits n (l.map units) s = .ok () s' ↔
        l.foldl (fun X j => Img (unitStep n (units j)) X) (· = s) s' := by
    intro l
    rw [← List.foldl_map (g := fun X u => Img (unitStep n u) X), ← runUnits_img]
    exact ⟨fun h => ⟨s, rfl, h⟩, fun ⟨_, rfl, h⟩ => h⟩
  rw [key, key]
  have hnd := hperm.nodup_iff.2 List.nodup_range
  refine
    iff_of_eq
      (congrFun
        (EsmSplit.foldl_reorder (fun j X => Img (unitStep n (units j)) X) (fun a b => !allows a b)
          (fun i j hc X => ?_) (· = s) count ord hnd (fun x => hperm.mem_iff.trans List.mem_range)
          (hmove.imp fun h => by simpa using h))
        s')
  simp only [Bool.not_eq_false'] at hc
  by_cases hij : i = j
  · subst hij; rfl
  obtain ⟨hab, hba⟩ := hcomm i j hij hc
  exact img_comm hab hba X

theorem reorder_units {ss : List Stmt} {B : EsmSplit.Bundle}
    {frames : List (Nat × List (Name × Addr))} (hfp : FootprintsOfSyntax ss B)
    (hF : FramesOf ((List.range ss.length).zip ss) frames)
    (hreg : ∀ q ∈ frames, ∀ p ∈ q.2, p.2.region = q.1 + 1) (hud : EsmSplit.UniqueDefs B) (n : Nat)
    {ord : List Nat} (hperm : ord.Perm (List.range ss.length))
    (hmove : ord.Pairwise fun a b => a < b ∨ MayMove ss a b = true) (s s' : State W) :
    runUnits n (ord.map (bundleUnit ss frames)) s = .ok () s' ↔
      runUnits n ((List.range ss.length).map (bundleUnit ss frames)) s = .ok () s' :=
  reorder_units_of_commute n (bundleUnit ss frames) (MayMove ss)
    (mayMove_commutes hfp hud frames hF hreg n) hperm hmove s s'

/-! ## The theorem -/

theorem bind_ok_congr {α β : Type} {m : M W α} {f g : α → M W β} {s0 : State W}
    (h : ∀ a t, m s0 = .ok a t → ∀ b s', f a t = .ok b s' ↔ g a t = .ok b s') (b : β)
    (s' : State W) : (m >>= f) s0 = .ok b s' ↔ (m >>= g) s0 = .ok b s' := by
  rw [M.bind_apply, M.bind_apply]
  cases hm : m s0 with
  | ok a t => exact h a t hm b s'
  | _ => exact Iff.rfl

theorem map_bundleUnit_keys {ss : List Stmt} (frames : List (Nat × List (Name × Addr))) :
    ∀ l : List Nat,
      (∀ i ∈ l, i < ss.length) →
        (l.map (bundleUnit ss frames)).map (fun u => (u.1, u.2.1)) = l.filterMap (numbered ss)
  | [], _ => rfl
  | i :: l, h => by
    have hi := h i (by simp)
    rw [List.map_cons, List.map_cons, List.filterMap_cons,
      map_bundleUnit_keys frames l fun j hj => h j (by simp [hj])]
    simp [numbered, bundleUnit, List.getElem?_eq_getElem hi]

theorem Agree.refl (N : List Name) (env : Env) : Agree N env env :=
  ⟨rfl, rfl, fun _ _ => rfl⟩

/-- A successful-run equivalence between the orders in the linked bundle scope also holds for the split program. -/
theorem moves_preserve_run_of_order {W : World} {ss : List Stmt} {B : EsmSplit.Bundle}
    {S : EsmSplit.Spec} {P : EsmSplit.Plan} (hvalid : EsmSplit.Valid B S P)
    (hfp : FootprintsOfSyntax ss B) (n : Nat)
    (horder :
      ∀ frames (t t1 t2 : State W),
        declareTops ((List.range ss.length).zip ss) t = .ok frames t1 →
          initFunctions ((List.range ss.length).map (bundleUnit ss frames)) t1 = .ok () t2 →
          ∀ s',
            runUnits n ((List.range ss.length).map (bundleUnit ss frames)) t2 = .ok () s' ↔
              runUnits n (P.execOrder.map (bundleUnit ss frames)) t2 = .ok () s')
    (s : State W) :
    runProgram W display n (Program.single ss) = .ok () s ↔
      runProgram W display n (splitProgram ss B P) = .ok () s := by
  have hperm := valid_perm hvalid hfp.1
  obtain ⟨hregions, htops⟩ := split_holds_statements (B := B) hperm
  have hlt : ∀ i ∈ P.execOrder, i < ss.length := fun i hi => List.mem_range.1 (hperm.mem_iff.1 hi)
  unfold runProgram
  rw [← hregions]
  generalize initialState W (Program.single ss).regions display = s0
  rw [link_bind, link_bind, ← htops]
  refine bind_ok_congr (fun _ t _ => bind_ok_congr (fun frames t1 hframes => ?_)) () s
  have hF : FramesOf ((List.range ss.length).zip ss) frames :=
    single_tops ss ▸ declareTops_names _ hframes
  obtain ⟨L', hL', hkeys, hagree⟩ := split_units_agree hvalid hfp hF
  have hL :
    (Program.single ss).scopes frames (Program.single ss).loaded =
      .ok [(bundleModule ss, bundleEnv ss frames)] := by
    rw [single_loaded]; rfl
  rw [hL, hL']
  intro b s'
  change
    (initFunctions
              ((unitsOf [(bundleModule ss, bundleEnv ss frames)]).mergeSort fun a b =>
                decide (a.1 ≤ b.1)) >>=
            fun _ => runUnits n (unitsOf [(bundleModule ss, bundleEnv ss frames)]))
          t1 =
        .ok b s' ↔
      (initFunctions ((unitsOf L').mergeSort fun a b => decide (a.1 ≤ b.1)) >>= fun _ =>
            runUnits n (unitsOf L'))
          t1 =
        .ok b s'
  have hkeys0 :
    (unitsOf [(bundleModule ss, bundleEnv ss frames)]).map (fun u => (u.1, u.2.1)) =
      (List.range ss.length).zip ss := by
    rw [unitsOf_keys]; simp [bundleModule]
  have hsorted0 :
    (unitsOf [(bundleModule ss, bundleEnv ss frames)]).Pairwise fun a b => a.1 ≤ b.1 := by
    have h := zip_range_sorted ss
    rw [← hkeys0] at h
    exact
      (List.pairwise_map (R := fun a b => a.1 ≤ b.1) (f := fun u : LinkedUnit => (u.1, u.2.1))).1 h
  have henv0 :
    ∀ u ∈ unitsOf [(bundleModule ss, bundleEnv ss frames)], u.2.2 = bundleEnv ss frames := by
    intro u hu
    obtain ⟨p, hp, _, he⟩ := mem_unitsOf hu
    rw [List.mem_singleton] at hp
    subst hp
    exact he
  -- the functions are made in the order of the identities, the same in both
  have hinit :
    SameUnits (unitsOf [(bundleModule ss, bundleEnv ss frames)])
      ((unitsOf L').mergeSort fun a b => decide (a.1 ≤ b.1)) := by
    refine sameUnits_of ?_ fun u hu u' hu' _ h2 => ?_
    · rw [hkeys0,
        List.map_mergeSort (f := fun u : LinkedUnit => (u.1, u.2.1)) (s := fun a b : Nat × Stmt =>
          decide (a.1 ≤ b.1)) (fun _ _ _ _ => rfl),
        hkeys, mergeSort_numbered ss hperm]
    · rw [henv0 u hu, h2]
      exact hagree u' ((List.mergeSort_perm _ _).mem_iff.1 hu')
  -- the bundle's units, and the split's, as units of the bundle
  have hbundle :
    SameUnits (unitsOf [(bundleModule ss, bundleEnv ss frames)])
      ((List.range ss.length).map (bundleUnit ss frames)) := by
    refine sameUnits_of ?_ fun u hu u' hu' _ h2 => ?_
    · rw [hkeys0, map_bundleUnit_keys frames _ fun i hi => List.mem_range.1 hi,
        filterMap_numbered_range]
    · obtain ⟨i, _, rfl⟩ := List.mem_map.1 hu'
      rw [henv0 u hu]
      exact Agree.refl _ _
  have hsplit : SameUnits (P.execOrder.map (bundleUnit ss frames)) (unitsOf L') := by
    refine sameUnits_of ?_ fun u hu u' hu' _ h2 => ?_
    · rw [map_bundleUnit_keys frames _ hlt, hkeys]
    · obtain ⟨i, _, rfl⟩ := List.mem_map.1 hu
      rw [h2]
      exact hagree u' hu'
  rw [sorted_units hsorted0, ← initFunctions_same hinit, initFunctions_same hbundle]
  refine bind_ok_congr (fun a t2 hfunctions b s' => ?_) b s'
  rw [runUnits_same n hbundle, ← runUnits_same n hsplit]
  cases a
  cases b
  exact horder frames t t1 t2 (single_tops ss ▸ hframes) hfunctions s'

/-- **A split that moves only units that commute ends well as its bundle does.** For a plan that `Valid` accepts,
in which every pair of statements that runs out of the bundle's order is certified by a sound move relation, the split ends well in a
state exactly when the bundle ends well in that state, for every bound on the depth and every world. -/
theorem moves_preserve_run_of_sound {W : World} {ss : List Stmt} {B : EsmSplit.Bundle}
    {S : EsmSplit.Spec} {P : EsmSplit.Plan} (hvalid : EsmSplit.Valid B S P)
    (hfp : FootprintsOfSyntax ss B) {allows : Nat → Nat → Bool} (hsound : MovesSound W ss allows)
    (hmove : P.execOrder.Pairwise fun a b => a < b ∨ allows a b = true) (n : Nat) (s : State W) :
    runProgram W display n (Program.single ss) = .ok () s ↔
      runProgram W display n (splitProgram ss B P) = .ok () s :=
  moves_preserve_run_of_order hvalid hfp n
    (fun frames t t1 t2 hframes _ s' =>
      (reorder_units_of_commute n (bundleUnit ss frames) allows (hsound frames t t1 hframes n)
          (valid_perm hvalid hfp.1) hmove t2 s').symm)
    s

/-- The syntax-based move checker instantiates the semantic program-equivalence theorem. -/
theorem moves_preserve_run {W : World} {ss : List Stmt} {B : EsmSplit.Bundle} {S : EsmSplit.Spec}
    {P : EsmSplit.Plan} (hvalid : EsmSplit.Valid B S P) (hfp : FootprintsOfSyntax ss B)
    (hmove : P.execOrder.Pairwise fun a b => a < b ∨ MayMove ss a b = true) (n : Nat)
    (s : State W) :
    runProgram W display n (Program.single ss) = .ok () s ↔
      runProgram W display n (splitProgram ss B P) = .ok () s :=
  moves_preserve_run_of_sound hvalid hfp (mayMove_sound hfp hvalid.1) hmove n s

/-- Any sound move relation can justify whole-program equivalence for successful executions. -/
theorem moves_preserve_of_sound {W : World} {ss : List Stmt} {B : EsmSplit.Bundle}
    {S : EsmSplit.Spec} {P : EsmSplit.Plan} (hvalid : EsmSplit.Valid B S P)
    (hfp : FootprintsOfSyntax ss B) {allows : Nat → Nat → Bool} (hsound : MovesSound W ss allows)
    (hmove : P.execOrder.Pairwise fun a b => a < b ∨ allows a b = true) (s : State W) :
    Ends W display (Program.single ss) (.ok () s) ↔ Ends W display (splitProgram ss B P) (.ok () s) :=
  ⟨fun ⟨n, h, hr⟩ => ⟨n, (moves_preserve_run_of_sound hvalid hfp hsound hmove n s).1 h, hr⟩,
    fun ⟨n, h, hr⟩ => ⟨n, (moves_preserve_run_of_sound hvalid hfp hsound hmove n s).2 h, hr⟩⟩

/-- **A split that moves only units that commute**: the bundle ends well in a state exactly when the split does. -/
theorem moves_preserve {W : World} {ss : List Stmt} {B : EsmSplit.Bundle} {S : EsmSplit.Spec}
    {P : EsmSplit.Plan} (hvalid : EsmSplit.Valid B S P) (hfp : FootprintsOfSyntax ss B)
    (hmove : P.execOrder.Pairwise fun a b => a < b ∨ MayMove ss a b = true) (s : State W) :
    Ends W display (Program.single ss) (.ok () s) ↔ Ends W display (splitProgram ss B P) (.ok () s) :=
  ⟨fun ⟨n, h, hr⟩ => ⟨n, (moves_preserve_run hvalid hfp hmove n s).1 h, hr⟩, fun ⟨n, h, hr⟩ =>
    ⟨n, (moves_preserve_run hvalid hfp hmove n s).2 h, hr⟩⟩

/-- `moves_preserve` with the move condition checked by `movesOk`. -/
theorem moves_preserve_of_movesOk {W : World} {ss : List Stmt} {B : EsmSplit.Bundle}
    {S : EsmSplit.Spec} {P : EsmSplit.Plan} (hvalid : EsmSplit.Valid B S P)
    (hfp : FootprintsOfSyntax ss B) (hmove : movesOk ss.toArray P.execOrder = true) (s : State W) :
    Ends W display (Program.single ss) (.ok () s) ↔ Ends W display (splitProgram ss B P) (.ok () s) :=
  moves_preserve hvalid hfp ((movesOk_iff ss _).1 hmove) s

end CoreJS

end
