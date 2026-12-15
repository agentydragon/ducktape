module

public import EsmSplit.CoreJS.MachineSem

@[expose] public section

/-!
# CoreJS: the machine is sound for the evaluator

`sound`: whatever the machine computes within a bound of steps, the evaluator computes with a large enough fuel
(`Sem.approx (Mach n) Sem.at`). The proof follows the machine step by step: a run over frames does no more than its
meaning (`Config.rule`), the control unfolded by the evaluator's rule over the machine with fewer steps.
-/

namespace CoreJS.Machine

open CoreJS

variable {W : World}

/-! ## Monotonicity of the meanings -/

/-- `T` does what `S` does wherever `S` finishes, part by part, with at least `S`'s bound on runtime loops. -/
def _root_.CoreJS.Sem.le (S T : Sem W) : Prop :=
  S.approx fun _ => T

theorem Sem.le.hooks {S T : Sem W} (h : S.le T) : Hooks.le S.hooks T.hooks where
  call f this args := (h.call f this args).le
  construct target callee args := (h.construct target callee args).le
  converse code cells told := (h.converse code cells told).le
  expr env e := (h.expr env e).le
  fuel := by
    obtain ⟨N, hN⟩ := h.fuel
    exact hN N (Nat.le_refl N)

section approx

variable {S : Sem W} {F : Nat → Sem W} (h : S.approx F)

include h

theorem forOfIteration_approx (env : Env) (kind : DeclKind) (pattern : BindingPattern) (body : Stmt) (value : Val) :
    Approx (forOfIteration S env kind pattern body value) fun k => forOfIteration (F k) env kind pattern body value := by
  unfold forOfIteration
  rule_approx h

theorem bindRestWith_approx (env : Env) (kind : DeclKind) (next : Option IteratorCursor)
    (rest : Option BindingPattern) :
    Approx (bindRestWith S env kind next rest) fun k => bindRestWith (F k) env kind next rest := by
  unfold bindRestWith
  cases rest <;> cases next <;> simp only [Option.elim] <;>
    repeat'
      first
      | rule_part h
      | exact collectIterator_approx h.call h.fuel _
      | exact iteratorClose_approx h.call _ _
      | approx_step

theorem Control.sem_approx (c : Control) : Approx (Control.sem S c) fun k => Control.sem (F k) c := by
  cases c <;> simp only [Control.sem]
  case chain env steps value receiver shorted => exact Approx.map _ (chain_approx h env steps value receiver shorted)
  case bindProps env kind pairs value =>
    refine Approx.map _ (forM_approx pairs fun pair => ?_)
    obtain ⟨key, field⟩ := pair
    rule_approx h
  case bindElems env kind elements cursor rest =>
    exact Approx.map _ (Approx.bind (bindArrayElements_approx h.call (h.binding env kind) elements cursor)
      fun next => bindRestWith_approx h env kind next rest)
  case bindRest env kind next rest => exact Approx.map _ (bindRestWith_approx h env kind next rest)
  case forOfNext env kind pattern body cursor =>
    exact Approx.map _ (loopIterator_approx h.call (forOfIteration_approx h env kind pattern body) h.fuel cursor)
  case forOfTurn env kind pattern body value => exact Approx.map _ (forOfIteration_approx h env kind pattern body value)
  case ret => exact Approx.refl _
  case raise => exact Approx.refl _
  all_goals rule_approx h

theorem Control.rule_approx (c : Control) : Approx (Control.rule S c) fun k => Control.rule (F k) c := by
  cases c <;> simp only [Control.rule]
  case expr env e => exact Approx.map _ (Rule.expr_approx h env e)
  case args env es => exact Approx.map _ (Rule.args_approx h env es)
  case target env t => exact Approx.map _ (Rule.target_approx h env t)
  case props env a ps => exact Approx.map _ (Rule.props_approx h env a ps)
  case members env proto c ms => exact Approx.map _ (Rule.members_approx h env proto c ms)
  case fields env a fs => exact Approx.map _ (Rule.fields_approx h env a fs)
  case bind env kind p v => exact Approx.map _ (Rule.binding_approx h env kind p v)
  case stmt env s => exact Approx.map _ (Rule.stmt_approx h env s)
  case stmts env ss => exact Approx.map _ (Rule.stmts_approx h env ss)
  case loop env fresh test update body postTest =>
    exact Approx.map _ (Rule.loop_approx h env fresh test update body postTest)
  all_goals exact Control.sem_approx h _

end approx

theorem Stack.semWith_le {frame frame' : Frame → Except Val Ret → M W Ret} (hf : ∀ f o, frame f o ⊑ frame' f o)
    (K : List Frame) (o : Except Val Ret) : Stack.semWith frame K o ⊑ Stack.semWith frame' K o := by
  induction K generalizing o with
  | nil => exact M.le_refl _
  | cons f k ih =>
    cases o
    case ok r =>
      simp only [Stack.semWith, elim_ok]
      exact M.le_bind (attempt_le (hf _ _)) fun o => ih o
    case error v =>
      simp only [Stack.semWith, elim_error]
      split
      · exact ih _
      · exact M.le_bind (attempt_le (hf _ _)) fun o => ih o

