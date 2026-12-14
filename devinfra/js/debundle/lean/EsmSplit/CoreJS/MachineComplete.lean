module

public import EsmSplit.CoreJS.MachineSound

@[expose] public section

/-!
# CoreJS: the machine is complete for the evaluator

`complete`: whatever the evaluator computes with some fuel, the machine computes with every large enough bound
(`Sem.approx (Sem.at k) Mach`). With `sound`, the machine and the evaluator finish a program the same ways
(`runProgram_agree`).

The proof unfolds a rule over the machine `Mach n` one step, then follows the frames it pushed. A control that is
not a part (an optional chain, a destructuring pattern, a `for … of` turn) means its rule over the machine
(`Control.sem`); it is unfolded the same way, its pushed frames meaning smaller such controls (`Control.measure`).
-/

namespace CoreJS.Machine

open CoreJS

variable {W : World}

/-! ## Families of runs -/

theorem Approx.lift {α : Type} {m : M W α} {F G : Nat → M W α} (e : Nat → Nat) (h : Approx m F)
    (hFG : ∀ k, F k ⊑ G (e k)) (hG : ∀ i j, i ≤ j → G i ⊑ G j) : Approx m G := by
  intro s
  rcases h s with hf | ⟨N, hN⟩
  · exact .inl hf
  · by_cases hm : m s = .fuel
    · exact .inl hm
    · refine .inr ⟨e N, fun j hj => ?_⟩
      have e1 : F N s = m s := hN N (Nat.le_refl _)
      rcases hFG N s with hf | he
      · exact absurd (e1 ▸ hf) hm
      · rcases hG (e N) j hj s with hf' | he'
        · exact absurd (he.symm.trans e1 ▸ hf') hm
        · exact he'.symm.trans (he.symm.trans e1)

theorem Approx.of_eventually_le {α : Type} {m : M W α} {F : Nat → M W α} (N : Nat) (h : ∀ k, N ≤ k → m ⊑ F k) :
    Approx m F := by
  intro s
  by_cases hm : m s = .fuel
  · exact .inl hm
  · refine .inr ⟨N, fun k hk => ?_⟩
    rcases h k hk s with hf | he
    · exact absurd hf hm
    · exact he.symm

theorem Approx.trans {α : Type} {m : M W α} {F G : Nat → M W α} (h : Approx m F) (h' : ∀ k, Approx (F k) G) :
    Approx m G := by
  intro s
  rcases h s with hf | ⟨N, hN⟩
  · exact .inl hf
  · rcases h' N s with hf | ⟨N', hN'⟩
    · exact .inl ((hN N (Nat.le_refl _)).symm.trans hf)
    · exact .inr ⟨N', fun k hk => (hN' k hk).trans (hN N (Nat.le_refl _))⟩

/-- Every result of `m` satisfies `Q`. -/
def Yields {α : Type} (m : M W α) (Q : α → Prop) : Prop :=
  ∀ s a s', m s = .ok a s' → Q a

theorem Yields.pure {α : Type} {Q : α → Prop} {a : α} (h : Q a) : Yields (Pure.pure a : M W α) Q :=
  fun _ _ _ e => by cases e; exact h

theorem Yields.bind {α β : Type} {m : M W α} {f : α → M W β} {Q : β → Prop} (h : ∀ a, Yields (f a) Q) :
    Yields (m >>= f) Q := by
  intro s b s' e
  rw [M.bind_apply] at e
  cases hm : m s <;> rw [hm] at e <;> try cases e
  exact h _ _ _ _ e

theorem Yields.guarded {m : M W Next} {Q : Next → Prop} (h : Yields m Q) (hv : ∀ v, Q (.raise v, [])) :
    Yields (guarded m) Q := by
  intro s a s' e
  simp only [CoreJS.Machine.guarded, M.bind_apply, attempt] at e
  cases hm : m s <;> rw [hm] at e <;> cases e
  · exact h _ _ _ hm
  · exact hv _

theorem Approx.bind_yields {α β : Type} {m : M W α} {F : Nat → M W α} {f : α → M W β} {G : Nat → α → M W β}
    {Q : α → Prop} (hy : Yields m Q) (hm : Approx m F) (hf : ∀ a, Q a → Approx (f a) fun k => G k a) :
    Approx (m >>= f) fun k => F k >>= G k := by
  intro s
  rcases hm s with h | ⟨N, hN⟩
  · left; rw [M.bind_apply, h]
  · rw [M.bind_apply]
    cases hs : m s with
    | ok a s' =>
      rcases hf a (hy _ _ _ hs) s' with h | ⟨N', hN'⟩
      · exact .inl h
      · refine .inr ⟨max N N', fun k hk => ?_⟩
        show (F k >>= G k) s = f a s'
        rw [M.bind_apply, hN k (by omega), hs]
        exact hN' k (by omega)
    | fuel => exact .inl rfl
    | _ =>
      refine .inr ⟨N, fun k hk => ?_⟩
      show (F k >>= G k) s = _
      rw [M.bind_apply, hN k hk, hs]

theorem run_le {i j : Nat} (h : i ≤ j) (cfg : Config) : (run false i cfg : M W Ret) ⊑ run false j cfg :=
  (mono i j h).run cfg

/-- `m` is computed by the runs of `cfg` with every large enough bound. -/
abbrev Runs {α : Type} (m : M W α) (cfg : Config) (p : Ret → M W α) : Prop :=
  Approx m fun N => run false N cfg >>= p

/-- Shift a family by one more step. -/
theorem Approx.runs_succ {m : M W Ret} {cfg : Config} (h : Approx m fun N => run false (N + 1) cfg) :
    Approx m fun N => run false N cfg :=
  Approx.lift (fun k => k + 1) h (fun _ => M.le_refl _) fun _ _ hij => run_le hij cfg

/-- Running a configuration alone and then its outcome over frames, with a common bound. -/
theorem Approx.runs_append {m : M W Ret} (c : Config) (k : List Frame)
    (h : Approx m fun N => attempt (run false N c) >>= fun o => run false N (Outcome.over o k)) :
    Approx m fun N => run false N (c.under k) :=
  Approx.lift (fun k => k + k) h (fun N => run_append N N c k) fun _ _ hij => run_le hij _

/-! ## Frames -/

theorem run_passes {f : Frame} (hp : f.passes = true) (v : Val) (k : List Frame) (N : Nat) :
    (run false (N + 1) (.raise v, f :: k) : M W Ret) = run false N (.raise v, k) := by
  rw [run_succ_of_none rfl]
  show (Next.over k <$> guarded (Machine.unwind (Machine.hooks N) v f)) >>= run false N = _
  rw [unwind_of_passes _ _ hp]
  rfl

/-- Controls `Pc` that the machine computes, and frames `Pf` that resume only into them. -/
structure Closed (S : Sem W) (Pc : Control → Prop) (Pf : Frame → Prop) : Prop where
  hooks : ∃ N₀, ∀ N, N₀ ≤ N → Hooks.le S.hooks (Machine.hooks N)
  control : ∀ c, Pc c → Approx (Control.sem S c) fun N => run false N (c, [])
  resume : ∀ r f, Pf f → Yields (guarded (resume S.hooks r f)) fun next => Pc next.1 ∧ ∀ g ∈ next.2, Pf g
  unwind : ∀ v f, Pf f → f.passes = false →
    Yields (guarded (unwind S.hooks v f)) fun next => Pc next.1 ∧ ∀ g ∈ next.2, Pf g

section closed

variable {S : Sem W} {Pc : Control → Prop} {Pf : Frame → Prop} (hS : Closed S Pc Pf)
include hS

theorem Closed.guarded_approx (X : Hooks W → M W Next) (hX : ∀ {h h' : Hooks W}, Hooks.le h h' → X h ⊑ X h') :
    Approx (guarded (X S.hooks)) fun N => guarded (X (Machine.hooks N)) := by
  obtain ⟨N₀, hN₀⟩ := hS.hooks
  exact Approx.of_eventually_le N₀ fun N hN => guarded_le (hX (hN₀ N hN))

omit hS in
/-- What one step leaves, then the frames `k`, against running it over `k`. -/
theorem Closed.next_over {D : Nat}
    (hnext : ∀ c fs, Pc c → (∀ g ∈ fs, Pf g) →
      Approx (attempt (Control.sem S c) >>= Stack.semWith (Frame.sem D S) fs) fun N => run false N (c, fs))
    {k : List Frame} (hk : ∀ o, Approx (Stack.semWith (Frame.sem (D + 1) S) k o) fun N => run false N (Outcome.over o k))
    {X : M W Next} {F : Nat → M W Next} (hm : Approx (guarded X) F)
    (hy : Yields (guarded X) fun next => Pc next.1 ∧ ∀ g ∈ next.2, Pf g) :
    Approx (attempt (guarded X >>= Next.semWith S (Frame.sem D S)) >>= Stack.semWith (Frame.sem (D + 1) S) k)
      fun N => (Next.over k <$> F N) >>= run false N := by
  rw [attempt_bind_of_noThrow (guarded_noThrow _), bind_assoc]
  have e : ∀ N, ((Next.over k <$> F N) >>= run false N : M W Ret) = F N >>= fun next => run false N (Config.under k next) := by
    intro N; rw [map_eq_pure_bind, bind_assoc]; simp only [pure_bind]; rfl
  simp only [e]
  refine Approx.bind_yields hy hm fun next ⟨hc, hfs⟩ => ?_
  obtain ⟨c, fs⟩ := next
  refine Approx.runs_append (c, fs) k ?_
  rw [next_semWith]
  exact Approx.bind (Approx.attempt (hnext c fs hc hfs)) hk

theorem Closed.stack : ∀ (D : Nat) (fs : List Frame), (∀ g ∈ fs, Pf g) → ∀ o,
    Approx (Stack.semWith (Frame.sem D S) fs o) fun N => run false N (Outcome.over o fs)
  | D, [], _, o => by
    refine fun s => .inr ⟨1, fun N hN => ?_⟩
    obtain ⟨N, rfl⟩ : ∃ j, N = j + 1 := ⟨N - 1, by omega⟩
    cases o <;> exact congrFun (run_succ_of_finished rfl N) s
  | D, f :: k, hfs, o => by
    have hk := Closed.stack D k fun g hg => hfs g (List.mem_cons_of_mem _ hg)
    have hf := hfs f List.mem_cons_self
    cases D with
    | zero =>
      cases o with
      | ok r => exact fun s => .inl rfl
      | error v =>
        rw [semWith_cons, elim_error]
        split
        · rename_i hp
          exact Approx.runs_succ (by simpa only [Outcome.over, run_passes hp] using hk (.error v))
        · exact fun s => .inl rfl
    | succ D =>
      have hnext (c : Control) (fs : List Frame) (hc : Pc c) (hfs : ∀ g ∈ fs, Pf g) :
          Approx (attempt (Control.sem S c) >>= Stack.semWith (Frame.sem D S) fs) fun N => run false N (c, fs) :=
        Approx.runs_append (c, []) fs
          (Approx.bind (Approx.attempt (hS.control c hc)) (Closed.stack D fs hfs))
      cases o with
      | ok r =>
        rw [semWith_cons, elim_ok, frame_sem_ok]
        refine Approx.runs_succ ?_
        simp only [Outcome.over]
        conv => enter [2, N]; rw [run_succ_of_none rfl]
        exact Closed.next_over hnext hk (hS.guarded_approx (fun h => Machine.resume h r f) fun hh => resume_le hh r f)
          (hS.resume r f hf)
      | error v =>
        rw [semWith_cons, elim_error]
        split
        · rename_i hp
          exact Approx.runs_succ (by simpa only [Outcome.over, run_passes hp] using hk (.error v))
        · rename_i hp
          rw [frame_sem_error]
          refine Approx.runs_succ ?_
          simp only [Outcome.over]
          conv => enter [2, N]; rw [run_succ_of_none rfl]
          exact Closed.next_over hnext hk (hS.guarded_approx (fun h => Machine.unwind h v f) fun hh => unwind_le hh v f)
            (hS.unwind v f hf (by simpa using hp))

theorem Closed.next (D : Nat) (c : Control) (fs : List Frame) (hc : Pc c) (hfs : ∀ g ∈ fs, Pf g) :
    Approx (attempt (Control.sem S c) >>= Stack.semWith (Frame.sem D S) fs) fun N => run false N (c, fs) :=
  Approx.runs_append (c, []) fs (Approx.bind (Approx.attempt (hS.control c hc)) (hS.stack D fs hfs))

/-- A control that one step unfolds into a meaning over `S`, against the machine's run of it. -/
theorem Closed.unfold {c : Control} {X : M W Next} {F : Nat → M W Next} (hm : Approx (guarded X) F)
    (hy : Yields (guarded X) fun next => Pc next.1 ∧ ∀ g ∈ next.2, Pf g)
    (hrun : ∀ N, (run false (N + 1) (c, []) : M W Ret) = (Next.over [] <$> F N) >>= run false N) :
    Approx (guarded X >>= Next.semWith S (Frame.sem 4 S)) fun N => run false N (c, []) := by
  rw [← attempt_bind_pure_throw (guarded X >>= _), ← semWith_nil (Frame.sem 5 S)]
  refine Approx.runs_succ ?_
  simp only [hrun]
  exact Closed.next_over (fun c fs hc hfs => hS.next 4 c fs hc hfs) (hS.stack 5 [] fun _ h => by cases h) hm hy

end closed

/-! ## The parts -/

/-- The machine's parts with the bound `n`, and `f` turns for the runtime loops. -/
def MachF (n f : Nat) : Sem W :=
  { Mach n with fuel := f }

theorem MachF_hooks (n f : Nat) : ∀ N, max n f ≤ N → Hooks.le (MachF n f : Sem W).hooks (Machine.hooks N) :=
  fun N hN =>
    have h := mono (W := W) n N (by omega)
    { call := h.call, construct := h.construct, converse := h.converse,
      expr := fun _ _ => M.le_bind (h.run _) fun _ => M.le_refl _, fuel := by show f ≤ N; omega }

theorem kind_le {α : Type} {g : α → Ret} {p : Ret → M W α} {X : M W Ret} (h : X ⊑ g <$> (X >>= p)) :
    g <$> (X >>= p) ⊑ X := by
  intro s
  rcases h s with hf | he
  · left
    simp only [Functor.map, M.bind_apply] at hf ⊢
    rw [hf]
  · exact .inr he.symm

/-- A part's meaning over the machine is the machine's run of it. -/
theorem part_approx {α : Type} (n : Nat) (c : Control) (g : α → Ret) (p : Ret → M W α) (hp : ∀ a, p (g a) = pure a)
    (hc : ∀ m, ∃ Y : M W α, Control.rule (Mach m) c = g <$> Y) (hk : ∀ r, c ≠ .ret r) (hv : ∀ v, c ≠ .raise v) :
    Approx (g <$> (run false n (c, []) >>= p) : M W Ret) fun N => run false N (c, []) := by
  refine Approx.of_eventually_le n fun N hN => M.le_trans ?_ (run_le hN _)
  cases n with
  | zero =>
    rw [run_zero]
    intro s; left; rfl
  | succ m =>
    obtain ⟨Y, hY⟩ := hc m
    refine kind_le (le_kind g p hp (Y := Y) ?_)
    have h := runSound (W := W) m (c, [])
    have hrule : (Config.rule (m + 5) (Mach m) (c, []) : M W Ret) = Control.rule (Mach m) c := by
      cases c <;> first | exact absurd rfl (hk _) | exact absurd rfl (hv _) | exact attempt_bind_pure_throw _
    rwa [hrule, hY] at h

/-! ## Controls that are not parts -/

/-- A bound on how often a control that is not a part comes back before it ends, with `f` turns for runtime loops.
Parts and finished controls are `0`: the machine computes them on their own. -/
def Control.measure (f : Nat) : Control → Nat
  | .chain _ steps _ _ _ => steps.length + 1
  | .bindProps _ _ pairs _ => pairs.length + 1
  | .bindElems _ _ elements _ _ => elements.length + 2
  | .bindRest .. => 1
  | .forOfTurn .. => 1
  | .forOfNext .. => f + 2
  | _ => 0

/-- The frames that controls which are not parts push. -/
def Frame.loop : Frame → Bool
  | .chainGet .. | .chainCall .. | .bindPropKey .. | .bindPropsRest .. | .bindElemGuard .. | .forOfBound ..
  | .forOfTurn .. => true
  | _ => false

/-- The largest `Control.measure` that a `Frame.loop` frame resumes into. -/
def Frame.measure (f : Nat) : Frame → Nat
  | .chainGet _ tail _ => tail.length + 1
  | .chainCall _ tail _ _ => tail.length + 1
  | .bindPropKey _ _ _ rest _ => rest.length + 1
  | .bindPropsRest _ _ rest _ => rest.length + 1
  | .bindElemGuard _ _ elements _ _ => elements.length + 2
  | .forOfTurn .. => f + 2
  | _ => 0

theorem Yields.throwVal {α : Type} {Q : α → Prop} (v : Val) : Yields (CoreJS.throwVal v : M W α) Q :=
  fun _ _ _ e => by cases e

/-- What a loop frame resumes into comes back no more often than the frame bounds. -/
abbrev Within (f B : Nat) (next : Next) : Prop :=
  Control.measure f next.1 ≤ B ∧ ∀ g ∈ next.2, g.loop = true ∧ Frame.measure f g ≤ B

/-- What a control that is not a part steps into comes back less often than it. -/
abbrev Below (f B : Nat) (next : Next) : Prop :=
  Control.measure f next.1 < B ∧ ∀ g ∈ next.2, g.loop = true ∧ Frame.measure f g < B

/-- Prove `Yields` of a step by following its binds and branches to its results. -/
syntax "yields" : tactic

macro_rules
  | `(tactic| yields) =>
    `(tactic|
      repeat'
        first
        | with_reducible apply Yields.pure
        | with_reducible apply Yields.throwVal
        | (with_reducible apply Yields.bind; intro)
        | split
        | (simp [Within, Below, Control.measure, Frame.measure, Frame.loop]; done)
        | (simp [Within, Below, Control.measure, Frame.measure, Frame.loop]; omega)
        | (exfalso; simp_all; done))

theorem resume_within (f : Nat) (h : Hooks W) (r : Ret) (g : Frame) (hg : g.loop = true) :
    Yields (guarded (Machine.resume h r g)) (Within f (Frame.measure f g)) := by
  refine Yields.guarded ?_ fun _ => by simp [Within, Control.measure]
  cases g <;> simp only [Frame.loop, Bool.false_eq_true] at hg <;> simp only [Machine.resume, give] <;> yields

theorem unwind_within (f : Nat) (h : Hooks W) (v : Val) (g : Frame) (hg : g.loop = true) :
    Yields (guarded (Machine.unwind h v g)) (Within f (Frame.measure f g)) := by
  refine Yields.guarded ?_ fun _ => by simp [Within, Control.measure]
  cases g <;> simp only [Frame.loop, Bool.false_eq_true] at hg <;> simp only [Machine.unwind, give] <;> yields

theorem enter_below (f : Nat) (h : Hooks W) (c : Control) (hc : Control.measure f c ≠ 0)
    (hn : ∀ env kind pattern body cursor, c ≠ .forOfNext env kind pattern body cursor) :
    Yields (guarded (enter h c)) (Below f (Control.measure f c)) := by
  refine Yields.guarded ?_ fun _ => ⟨Nat.pos_of_ne_zero hc, by simp⟩
  cases c <;> simp only [Control.measure, ne_eq, not_true_eq_false] at hc
  case forOfNext => exact absurd rfl (hn _ _ _ _ _)
  case chain env steps value receiver shorted =>
    cases steps with
    | nil => exact Yields.pure (by simp [Below, Control.measure])
    | cons st tail =>
      cases shorted
      · cases st <;> simp only [enter] <;> yields
      · cases st <;> simp only [enter] <;> yields
  case bindProps env kind pairs value =>
    cases pairs <;> simp only [enter, give] <;> yields
  case bindElems env kind elements cursor rest =>
    cases elements <;> simp only [enter] <;> yields
  case bindRest env kind next rest =>
    cases rest <;> cases next <;> simp only [enter, give] <;> yields
  case forOfTurn => simp only [enter]; yields

theorem enter_forOfNext_below (f : Nat) (h : Hooks W) (env : Env) (kind : DeclKind) (pattern : BindingPattern)
    (body : Stmt) (cursor : IteratorCursor) :
    Yields (guarded (enter h (.forOfNext env kind pattern body cursor))) (Below f (f + 3)) := by
  refine Yields.guarded ?_ fun _ => by simp [Below, Control.measure]
  simp only [enter, give]
  yields

theorem Yields.mono {α : Type} {m : M W α} {Q Q' : α → Prop} (h : Yields m Q) (hQ : ∀ a, Q a → Q' a) :
    Yields m Q' :=
  fun s a s' e => hQ a (h s a s' e)

/-- The controls below `B` over `MachF n f` are closed under the loop frames below `B`. -/
theorem closed_below (n f B : Nat)
    (ih : ∀ c, Control.measure f c < B → Approx (Control.sem (MachF n f : Sem W) c) fun N => run false N (c, [])) :
    Closed (MachF n f : Sem W) (fun c => Control.measure f c < B) fun g => g.loop = true ∧ Frame.measure f g < B where
  hooks := ⟨max n f, MachF_hooks n f⟩
  control := ih
  resume r g hg := (resume_within f _ r g hg.1).mono fun _ ⟨h1, h2⟩ =>
    ⟨by omega, fun g' hg' => ⟨(h2 g' hg').1, by have := (h2 g' hg').2; omega⟩⟩
  unwind v g hg _ := (unwind_within f _ v g hg.1).mono fun _ ⟨h1, h2⟩ =>
    ⟨by omega, fun g' hg' => ⟨(h2 g' hg').1, by have := (h2 g' hg').2; omega⟩⟩

theorem run_enter (c : Control) (hc : ∀ r, c ≠ .ret r) (hv : ∀ v, c ≠ .raise v) (N : Nat) :
    (run false (N + 1) (c, []) : M W Ret) = (Next.over [] <$> guarded (enter (Machine.hooks N) c)) >>= run false N := by
  cases c <;> first | exact absurd rfl (hc _) | exact absurd rfl (hv _) | (rw [run_succ_of_none rfl]; rfl)

/-- **A control that is not a part** means, over the machine, what the machine's run of it computes. -/
theorem control_approx : ∀ (b n f : Nat) (c : Control), Control.measure f c < b →
    Approx (Control.sem (MachF n f : Sem W) c) fun N => run false N (c, [])
  | 0, _, _, _, h => absurd h (Nat.not_lt_zero _)
  | b + 1, n, f, c, hb => by
    have unitOf (a : Unit) : Ret.unit? (W := W) ((fun _ => Ret.unit) a) = pure a := rfl
    have finished (r : M W Ret) (hr : Config.finished? (c, ([] : List Frame)) = some r) (hm : Control.sem (MachF n f) c = r) :
        Approx (Control.sem (MachF n f : Sem W) c) fun N => run false N (c, []) :=
      Approx.of_eventually_le 1 fun N hN => by
        obtain ⟨j, rfl⟩ : ∃ j, N = j + 1 := ⟨N - 1, by omega⟩
        rw [run_succ_of_finished hr, hm]; exact M.le_refl _
    have below (hc : Control.measure f c ≠ 0) (hn : ∀ env kind pattern body cursor, c ≠ .forOfNext env kind pattern body cursor)
        (hf : c.final = false) :
        Approx (Control.sem (MachF n f : Sem W) c) fun N => run false N (c, []) := by
      have hS := closed_below n f (Control.measure f c) fun c' hc' => control_approx b n f c' (by omega)
      have e : Control.sem (MachF n f : Sem W) c = Control.rule (MachF n f) c := by
        cases c <;> first | rfl | simp [Control.measure] at hc
      rw [e, Control.rule_eq _ 0 c hf]
      exact hS.unfold (hS.guarded_approx (fun h => enter h c) fun hh => enter_le hh c) (enter_below f _ c hc hn)
        (run_enter c (fun r h => by subst h; simp [Control.final] at hf)
          fun v h => by subst h; simp [Control.final] at hf)
    cases c
    case expr env e => exact part_approx n _ Ret.val Ret.val? (fun _ => rfl) (fun _ => ⟨_, rfl⟩) (by simp) (by simp)
    case args env es => exact part_approx n _ Ret.vals Ret.vals? (fun _ => rfl) (fun _ => ⟨_, rfl⟩) (by simp) (by simp)
    case target env t => exact part_approx n _ Ret.ref Ret.ref? (fun _ => rfl) (fun _ => ⟨_, rfl⟩) (by simp) (by simp)
    case props env a ps => exact part_approx n _ _ Ret.unit? unitOf (fun _ => ⟨_, rfl⟩) (by simp) (by simp)
    case members env proto c ms =>
      exact part_approx n _ Ret.keys Ret.keys? (fun _ => rfl) (fun _ => ⟨_, rfl⟩) (by simp) (by simp)
    case fields env a fs => exact part_approx n _ _ Ret.unit? unitOf (fun _ => ⟨_, rfl⟩) (by simp) (by simp)
    case bind env kind p v => exact part_approx n _ _ Ret.unit? unitOf (fun _ => ⟨_, rfl⟩) (by simp) (by simp)
    case stmt env s => exact part_approx n _ Ret.flow Ret.flow? (fun _ => rfl) (fun _ => ⟨_, rfl⟩) (by simp) (by simp)
    case stmts env ss =>
      exact part_approx n _ Ret.flow Ret.flow? (fun _ => rfl) (fun _ => ⟨_, rfl⟩) (by simp) (by simp)
    case loop env fresh test update body postTest =>
      exact part_approx n _ Ret.flow Ret.flow? (fun _ => rfl) (fun _ => ⟨_, rfl⟩) (by simp) (by simp)
    case ret r => exact finished _ rfl rfl
    case raise v => exact finished _ rfl rfl
    case forOfNext env kind pattern body cursor =>
      cases f with
      | zero => exact fun s => .inl rfl
      | succ f =>
        have hS := closed_below n f (f + 3) fun c' hc' => control_approx b n f c' (by simp [Control.measure] at hb; omega)
        have e : Control.sem (MachF n (f + 1) : Sem W) (.forOfNext env kind pattern body cursor) =
            guarded (enter (MachF n (f + 1) : Sem W).hooks (.forOfNext env kind pattern body cursor)) >>=
              Next.semWith (MachF n f) (Frame.sem (0 + 4) (MachF n f)) :=
          forOfNext_eq (MachF n (f + 1)) f 0 env kind pattern body cursor
        rw [e]
        have hm : Approx (guarded (enter (MachF n (f + 1) : Sem W).hooks (.forOfNext env kind pattern body cursor)))
            fun N => guarded (enter (Machine.hooks N) (.forOfNext env kind pattern body cursor)) :=
          Approx.of_eventually_le (max n (f + 1)) fun N hN =>
            guarded_le (enter_le (MachF_hooks n (f + 1) N hN) _)
        exact hS.unfold hm (enter_forOfNext_below f _ env kind pattern body cursor) (run_enter _ (by intro _ h; cases h) (by intro _ h; cases h))
    all_goals exact below (by simp [Control.measure]) (by intros; simp) rfl

/-! ## The evaluator against the machine -/

theorem closed_all (n : Nat) : Closed (MachF n (n + 1) : Sem W) (fun _ => True) fun _ => True where
  hooks := ⟨max n (n + 1), MachF_hooks n (n + 1)⟩
  control c _ := control_approx _ n (n + 1) c (Nat.lt_succ_self _)
  resume _ _ _ := fun _ _ _ _ => ⟨trivial, fun _ _ => trivial⟩
  unwind _ _ _ _ := fun _ _ _ _ => ⟨trivial, fun _ _ => trivial⟩

/-- A part's rule over the machine is what the machine's run of the part computes. -/
theorem rule_approx {α : Type} (n : Nat) (c : Control) (hf : c.final = false) (g : α → Ret) (p : Ret → M W α)
    (hp : ∀ a, p (g a) = pure a) {Y : M W α} (hY : Control.rule (Mach n) c = g <$> Y)
    (hk : ∀ r, c ≠ .ret r) (hv : ∀ v, c ≠ .raise v) :
    Approx Y fun N => run false N (c, []) >>= p := by
  have hS := closed_all (W := W) n
  have h : Approx (Control.rule (MachF n (n + 1) : Sem W) c) fun N => run false N (c, []) := by
    rw [Control.rule_eq _ 0 c hf]
    exact hS.unfold (hS.guarded_approx (fun h => enter h c) fun hh => enter_le hh c)
      (fun _ _ _ _ => ⟨trivial, fun _ _ => trivial⟩) (run_enter c hk hv)
  have cancel : (g <$> Y) >>= p = Y := by
    rw [map_eq_pure_bind, bind_assoc]
    simp only [pure_bind, hp, bind_pure]
  rw [← cancel]
  exact Approx.bind (hY ▸ h) fun _ => Approx.refl _

theorem step_Mach_approx (n : Nat) : (Sem.step (Mach n) : Sem W).approx fun N => Mach N := by
  have unitOf (a : Unit) : Ret.unit? (W := W) ((fun _ => Ret.unit) a) = pure a := rfl
  have later {α : Type} {m : M W α} {F : Nat → M W α} (h : ∀ N, n + 1 ≤ N → m ⊑ F N) : Approx m F :=
    Approx.of_eventually_le (n + 1) h
  exact {
    expr := fun env e => rule_approx n (.expr env e) rfl Ret.val Ret.val? (fun _ => rfl) rfl (by simp) (by simp)
    args := fun env es => rule_approx n (.args env es) rfl Ret.vals Ret.vals? (fun _ => rfl) rfl (by simp) (by simp)
    target := fun env t => rule_approx n (.target env t) rfl Ret.ref Ret.ref? (fun _ => rfl) rfl (by simp) (by simp)
    props := fun env a ps => rule_approx n (.props env a ps) rfl _ Ret.unit? unitOf rfl (by simp) (by simp)
    members := fun env proto c ms =>
      rule_approx n (.members env proto c ms) rfl Ret.keys Ret.keys? (fun _ => rfl) rfl (by simp) (by simp)
    fields := fun env a fs => rule_approx n (.fields env a fs) rfl _ Ret.unit? unitOf rfl (by simp) (by simp)
    call := fun callee this args => later fun N hN => by
      show Rule.call (Mach n) callee this args ⊑ Machine.call false N callee this args
      rw [← call_succ_eq]; exact (mono (W := W) _ _ hN).call callee this args
    construct := fun target callee args => later fun N hN => by
      show Rule.construct (Mach n) target callee args ⊑ Machine.construct false N target callee args
      rw [← construct_succ_eq]; exact (mono (W := W) _ _ hN).construct target callee args
    binding := fun env kind p v => rule_approx n (.bind env kind p v) rfl _ Ret.unit? unitOf rfl (by simp) (by simp)
    stmt := fun env s => rule_approx n (.stmt env s) rfl Ret.flow Ret.flow? (fun _ => rfl) rfl (by simp) (by simp)
    stmts := fun env ss =>
      rule_approx n (.stmts env ss) rfl Ret.flow Ret.flow? (fun _ => rfl) rfl (by simp) (by simp)
    loop := fun env fresh test update body postTest =>
      rule_approx n (.loop env fresh test update body postTest) rfl Ret.flow Ret.flow? (fun _ => rfl) rfl
        (by simp) (by simp)
    converse := fun code cells told => later fun N hN => by
      show Rule.converse (Mach n) code cells told ⊑ Machine.converse false N code cells told
      rw [← converse_succ_eq]; exact (mono (W := W) _ _ hN).converse code cells told
    fuel := ⟨n + 1, fun N hN => by show n + 1 + 1 ≤ N + 1; omega⟩ }

theorem Sem.approx.trans {S : Sem W} {F G : Nat → Sem W} (h : S.approx F) (h' : ∀ k, (F k).approx G) :
    S.approx G where
  expr env e := Approx.trans (h.expr env e) fun k => (h' k).expr env e
  args env es := Approx.trans (h.args env es) fun k => (h' k).args env es
  target env t := Approx.trans (h.target env t) fun k => (h' k).target env t
  props env a ps := Approx.trans (h.props env a ps) fun k => (h' k).props env a ps
  members env proto c ms := Approx.trans (h.members env proto c ms) fun k => (h' k).members env proto c ms
  fields env a fs := Approx.trans (h.fields env a fs) fun k => (h' k).fields env a fs
  call f this args := Approx.trans (h.call f this args) fun k => (h' k).call f this args
  construct target callee args :=
    Approx.trans (h.construct target callee args) fun k => (h' k).construct target callee args
  binding env kind p v := Approx.trans (h.binding env kind p v) fun k => (h' k).binding env kind p v
  stmt env s := Approx.trans (h.stmt env s) fun k => (h' k).stmt env s
  stmts env ss := Approx.trans (h.stmts env ss) fun k => (h' k).stmts env ss
  loop env fresh test update body postTest :=
    Approx.trans (h.loop env fresh test update body postTest) fun k => (h' k).loop env fresh test update body postTest
  converse code cells told := Approx.trans (h.converse code cells told) fun k => (h' k).converse code cells told
  fuel := by
    obtain ⟨N, hN⟩ := h.fuel
    obtain ⟨N', hN'⟩ := (h' N).fuel
    exact ⟨N', fun k hk => Nat.le_trans (hN N (Nat.le_refl N)) (hN' k hk)⟩

/-- **Completeness of the machine.** Whatever the evaluator computes with fuel `k`, every part of the machine
computes with every large enough bound. -/
theorem complete : ∀ k, (Sem.at k : Sem W).approx fun N => Mach N
  | 0 => {
      expr := fun _ _ _ => .inl rfl, args := fun _ _ _ => .inl rfl, target := fun _ _ _ => .inl rfl
      props := fun _ _ _ _ => .inl rfl, members := fun _ _ _ _ _ => .inl rfl, fields := fun _ _ _ _ => .inl rfl
      call := fun _ _ _ _ => .inl rfl, construct := fun _ _ _ _ => .inl rfl
      binding := fun _ _ _ _ _ => .inl rfl, stmt := fun _ _ _ => .inl rfl, stmts := fun _ _ _ => .inl rfl
      loop := fun _ _ _ _ _ _ _ => .inl rfl, converse := fun _ _ _ _ => .inl rfl
      fuel := ⟨0, fun _ _ => Nat.zero_le _⟩ }
  | k + 1 => by
    rw [Sem.at_succ]
    exact Sem.approx.trans (Sem.approx.step (complete k)) step_Mach_approx

theorem execStmt_complete (k : Nat) (env : Env) (s : Stmt) :
    Approx (CoreJS.execStmt k env s : M W Flow) fun N => Machine.execStmt false N env s :=
  (complete k).stmt env s

theorem runUnits_complete (k : Nat) :
    ∀ us, Approx (CoreJS.runUnits k us : M W Unit) fun N => Machine.runUnits false N us
  | [] => Approx.refl _
  | (id, s, env) :: rest => by
    simp only [Machine.runUnits, CoreJS.runUnits, runUnit]
    exact Approx.bind (inRegion_approx id (execStmt_complete k env s)) fun _ => runUnits_complete k rest

/-- **A program on the evaluator** either runs out of fuel or ends as the machine's run does with every large
enough bound. -/
theorem runProgram_complete (W : World) (display : Display) (k : Nat) (P : Program) :
    CoreJS.runProgram W display k P = .fuel ∨
      ∃ N, ∀ n, N ≤ n → Machine.runProgram false W display n P = CoreJS.runProgram W display k P := by
  simp only [Machine.runProgram, CoreJS.runProgram]
  exact Approx.bind (Approx.refl _) (fun us => runUnits_complete k (unitsOf us)) _

/-- **The machine and the evaluator finish a program the same ways.** -/
theorem runProgram_agree (W : World) (display : Display) (P : Program) (r : Res W Unit) (hr : r ≠ .fuel) :
    (∃ k, CoreJS.runProgram W display k P = r) ↔ ∃ n, Machine.runProgram false W display n P = r := by
  constructor
  · rintro ⟨k, hk⟩
    rcases runProgram_complete W display k P with hf | ⟨N, hN⟩
    · exact absurd (hk ▸ hf) hr
    · exact ⟨N, (hN N (Nat.le_refl N)).trans hk⟩
  · rintro ⟨n, hn⟩
    rcases runProgram_sound W display n P with hf | ⟨N, hN⟩
    · exact absurd (hn ▸ hf) hr
    · exact ⟨N, (hN N (Nat.le_refl N)).trans hn⟩

end CoreJS.Machine

end