theorem Frame.sem_le {S T : Sem W} (h : S.le T) (d : Nat) (f : Frame) (o : Except Val Ret) :
    Frame.sem d S f o ⊑ Frame.sem d T f o := by
  induction d generalizing f o with
  | zero => exact M.le_refl _
  | succ d ih =>
    have rest (next : Next) : Next.semWith S (Frame.sem d S) next ⊑ Next.semWith T (Frame.sem d T) next :=
      M.le_bind (attempt_le ((Control.sem_approx h next.1).le)) fun o => Stack.semWith_le ih _ o
    cases o
    case ok r => exact M.le_bind (guarded_le (resume_le (Sem.le.hooks h) _ _)) rest
    case error v => exact M.le_bind (guarded_le (unwind_le (Sem.le.hooks h) _ _)) rest

theorem Frame.sem_le_succ (S : Sem W) (d : Nat) (f : Frame) (o : Except Val Ret) :
    Frame.sem d S f o ⊑ Frame.sem (d + 1) S f o := by
  induction d generalizing f o with
  | zero => exact M.le_outOfFuel _
  | succ d ih =>
    cases o <;> simp only [Frame.sem, elim_ok, elim_error] <;>
      exact M.le_bind (M.le_refl _) fun next =>
        M.le_bind (M.le_refl _) fun o => Stack.semWith_le ih _ o

/-! ## Stacks -/

theorem attempt_noThrow {α : Type} (m : M W α) : NoThrow (attempt m) := by
  intro s v s'
  simp only [attempt]
  cases m s <;> simp

theorem semWith_append (frame : Frame → Except Val Ret → M W Ret) (fs k : List Frame) (o : Except Val Ret) :
    attempt (Stack.semWith frame fs o) >>= Stack.semWith frame k = Stack.semWith frame (fs ++ k) o := by
  induction fs generalizing o with
  | nil => cases o <;> rfl
  | cons f fs ih =>
    have step (m : M W (Except Val Ret)) (hm : NoThrow m) :
        attempt (m >>= Stack.semWith frame fs) >>= Stack.semWith frame k =
          m >>= Stack.semWith frame (fs ++ k) := by
      rw [attempt_bind_of_noThrow hm, bind_assoc]
      exact bind_congr fun o => ih o
    cases o
    case ok r =>
      simp only [Stack.semWith, elim_ok, List.cons_append]
      exact step _ (attempt_noThrow _)
    case error v =>
      simp only [Stack.semWith, elim_error, List.cons_append]
      split
      · exact ih _
      · exact step _ (attempt_noThrow _)

theorem unwind_of_passes (h : Hooks W) (v : Val) {f : Frame} (hf : f.passes = true) :
    unwind h v f = pure (.raise v, []) := by
  cases f <;> first | rfl | simp [Frame.passes] at hf

theorem Config.rule_over (d : Nat) (S : Sem W) (o : Except Val Ret) (K : List Frame) :
    Config.rule (d + 1) S (Outcome.over o K) = Stack.semWith (Frame.sem (d + 1) S) K o := by
  cases o <;> cases K
  case ok.nil r => rfl
  case ok.cons r f k => rfl
  case error.nil v => rfl
  case error.cons v f k =>
    simp only [Outcome.over, Config.rule, Stack.semWith, elim_error]
    split
    · rename_i hf
      rw [frame_sem_error, unwind_of_passes _ _ hf, guarded_bind_semWith, pure_bind, next_semWith]
      rfl
    · rfl

/-! ## The machine as a semantics of the parts -/

/-- The machine with at most `n` steps for each part, and `n + 1` turns for the runtime loops that the evaluator
bounds (one more than the machine's own hooks give, so that the meaning of a `for … of` turn never runs out
before the machine does). -/
def Mach (n : Nat) : Sem W where
  expr env e := run false n (.expr env e, []) >>= Ret.val?
  args env es := run false n (.args env es, []) >>= Ret.vals?
  target env t := run false n (.target env t, []) >>= Ret.ref?
  props env a ps := run false n (.props env a ps, []) >>= Ret.unit?
  members env proto c ms := run false n (.members env proto c ms, []) >>= Ret.keys?
  fields env a fs := run false n (.fields env a fs, []) >>= Ret.unit?
  call := Machine.call false n
  construct := Machine.construct false n
  binding env kind p v := run false n (.bind env kind p v, []) >>= Ret.unit?
  stmt env s := run false n (.stmt env s, []) >>= Ret.flow?
  stmts env ss := run false n (.stmts env ss, []) >>= Ret.flow?
  loop env fresh test update body postTest := run false n (.loop env fresh test update body postTest, []) >>= Ret.flow?
  converse := Machine.converse false n
  fuel := n + 1

/-- `Mach n` with the machine's own bound on runtime loops: its hooks are `run`'s. -/
def Mach' (n : Nat) : Sem W :=
  { Mach n with fuel := n }

theorem Mach'_hooks (n : Nat) : (Mach' n : Sem W).hooks = hooks n := rfl

theorem Sem.le_of {S T : Sem W} (expr : ∀ env e, S.expr env e ⊑ T.expr env e)
    (args : ∀ env es, S.args env es ⊑ T.args env es) (target : ∀ env t, S.target env t ⊑ T.target env t)
    (props : ∀ env a ps, S.props env a ps ⊑ T.props env a ps)
    (members : ∀ env proto c ms, S.members env proto c ms ⊑ T.members env proto c ms)
    (fields : ∀ env a fs, S.fields env a fs ⊑ T.fields env a fs) (call : Call.le S.call T.call)
    (construct : ∀ target callee args, S.construct target callee args ⊑ T.construct target callee args)
    (binding : ∀ env kind p v, S.binding env kind p v ⊑ T.binding env kind p v)
    (stmt : ∀ env s, S.stmt env s ⊑ T.stmt env s) (stmts : ∀ env ss, S.stmts env ss ⊑ T.stmts env ss)
    (loop : ∀ env fresh test update body postTest,
      S.loop env fresh test update body postTest ⊑ T.loop env fresh test update body postTest)
    (converse : ∀ code cells told, S.converse code cells told ⊑ T.converse code cells told)
    (fuel : S.fuel ≤ T.fuel) : S.le T where
  expr env e := (expr env e).approx
  args env es := (args env es).approx
  target env t := (target env t).approx
  props env a ps := (props env a ps).approx
  members env proto c ms := (members env proto c ms).approx
  fields env a fs := (fields env a fs).approx
  call f this args := (call f this args).approx
  construct target callee args := (construct target callee args).approx
  binding env kind p v := (binding env kind p v).approx
  stmt env s := (stmt env s).approx
  stmts env ss := (stmts env ss).approx
  loop env fresh test update body postTest := (loop env fresh test update body postTest).approx
  converse code cells told := (converse code cells told).approx
  fuel := ⟨0, fun _ _ => fuel⟩

theorem Sem.le_refl (S : Sem W) : S.le S :=
  Sem.le_of (fun _ _ => M.le_refl _) (fun _ _ => M.le_refl _) (fun _ _ => M.le_refl _) (fun _ _ _ => M.le_refl _)
    (fun _ _ _ _ => M.le_refl _) (fun _ _ _ => M.le_refl _) (fun _ _ _ => M.le_refl _) (fun _ _ _ => M.le_refl _)
    (fun _ _ _ _ => M.le_refl _) (fun _ _ => M.le_refl _) (fun _ _ => M.le_refl _) (fun _ _ _ _ _ _ => M.le_refl _)
    (fun _ _ _ => M.le_refl _) (Nat.le_refl _)

theorem Mach_le {m n : Nat} (hmn : m ≤ n) {S : Sem W} (hS : S = Mach n ∨ S = Mach' n) (hfuel : m + 1 ≤ S.fuel) :
    (Mach m : Sem W).le S := by
  have mono := mono (W := W) m n hmn
  have part {α : Type} (c : Config) (p : Ret → M W α) : (run false m c >>= p : M W α) ⊑ run false n c >>= p :=
    M.le_bind (mono.run c) fun _ => M.le_refl _
  rcases hS with rfl | rfl <;>
    exact Sem.le_of (fun _ _ => part _ _) (fun _ _ => part _ _) (fun _ _ => part _ _) (fun _ _ _ => part _ _)
      (fun _ _ _ _ => part _ _) (fun _ _ _ => part _ _) mono.call mono.construct (fun _ _ _ _ => part _ _)
      (fun _ _ => part _ _) (fun _ _ => part _ _) (fun _ _ _ _ _ _ => part _ _) mono.converse hfuel

theorem Mach'_le (n : Nat) : (Mach' n : Sem W).le (Mach n) :=
  Sem.le_of (fun _ _ => M.le_refl _) (fun _ _ => M.le_refl _) (fun _ _ => M.le_refl _) (fun _ _ _ => M.le_refl _)
    (fun _ _ _ _ => M.le_refl _) (fun _ _ _ => M.le_refl _) (fun _ _ _ => M.le_refl _) (fun _ _ _ => M.le_refl _)
    (fun _ _ _ _ => M.le_refl _) (fun _ _ => M.le_refl _) (fun _ _ => M.le_refl _) (fun _ _ _ _ _ _ => M.le_refl _)
    (fun _ _ _ => M.le_refl _) (Nat.le_succ n)

/-- A run that does no more than a computation of `g`-results returns only `g`-results. -/
theorem le_kind {α : Type} (g : α → Ret) (p : Ret → M W α) (hp : ∀ a, p (g a) = pure a) {X : M W Ret} {Y : M W α}
    (h : X ⊑ g <$> Y) : X ⊑ g <$> (X >>= p) := by
  intro s
  rcases h s with hf | he
  · exact .inl hf
  · right
    have he' : X s = (g <$> Y) s := he
    simp only [Functor.map, M.bind_apply] at he' ⊢
    rw [he']
    cases Y s <;> try rfl
    case ok a s' =>
      show _ = (match p (g a) s' with
        | .ok a s' => Res.ok (g a) s'
        | .throw v s' => .throw v s'
        | .unknown why s' => .unknown why s'
        | .fuel => .fuel
        | .violated promise => .violated promise)
      rw [hp]; rfl

/-! ## Soundness, step by step -/

variable (W) in
/-- A run over frames does no more than its meaning: the control unfolded over the machine with fewer steps. -/
def RunSound (n : Nat) : Prop :=
  ∀ cfg : Config, (run false (n + 1) cfg : M W Ret) ⊑ Config.rule (n + 5) (Mach n) cfg

variable (W) in
/-- A run of a control over frames does no more than the control, its parts computed by the machine with as many
steps, then the frames. -/
def ControlSound (n : Nat) : Prop :=
  ∀ (c : Control) (K : List Frame),
    (run false n (c, K) : M W Ret) ⊑ attempt (Control.sem (Mach' n) c) >>= Stack.semWith (Frame.sem (n + 4) (Mach' n)) K

/-- One step, then the rest of the run, against the meaning of what the step pushed. -/
theorem step_sound {n : Nat} (hQ : ControlSound W n) {R : Sem W} (hR : (Mach' n).le R) (hR' : R.le (Mach n))
    {X Y : M W Next} (hX : X ⊑ Y) (k : List Frame) :
    ((Next.over k <$> guarded X) >>= run false n : M W Ret) ⊑
      attempt (guarded Y >>= Next.semWith R (Frame.sem (n + 4) R)) >>=
        Stack.semWith (Frame.sem (n + 5) (Mach n)) k := by
  rw [attempt_bind_of_noThrow (guarded_noThrow _), map_eq_pure_bind]
  simp only [bind_assoc, pure_bind]
  refine M.le_bind (guarded_le hX) fun next => ?_
  obtain ⟨c, fs⟩ := next
  simp only [Next.over]
  refine M.le_trans (hQ c (fs ++ k)) (M.le_trans (b := attempt (Control.sem R c) >>=
    Stack.semWith (Frame.sem (n + 4) R) (fs ++ k)) ?_ ?_)
  · exact M.le_bind (attempt_le (Control.sem_approx hR c).le) fun o => Stack.semWith_le (Frame.sem_le hR _) _ o
  · rw [next_semWith, attempt_bind_of_noThrow (attempt_noThrow _), bind_assoc]
    refine M.le_bind (M.le_refl _) fun o => ?_
    rw [← semWith_append]
    exact M.le_bind (M.le_refl _) fun o => Stack.semWith_le
      (fun f o => M.le_trans (Frame.sem_le_succ R _ f o) (Frame.sem_le hR' _ f o)) k o

theorem Mach_le_self (n : Nat) : (Mach n : Sem W).le (Mach n) :=
  Mach_le (Nat.le_refl n) (.inl rfl) (Nat.le_refl _)

theorem hooks_le_Mach (n : Nat) : Hooks.le (hooks n : Hooks W) (Mach n).hooks :=
  Sem.le.hooks (Mach'_le n)

/-- Entering a control, then the rest of the run, against the control's rule. -/
theorem enter_sound {n : Nat} (hQ : ControlSound W n) (c : Control) (hc : ∀ r, c ≠ .ret r) (hv : ∀ v, c ≠ .raise v)
    (k : List Frame) :
    ((Next.over k <$> guarded (enter (hooks n) c)) >>= run false n : M W Ret) ⊑
      attempt (Control.rule (Mach n) c) >>= Stack.semWith (Frame.sem (n + 5) (Mach n)) k := by
  have hX := enter_le (hooks_le_Mach (W := W) n) c
  cases hf : c.final
  · rw [Control.rule_eq (Mach n) n c hf]
    exact step_sound hQ (Mach'_le n) (Mach_le_self n) hX k
  · cases c
    case ret r => exact absurd rfl (hc r)
    case raise v => exact absurd rfl (hv v)
    case forOfNext env kind pattern body cursor =>
      have e : Control.rule (Mach n : Sem W) (.forOfNext env kind pattern body cursor) =
          guarded (enter (Mach n : Sem W).hooks (.forOfNext env kind pattern body cursor)) >>=
            Next.semWith (Mach' n) (Frame.sem (n + 4) (Mach' n)) :=
        forOfNext_eq (Mach n : Sem W) n n env kind pattern body cursor
      rw [e]
      exact step_sound hQ (Sem.le_refl _) (Mach'_le n) hX k
    all_goals simp [Control.final] at hf

theorem runSound_of {n : Nat} (hQ : ControlSound W n) : RunSound W n := by
  intro cfg
  obtain ⟨c, k⟩ := cfg
  have enter' (c : Control) (hc : ∀ r, c ≠ .ret r) (hv : ∀ v, c ≠ .raise v) :
      (run false (n + 1) (c, k) : M W Ret) ⊑ Config.rule (n + 5) (Mach n) (c, k) := by
    cases c
    case ret r => exact absurd rfl (hc r)
    case raise v => exact absurd rfl (hv v)
    all_goals
      rw [run_succ_of_none (by cases k <;> rfl)]
      cases k <;> exact enter_sound hQ _ hc hv _
  cases c
  case ret r =>
    cases k with
    | nil => rw [run_succ_of_finished rfl]; exact M.le_refl _
    | cons f k =>
      rw [run_succ_of_none rfl]
      exact step_sound hQ (Mach'_le n) (Mach_le_self n) (resume_le (hooks_le_Mach n) r f) k
  case raise v =>
    cases k with
    | nil => rw [run_succ_of_finished rfl]; exact M.le_refl _
    | cons f k =>
      rw [run_succ_of_none rfl]
      exact step_sound hQ (Mach'_le n) (Mach_le_self n) (unwind_le (hooks_le_Mach n) v f) k
  all_goals exact enter' _ (by intro _ h; cases h) (by intro _ h; cases h)

theorem controlSound_zero : ControlSound W 0 := fun _ _ => by
  rw [run_zero]; exact M.le_outOfFuel _

theorem controlSound_succ {m : Nat} (hP : RunSound W m) : ControlSound W (m + 1) := by
  intro c K
  have hMm : (Mach m : Sem W).le (Mach' (m + 1)) := Mach_le (Nat.le_succ m) (.inr rfl) (Nat.le_refl _)
  have stackLe (o : Except Val Ret) :
      (run false (m + 1) (Outcome.over o K) : M W Ret) ⊑ Stack.semWith (Frame.sem (m + 1 + 4) (Mach' (m + 1))) K o := by
    refine M.le_trans (hP _) ?_
    rw [show m + 5 = m + 4 + 1 from rfl, Config.rule_over]
    exact Stack.semWith_le (Frame.sem_le hMm _) K o
  have alone (c : Control) : (run false (m + 1) (c, []) : M W Ret) ⊑ Control.rule (Mach m) c := by
    have := hP (c, [])
    cases c
    case ret r => exact this
    case raise v => exact this
    all_goals
      first
      | exact this.trans' (attempt_bind_pure_throw _).le
      | (show _ ⊑ _; rw [← attempt_bind_pure_throw (Control.rule _ _)]; exact this)
  have part {α : Type} (g : α → Ret) (p : Ret → M W α) (hp : ∀ a, p (g a) = pure a) {Y : M W α}
      (hY : Control.rule (Mach m : Sem W) c = g <$> Y)
      (hsem : Control.sem (Mach' (m + 1) : Sem W) c = g <$> (run false (m + 1) (c, []) >>= p)) :
      (run false (m + 1) (c, K) : M W Ret) ⊑
        attempt (Control.sem (Mach' (m + 1)) c) >>= Stack.semWith (Frame.sem (m + 1 + 4) (Mach' (m + 1))) K := by
    have split := run_split (W := W) (m + 1) (c, []) K
    simp only [Config.under, List.nil_append] at split
    refine M.le_trans split (M.le_bind (attempt_le ?_) stackLe)
    rw [hsem]
    exact le_kind g p hp (hY ▸ alone c)
  have unitOf (a : Unit) : Ret.unit? (W := W) ((fun _ => Ret.unit) a) = pure a := rfl
  have other (hc : Control.rule (Mach m : Sem W) c = Control.sem (Mach m) c) (hr : ∀ r, c ≠ .ret r)
      (hv : ∀ v, c ≠ .raise v) :
      (run false (m + 1) (c, K) : M W Ret) ⊑
        attempt (Control.sem (Mach' (m + 1)) c) >>= Stack.semWith (Frame.sem (m + 1 + 4) (Mach' (m + 1))) K := by
    refine M.le_trans (hP (c, K)) ?_
    have e : Config.rule (m + 5) (Mach m : Sem W) (c, K) =
        attempt (Control.rule (Mach m) c) >>= Stack.semWith (Frame.sem (m + 5) (Mach m)) K := by
      cases c <;> cases K <;> first | rfl | exact absurd rfl (hr _) | exact absurd rfl (hv _)
    rw [e, hc]
    exact M.le_bind (attempt_le (Control.sem_approx hMm c).le) fun o => Stack.semWith_le (Frame.sem_le hMm _) K o
  cases c
  case expr env e => exact part Ret.val Ret.val? (fun _ => rfl) rfl rfl
  case args env es => exact part Ret.vals Ret.vals? (fun _ => rfl) rfl rfl
  case target env t => exact part Ret.ref Ret.ref? (fun _ => rfl) rfl rfl
  case props env a ps => exact part (fun _ => Ret.unit) Ret.unit? unitOf rfl rfl
  case members env proto c ms => exact part Ret.keys Ret.keys? (fun _ => rfl) rfl rfl
  case fields env a fs => exact part (fun _ => Ret.unit) Ret.unit? unitOf rfl rfl
  case bind env kind p v => exact part (fun _ => Ret.unit) Ret.unit? unitOf rfl rfl
  case stmt env s => exact part Ret.flow Ret.flow? (fun _ => rfl) rfl rfl
  case stmts env ss => exact part Ret.flow Ret.flow? (fun _ => rfl) rfl rfl
  case loop env fresh test update body postTest => exact part Ret.flow Ret.flow? (fun _ => rfl) rfl rfl
  case ret r => exact stackLe (.ok r)
  case raise v => exact stackLe (.error v)
  all_goals exact other rfl (by intro _ h; cases h) (by intro _ h; cases h)

/-- **Each machine run does no more than its meaning** over the machine with one step fewer. -/
theorem runSound : ∀ n, RunSound W n
  | 0 => runSound_of controlSound_zero
  | n + 1 => runSound_of (controlSound_succ (runSound n))

/-! ## The machine against the evaluator -/

/-- The evaluator's rules over `S`: the evaluator with one more unit of fuel when `S` is the evaluator. -/
def _root_.CoreJS.Sem.step (S : Sem W) : Sem W where
  expr := Rule.expr S
  args := Rule.args S
  target := Rule.target S
  props := Rule.props S
  members := Rule.members S
  fields := Rule.fields S
  call := Rule.call S
  construct := Rule.construct S
  binding := Rule.binding S
  stmt := Rule.stmt S
  stmts := Rule.stmts S
  loop := Rule.loop S
  converse := Rule.converse S
  fuel := S.fuel + 1

set_option linter.unusedSimpArgs false in
-- Each simp lemma rewrites one field's goal; the linter counts each goal on its own.
theorem Sem.at_succ (n : Nat) : (Sem.at (n + 1) : Sem W) = Sem.step (Sem.at n) := by
  simp only [Sem.at, Sem.step]
  congr <;> funext <;>
    simp only [evalExpr_succ, evalArgs_succ, evalTarget_succ, evalProps_succ, evalMembers_succ, evalFields_succ,
      callFn_succ, constructTarget_succ, bindPattern_succ, execStmt_succ, execStmts_succ, loop_succ, converse_succ] <;>
    rfl

theorem Sem.approx.step {S : Sem W} {F : Nat → Sem W} (h : S.approx F) :
    (Sem.step S).approx fun k => Sem.step (F k) where
  expr := Rule.expr_approx h
  args := Rule.args_approx h
  target := Rule.target_approx h
  props := Rule.props_approx h
  members := Rule.members_approx h
  fields := Rule.fields_approx h
  call := Rule.call_approx h
  construct := Rule.construct_approx h
  binding := Rule.binding_approx h
  stmt := Rule.stmt_approx h
  stmts := Rule.stmts_approx h
  loop := Rule.loop_approx h
  converse := Rule.converse_approx h
  fuel := by
    obtain ⟨N, hN⟩ := h.fuel
    exact ⟨N, fun k hk => Nat.succ_le_succ (hN k hk)⟩

theorem Approx.of_le {α : Type} {m m' : M W α} {F : Nat → M W α} (h : m ⊑ m') (h' : Approx m' F) : Approx m F := by
  intro s
  rcases h s with hf | he
  · exact .inl hf
  · rcases h' s with hf' | ⟨N, hN⟩
    · exact .inl (he.trans hf')
    · exact .inr ⟨N, fun k hk => (hN k hk).trans he.symm⟩

theorem Approx.shift {α : Type} {m : M W α} {F : Nat → M W α} (h : Approx m fun k => F (k + 1)) : Approx m F := by
  intro s
  rcases h s with hf | ⟨N, hN⟩
  · exact .inl hf
  · refine .inr ⟨N + 1, fun k hk => ?_⟩
    obtain ⟨j, rfl⟩ : ∃ j, k = j + 1 := ⟨k - 1, by omega⟩
    exact hN j (by omega)

theorem Sem.approx.of_le {S T : Sem W} {F : Nat → Sem W} (h : S.le T) (h' : T.approx F) : S.approx F where
  expr env e := Approx.of_le (h.expr env e).le (h'.expr env e)
  args env es := Approx.of_le (h.args env es).le (h'.args env es)
  target env t := Approx.of_le (h.target env t).le (h'.target env t)
  props env a ps := Approx.of_le (h.props env a ps).le (h'.props env a ps)
  members env proto c ms := Approx.of_le (h.members env proto c ms).le (h'.members env proto c ms)
  fields env a fs := Approx.of_le (h.fields env a fs).le (h'.fields env a fs)
  call f this args := Approx.of_le (h.call f this args).le (h'.call f this args)
  construct target callee args := Approx.of_le (h.construct target callee args).le (h'.construct target callee args)
  binding env kind p v := Approx.of_le (h.binding env kind p v).le (h'.binding env kind p v)
  stmt env s := Approx.of_le (h.stmt env s).le (h'.stmt env s)
  stmts env ss := Approx.of_le (h.stmts env ss).le (h'.stmts env ss)
  loop env fresh test update body postTest :=
    Approx.of_le (h.loop env fresh test update body postTest).le (h'.loop env fresh test update body postTest)
  converse code cells told := Approx.of_le (h.converse code cells told).le (h'.converse code cells told)
  fuel := by
    obtain ⟨N, hN⟩ := h.fuel
    obtain ⟨N', hN'⟩ := h'.fuel
    exact ⟨N', fun k hk => Nat.le_trans (hN N (Nat.le_refl N)) (hN' k hk)⟩

theorem Sem.approx.shift {S : Sem W} {F : Nat → Sem W} (h : S.approx fun k => F (k + 1)) : S.approx F where
  expr env e := Approx.shift (h.expr env e)
  args env es := Approx.shift (h.args env es)
  target env t := Approx.shift (h.target env t)
  props env a ps := Approx.shift (h.props env a ps)
  members env proto c ms := Approx.shift (h.members env proto c ms)
  fields env a fs := Approx.shift (h.fields env a fs)
  call f this args := Approx.shift (h.call f this args)
  construct target callee args := Approx.shift (h.construct target callee args)
  binding env kind p v := Approx.shift (h.binding env kind p v)
  stmt env s := Approx.shift (h.stmt env s)
  stmts env ss := Approx.shift (h.stmts env ss)
  loop env fresh test update body postTest := Approx.shift (h.loop env fresh test update body postTest)
  converse code cells told := Approx.shift (h.converse code cells told)
  fuel := by
    obtain ⟨N, hN⟩ := h.fuel
    refine ⟨N + 1, fun k hk => ?_⟩
    obtain ⟨j, rfl⟩ : ∃ j, k = j + 1 := ⟨k - 1, by omega⟩
    exact hN j (by omega)

theorem call_succ_eq (n : Nat) (callee this : Val) (args : List Val) :
    (Machine.call false (n + 1) callee this args : M W Val) = Rule.call (Mach n) callee this args := by
  cases callee with
  | host name =>
    by_cases reflectSet : name = IntrinsicName.reflectSet
    · subst name; rfl
    by_cases reflectGet : name = IntrinsicName.reflectGet
    · subst name; rfl
    by_cases reflected : name = IntrinsicName.reflectDefineProperty
    · subst name; rfl
    by_cases define : name = Object.definePropertyHandle
    · subst name; rfl
    by_cases read : name = IntrinsicName.objectGetOwnPropertyDescriptor
    · subst name; rfl
    by_cases defines : name = Object.definePropertiesHandle
    · subst name; rfl
    simp [Machine.call, dispatch, Rule.call, Mach]
  | _ => rw [Machine.call.eq_def]; rfl

theorem construct_succ_eq (n : Nat) (newTarget callee : Val) (args : List Val) :
    (Machine.construct false (n + 1) newTarget callee args : M W Val) = Rule.construct (Mach n) newTarget callee args := by
  rw [Machine.construct.eq_def]; rfl

theorem converse_succ_eq (n : Nat) (code : Nat) (cells : List (Option Addr)) (told : Told) :
    (Machine.converse false (n + 1) code cells told : M W Val) = Rule.converse (Mach n) code cells told := by
  rw [Machine.converse.eq_def]; rfl

/-- A run that does no more than a `g`-result computation `Y`, read back with `p`, does no more than `Y`. -/
theorem read_le {α : Type} (g : α → Ret) (p : Ret → M W α) (hp : ∀ a, p (g a) = pure a) {X : M W Ret} {Y : M W α}
    (h : X ⊑ g <$> Y) : X >>= p ⊑ Y := by
  have h' := M.le_bind h fun r => M.le_refl (p r)
  rwa [map_eq_pure_bind, bind_assoc, show (fun a => pure (g a) >>= p) = (pure : α → M W α) from
    funext fun a => by rw [pure_bind, hp], bind_pure] at h'

/-- A part on the machine with one more step does no more than its rule over the machine. -/
theorem part_le {α : Type} (n : Nat) (c : Control) (g : α → Ret) (p : Ret → M W α) (hp : ∀ a, p (g a) = pure a)
    {Y : M W α} (hc : Control.rule (Mach n) c = g <$> Y) (hk : ∀ r, c ≠ .ret r) (hv : ∀ v, c ≠ .raise v) :
    (run false (n + 1) (c, []) >>= p : M W α) ⊑ Y := by
  refine read_le g p hp ?_
  have h := runSound (W := W) n (c, [])
  have hrule : (Config.rule (n + 5) (Mach n) (c, []) : M W Ret) = Control.rule (Mach n) c := by
    cases c <;> first | exact absurd rfl (hk _) | exact absurd rfl (hv _) | exact attempt_bind_pure_throw _
  rwa [hrule, hc] at h

theorem Mach_succ_le (n : Nat) : (Mach (n + 1) : Sem W).le (Sem.step (Mach n)) := by
  have unit (a : Unit) : (Ret.unit? (Ret.unit) : M W Unit) = pure a := rfl
  exact Sem.le_of
    (fun env e => part_le n (.expr env e) Ret.val Ret.val? (fun _ => rfl) rfl (by simp) (by simp))
    (fun env es => part_le n (.args env es) Ret.vals Ret.vals? (fun _ => rfl) rfl (by simp) (by simp))
    (fun env t => part_le n (.target env t) Ret.ref Ret.ref? (fun _ => rfl) rfl (by simp) (by simp))
    (fun env a ps => part_le n (.props env a ps) (fun _ => Ret.unit) Ret.unit? unit rfl (by simp) (by simp))
    (fun env proto c ms =>
      part_le n (.members env proto c ms) Ret.keys Ret.keys? (fun _ => rfl) rfl (by simp) (by simp))
    (fun env a fs => part_le n (.fields env a fs) (fun _ => Ret.unit) Ret.unit? unit rfl (by simp) (by simp))
    (fun callee this args => by
      rw [show (Mach (n + 1) : Sem W).call callee this args = _ from call_succ_eq n callee this args]; exact M.le_refl _)
    (fun target callee args => by
      rw [show (Mach (n + 1) : Sem W).construct target callee args = _ from construct_succ_eq n target callee args]; exact M.le_refl _)
    (fun env kind p v => part_le n (.bind env kind p v) (fun _ => Ret.unit) Ret.unit? unit rfl (by simp) (by simp))
    (fun env s => part_le n (.stmt env s) Ret.flow Ret.flow? (fun _ => rfl) rfl (by simp) (by simp))
    (fun env ss => part_le n (.stmts env ss) Ret.flow Ret.flow? (fun _ => rfl) rfl (by simp) (by simp))
    (fun env fresh test update body postTest =>
      part_le n (.loop env fresh test update body postTest) Ret.flow Ret.flow? (fun _ => rfl) rfl (by simp)
        (by simp))
    (fun code cells told => by
      rw [show (Mach (n + 1) : Sem W).converse code cells told = _ from converse_succ_eq n code cells told]; exact M.le_refl _)
    (Nat.le_refl _)

theorem Mach_zero_approx : (Mach 0 : Sem W).approx fun k => Sem.at k where
  expr _ _ := by simp only [Mach, run_zero]; exact Approx.outOfFuel _
  args _ _ := by simp only [Mach, run_zero]; exact Approx.outOfFuel _
  target _ _ := by simp only [Mach, run_zero]; exact Approx.outOfFuel _
  props _ _ _ := by simp only [Mach, run_zero]; exact Approx.outOfFuel _
  members _ _ _ _ := by simp only [Mach, run_zero]; exact Approx.outOfFuel _
  fields _ _ _ := by simp only [Mach, run_zero]; exact Approx.outOfFuel _
  call _ _ _ := Approx.outOfFuel _
  construct _ _ _ := Approx.outOfFuel _
  binding _ _ _ _ := by simp only [Mach, run_zero]; exact Approx.outOfFuel _
  stmt _ _ := by simp only [Mach, run_zero]; exact Approx.outOfFuel _
  stmts _ _ := by simp only [Mach, run_zero]; exact Approx.outOfFuel _
  loop _ _ _ _ _ _ := by simp only [Mach, run_zero]; exact Approx.outOfFuel _
  converse _ _ _ := Approx.outOfFuel _
  fuel := ⟨1, fun k hk => hk⟩

/-- **Soundness of the machine.** Every part of the machine, whatever its step bound, either runs out of steps or
gives what the big-step evaluator gives at every large enough fuel. -/
theorem sound : ∀ n, (Mach n : Sem W).approx fun k => Sem.at k
  | 0 => Mach_zero_approx
  | n + 1 =>
    Sem.approx.shift <| Sem.approx.of_le (Mach_succ_le n) <| by
      simpa only [Sem.at_succ] using Sem.approx.step (sound n)

/-- A statement on the machine either runs out of steps or ends as the evaluator's does with enough fuel. -/
theorem execStmt_sound (n : Nat) (env : Env) (s : Stmt) :
    Approx (Machine.execStmt false n env s : M W Flow) fun k => CoreJS.execStmt k env s :=
  (sound n).stmt env s

theorem inRegion_approx {α : Type} (id : Nat) {m : M W α} {F : Nat → M W α} (h : Approx m F) :
    Approx (inRegion id m) fun k => inRegion id (F k) := by
  unfold inRegion
  exact Approx.bind (Approx.refl _) fun _ => Approx.bind h fun _ => Approx.refl _

theorem runUnits_sound (n : Nat) :
    ∀ us, Approx (Machine.runUnits false n us : M W Unit) fun k => CoreJS.runUnits k us
  | [] => Approx.refl _
  | (id, s, env) :: rest => by
    simp only [Machine.runUnits, CoreJS.runUnits, runUnit]
    exact Approx.bind (inRegion_approx id (execStmt_sound n env s)) fun _ => runUnits_sound n rest

/-- **A program on the machine** either runs out of steps or ends as the evaluator's run does with enough fuel. -/
theorem runProgram_sound (W : World) (display : Display) (n : Nat) (P : Program) :
    Machine.runProgram false W display n P = .fuel ∨
      ∃ N, ∀ k, N ≤ k → CoreJS.runProgram W display k P = Machine.runProgram false W display n P := by
  simp only [Machine.runProgram, CoreJS.runProgram]
  exact Approx.bind (Approx.refl _) (fun us => runUnits_sound n (unitsOf us)) _

end CoreJS.Machine

end
