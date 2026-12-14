module

public import EsmSplit.CoreJS.MachineCompose
public import EsmSplit.CoreJS.RuleApprox

@[expose] public section

/-!
# CoreJS: what a machine configuration means, given a semantics of the parts

`Control.sem S c` is what the control `c` computes when its parts (subexpressions, statements, calls) are computed
by `S`; `Control.rule S c` unfolds `c` one level, by the evaluator's rule over `S`. A frame means what the machine
does with it: resume or unwind it, then the meaning of what it pushed (`Frame.sem`). The per-control lemmas
`Control.rule_eq` say that entering a control and then running what it pushed means its rule; the adequacy proofs
(`MachineSound.lean`) build on them.
-/

namespace CoreJS.Machine

open CoreJS

variable {W : World}

/-- The machine's hooks from a semantics of the parts. -/
def _root_.CoreJS.Sem.hooks (S : Sem W) : Hooks W where
  call := S.call
  construct := S.construct
  converse := S.converse
  expr := S.expr
  fuel := S.fuel

/-- One turn of a `for … of` loop on `value`, as in `execStmt`'s rule. -/
def forOfIteration (S : Sem W) (env : Env) (kind : DeclKind) (pattern : BindingPattern) (body : Stmt)
    (value : Val) : M W Flow := do
  let iterationEnv ← enterBlock env [Stmt.bind kind pattern .undef]
  S.binding iterationEnv kind pattern value
  S.stmt iterationEnv body

/-- An array pattern's rest element after its elements, as in `bindArrayPattern`. -/
def bindRestWith (S : Sem W) (env : Env) (kind : DeclKind) (next : Option IteratorCursor)
    (rest : Option BindingPattern) : M W Unit :=
  match rest with
  | none =>
    match next with
    | none => pure ()
    | some cursor => iteratorClose S.call cursor (.ok ())
  | some p => do
    let values ← next.elim (pure []) (collectIterator S.call S.fuel)
    S.binding env kind p (.obj (← alloc (arrayObject values)))

/-- What a control computes, its parts computed by `S`. -/
def Control.sem (S : Sem W) : Control → M W Ret
  | .expr env e => Ret.val <$> S.expr env e
  | .args env es => Ret.vals <$> S.args env es
  | .target env t => Ret.ref <$> S.target env t
  | .props env a ps => (fun _ => Ret.unit) <$> S.props env a ps
  | .members env proto c ms => Ret.keys <$> S.members env proto c ms
  | .fields env a fs => (fun _ => Ret.unit) <$> S.fields env a fs
  | .chain env steps value receiver shorted =>
    Ret.val <$> evalChain (S.expr env) (S.args env) S.call steps value receiver shorted
  | .bind env kind p v => (fun _ => Ret.unit) <$> S.binding env kind p v
  | .bindProps env kind pairs value =>
    (fun _ => Ret.unit) <$>
      pairs.forM fun (key, field) => do
        let key ← S.expr env key
        let v ← getProp S.call value key
        S.binding env kind field v
  | .bindElems env kind elements cursor rest =>
    (fun _ => Ret.unit) <$>
      (bindArrayElements S.call (S.binding env kind) elements cursor >>= fun next =>
        bindRestWith S env kind next rest)
  | .bindRest env kind next rest => (fun _ => Ret.unit) <$> bindRestWith S env kind next rest
  | .stmt env s => Ret.flow <$> S.stmt env s
  | .stmts env ss => Ret.flow <$> S.stmts env ss
  | .loop env fresh test update body postTest => Ret.flow <$> S.loop env fresh test update body postTest
  | .forOfNext env kind pattern body cursor =>
    Ret.flow <$> loopIterator S.call (forOfIteration S env kind pattern body) S.fuel cursor
  | .forOfTurn env kind pattern body value => Ret.flow <$> forOfIteration S env kind pattern body value
  | .ret r => pure r
  | .raise v => throwVal v

/-- A control unfolded one level: the evaluator's rule over `S` for the controls that are parts, `Control.sem`
for the others. -/
def Control.rule (S : Sem W) : Control → M W Ret
  | .expr env e => Ret.val <$> Rule.expr S env e
  | .args env es => Ret.vals <$> Rule.args S env es
  | .target env t => Ret.ref <$> Rule.target S env t
  | .props env a ps => (fun _ => Ret.unit) <$> Rule.props S env a ps
  | .members env proto c ms => Ret.keys <$> Rule.members S env proto c ms
  | .fields env a fs => (fun _ => Ret.unit) <$> Rule.fields S env a fs
  | .bind env kind p v => (fun _ => Ret.unit) <$> Rule.binding S env kind p v
  | .stmt env s => Ret.flow <$> Rule.stmt S env s
  | .stmts env ss => Ret.flow <$> Rule.stmts S env ss
  | .loop env fresh test update body postTest => Ret.flow <$> Rule.loop S env fresh test update body postTest
  | c => Control.sem S c

/-- The frames that do nothing with a throw but pass it on. -/
def Frame.passes : Frame → Bool
  | .catch .. | .finally .. | .bindElemGuard .. | .forOfTurn .. => false
  | _ => true

/-- A result `G` or a throw `E`. -/
def Outcome.elim {α β : Type} (G : α → M W β) (E : Val → M W β) : Except Val α → M W β
  | .ok a => G a
  | .error v => E v

/-- The frames `k`, each frame meaning `frame`, on the outcome of what ran above them. A throw passes the frames
that pass it untouched. -/
def Stack.semWith (frame : Frame → Except Val Ret → M W Ret) : List Frame → Except Val Ret → M W Ret
  | [] => Outcome.elim pure throwVal
  | f :: k =>
    Outcome.elim (fun r => attempt (frame f (.ok r)) >>= Stack.semWith frame k) fun v =>
      if f.passes then Stack.semWith frame k (.error v) else attempt (frame f (.error v)) >>= Stack.semWith frame k

/-- What one step left, `next`, over no frames. -/
def Next.semWith (S : Sem W) (frame : Frame → Except Val Ret → M W Ret) (next : Next) : M W Ret :=
  attempt (Control.sem S next.1) >>= Stack.semWith frame next.2

/-- What the machine does with the frame `f` on the outcome `o`, then with what it pushed, up to `d` frames deep. -/
def Frame.sem : Nat → Sem W → Frame → Except Val Ret → M W Ret
  | 0, _, _ => fun _ => unknown "model: frames nest deeper than the machine pushes them"
  | d + 1, S, f =>
    Outcome.elim (fun r => guarded (resume S.hooks r f) >>= Next.semWith S (Frame.sem d S)) fun v =>
      guarded (unwind S.hooks v f) >>= Next.semWith S (Frame.sem d S)

/-- No frame pushes frames more than three deep (`loopTest`, `loopBody`, `loopPostTest`, `loopUpdate`). -/
def Frame.rule (S : Sem W) : Frame → Except Val Ret → M W Ret :=
  Frame.sem 4 S

/-- What a configuration computes, its control unfolded one level. -/
def Config.rule (S : Sem W) : Config → M W Ret
  | (.ret r, f :: k) => attempt (Frame.rule S f (.ok r)) >>= Stack.semWith (Frame.rule S) k
  | (.raise v, f :: k) => attempt (Frame.rule S f (.error v)) >>= Stack.semWith (Frame.rule S) k
  | (c, k) => attempt (Control.rule S c) >>= Stack.semWith (Frame.rule S) k

/-! ## Laws of `attempt` -/

theorem attempt_bind_elim {α : Type} (m : M W α) (G : α → M W Ret) :
    attempt m >>= Outcome.elim G throwVal = m >>= G := by
  funext s
  simp only [M.bind_apply, attempt]
  cases m s <;> rfl

theorem attempt_bind_pure_throw (m : M W Ret) : attempt m >>= Outcome.elim pure throwVal = m := by
  rw [attempt_bind_elim, bind_pure]

theorem attempt_map_bind_elim {α β γ : Type} (f : α → β) (m : M W α) (G : β → M W γ) (E : Val → M W γ) :
    attempt (f <$> m) >>= Outcome.elim G E = attempt m >>= Outcome.elim (fun a => G (f a)) E := by
  funext s
  simp only [M.bind_apply, attempt, Functor.map]
  cases m s <;> rfl

theorem attempt_pure_bind {α γ : Type} (a : α) (g : Except Val α → M W γ) :
    attempt (pure a : M W α) >>= g = g (.ok a) := by
  funext s; rfl

theorem attempt_throwVal_bind {α γ : Type} (v : Val) (g : Except Val α → M W γ) :
    attempt (throwVal v : M W α) >>= g = g (.error v) := by
  funext s; rfl

theorem throwVal_bind' {α β : Type} (v : Val) (g : α → M W β) : (throwVal v : M W α) >>= g = throwVal v := by
  funext s; rfl

theorem elim_ok {α β : Type} (G : α → M W β) (E : Val → M W β) (a : α) : Outcome.elim G E (.ok a) = G a := rfl

theorem elim_error {α β : Type} (G : α → M W β) (E : Val → M W β) (v : Val) :
    Outcome.elim G E (.error v) = E v := rfl

theorem semWith_nil (frame : Frame → Except Val Ret → M W Ret) :
    Stack.semWith frame [] = Outcome.elim pure throwVal := rfl

theorem semWith_cons (frame : Frame → Except Val Ret → M W Ret) (f : Frame) (k : List Frame) :
    Stack.semWith frame (f :: k) =
      Outcome.elim (fun r => attempt (frame f (.ok r)) >>= Stack.semWith frame k) fun v =>
        if f.passes then Stack.semWith frame k (.error v) else attempt (frame f (.error v)) >>= Stack.semWith frame k :=
  rfl

theorem next_semWith (S : Sem W) (frame : Frame → Except Val Ret → M W Ret) (c : Control) (fs : List Frame) :
    Next.semWith S frame (c, fs) = attempt (Control.sem S c) >>= Stack.semWith frame fs := rfl

theorem guarded_bind_semWith (S : Sem W) (frame : Frame → Except Val Ret → M W Ret) (m : M W Next) :
    guarded m >>= Next.semWith S frame = m >>= Next.semWith S frame := by
  funext s
  simp only [guarded, M.bind_apply, attempt]
  cases m s <;> rfl

theorem frame_sem_ok (d : Nat) (S : Sem W) (f : Frame) (r : Ret) :
    Frame.sem (d + 1) S f (.ok r) = guarded (resume S.hooks r f) >>= Next.semWith S (Frame.sem d S) := rfl

theorem frame_sem_error (d : Nat) (S : Sem W) (f : Frame) (v : Val) :
    Frame.sem (d + 1) S f (.error v) = guarded (unwind S.hooks v f) >>= Next.semWith S (Frame.sem d S) := rfl

theorem unknown_bind' {α β : Type} (why : String) (g : α → M W β) : (unknown why : M W α) >>= g = unknown why := by
  funext s; rfl

theorem ite_bind' {α β : Type} (c : Prop) [Decidable c] (a b : M W α) (g : α → M W β) :
    (if c then a else b) >>= g = if c then a >>= g else b >>= g := by
  split <;> rfl

theorem buildBaseClass_split (eval : Env → Expr → M W Val)
    (members : Env → Addr → Addr → List ClassMember → M W (List (Bool × PropertyKey))) (env : Env)
    (name : DisplayName) (self : Bool) (ctor : Func) (ms : List ClassMember) :
    buildBaseClass eval members env name self ctor ms = (do
      let (proto, c, closed) ← baseClassStart env name ctor ms
      let keys ← members env proto c ms
      baseClassFinish eval env name self ctor ms c closed keys) := by
  simp only [buildBaseClass, baseClassStart, baseClassFinish, bind_assoc, pure_bind]

theorem finishDerived_split
    (members : Env → Addr → Addr → List ClassMember → M W (List (Bool × PropertyKey))) (eval : Env → Expr → M W Val)
    (env : Env) (name : DisplayName) (self : Bool) (ms : List ClassMember) (parents : Addr × Option Addr)
    (ctor : Option (List Stmt × SuperCall × Func)) :
    finishDerived members env name self ms parents ctor
        (fun c keys => evalStaticInitializers (eval { env with this := .obj c, home := some c }) c
          (staticInitializers ms keys)) = (do
      let (proto, c, ctorEnv) ← derivedClassStart env name parents ctor
      let keys ← members env proto c ms
      derivedClassFinish eval env name self ms ctor c ctorEnv keys) := by
  simp only [finishDerived, derivedClassStart, derivedClassFinish, bind_assoc, pure_bind]

theorem catchThrow_eq {α : Type} (m : M W α) (g : Val → M W α) :
    catchThrow m g = attempt m >>= Outcome.elim pure g := by
  funext s
  simp only [catchThrow, M.bind_apply, attempt]
  cases m s <;> rfl

theorem thenFinally_eq (m : M W Flow) (finish : Except Val Flow → M W Flow) :
    thenFinally m finish = attempt m >>= Outcome.elim (fun f => finish (.ok f)) fun v => finish (.error v) := by
  funext s
  simp only [thenFinally, M.bind_apply, attempt]
  cases m s <;> rfl

theorem elim_bind {α β γ : Type} (G : α → M W β) (E : Val → M W β) (K : β → M W γ) (o : Except Val α) :
    Outcome.elim G E o >>= K = Outcome.elim (fun a => G a >>= K) (fun v => E v >>= K) o := by
  cases o <;> rfl

/-- The `simp` set that evaluates the meaning of what the machine pushed. -/
syntax "machine_sem" : tactic

macro_rules
  | `(tactic| machine_sem) =>
    `(tactic|
      simp only [Frame.passes, Control.rule, Control.sem, enter, give, loopAdvance, Option.map_some,
        Option.map_none, Option.elim, Option.getD_some, Option.getD_none, Option.isSome_some, Option.isSome_none, guarded_bind_semWith, next_semWith,
        semWith_cons, semWith_nil, attempt_bind_elim, attempt_bind_pure_throw, attempt_map_bind_elim,
        attempt_pure_bind, attempt_throwVal_bind, elim_ok, elim_error, Frame.rule, frame_sem_ok, frame_sem_error,
        resume, unwind, Ret.val?, Ret.vals?, Ret.ref?, Ret.unit?, Ret.flow?, Ret.keys?, bind_assoc, pure_bind,
        throwVal_bind', unknown_bind', ite_bind', Sem.hooks, ite_true, ite_false, Bool.false_eq_true, ↓reduceIte] <;>
      try simp only [Rule.expr, Rule.args, Rule.target, Rule.props, Rule.members, Rule.fields, Rule.binding,
        Rule.stmt, Rule.stmts, Rule.loop, ↓reduceIte, Bool.false_eq_true, ite_true, ite_false,
        Bool.not_eq_true', catchThrow_eq, thenFinally_eq, elim_bind, evalChain, bindArrayElements, bindArrayPattern, bindRestWith,
        forOfIteration, List.forM, loopCondition, Bool.not_true, Bool.not_false, buildBaseClass_split, finishDerived_split, map_eq_pure_bind, bind_assoc, pure_bind, bind_pure, ite_bind',
        unknown_bind'])

/-- Close what `machine_sem` leaves: walk the common binds, split the branches, evaluate each branch. -/
syntax "machine_close" : tactic

macro_rules
  | `(tactic| machine_close) =>
    `(tactic|
      repeat'
        first
        | rfl
        | (apply bind_congr; intro _)
        | (split <;> try machine_sem)
        | (exfalso; simp_all; done)
        | (simp_all only [Option.some.injEq, Flow.breakTo.injEq, Flow.continueTo.injEq, Flow.ret.injEq]; subst_vars;
            try machine_sem)
        | (congr 1; funext _))

theorem Control.rule_eq_expr (S : Sem W) (env : Env) (e : Expr) :
    Control.rule S (.expr env e) = guarded (enter S.hooks (.expr env e)) >>= Next.semWith S (Frame.rule S) := by
  cases e
  case unary op a =>
    cases op
    case typeof => cases a <;> machine_sem <;> machine_close
    all_goals machine_sem <;> machine_close
  all_goals machine_sem <;> machine_close

/-- The controls whose rule is what entering them means: all but a result or a throw, which the machine hands to
the frames, and the next turn of a `for … of` loop, whose rule bounds the turns left (`forOfNext_eq`). -/
def Control.final : Control → Bool
  | .ret _ | .raise _ | .forOfNext .. => true
  | _ => false

set_option maxHeartbeats 1000000 in
theorem Control.rule_eq (S : Sem W) (c : Control) (hc : c.final = false) :
    Control.rule S c = guarded (enter S.hooks c) >>= Next.semWith S (Frame.rule S) := by
  cases c
  case expr env e => exact Control.rule_eq_expr S env e
  case ret => simp [Control.final] at hc
  case raise => simp [Control.final] at hc
  case args env es => cases es <;> machine_sem <;> machine_close
  case target env t =>
    cases t
    case superMember k =>
      machine_sem
      cases env.home <;> machine_sem <;> machine_close
    all_goals machine_sem <;> machine_close
  case props env a ps =>
    cases ps
    case nil => machine_sem
    case cons p ps => cases p <;> machine_sem <;> machine_close
  case members env proto c ms =>
    cases ms
    case nil => machine_sem
    case cons m ms => cases m <;> machine_sem <;> machine_close
  case fields env a fs =>
    cases fs
    case nil => machine_sem
    case cons f fs => obtain ⟨k, init⟩ := f; machine_sem <;> machine_close
  case chain env steps value receiver shorted =>
    cases steps
    case nil => machine_sem
    case cons step tail => cases step <;> cases shorted <;> machine_sem <;> machine_close
  case bind env kind p value => cases p <;> machine_sem <;> machine_close
  case bindProps env kind pairs value =>
    cases pairs
    case nil => machine_sem
    case cons pair rest => obtain ⟨key, field⟩ := pair; machine_sem <;> machine_close
  case bindElems env kind elements cursor rest =>
    cases elements
    case nil => machine_sem <;> machine_close
    case cons p ps =>
      cases p
      case none => machine_sem <;> machine_close
      case some p =>
        machine_sem
        apply bind_congr; intro step
        apply bind_congr; intro bound
        cases bound <;> cases step <;> machine_sem <;> machine_close
  case bindRest env kind next rest => cases next <;> cases rest <;> machine_sem <;> machine_close
  case stmt env s =>
    cases s
    case decl kind x e => cases kind <;> machine_sem <;> machine_close
    case «opaque» code decls funs free run => cases run <;> machine_sem <;> machine_close
    case tryCatch body param handler =>
      machine_sem
      apply bind_congr; intro o
      cases o <;> cases param <;> machine_sem <;> machine_close
    case tryFinally body finalizer =>
      machine_sem
      apply bind_congr; intro o
      cases o <;> machine_sem <;> machine_close
    all_goals machine_sem <;> machine_close
  case stmts env ss => cases ss <;> machine_sem <;> machine_close
  case loop env fresh test update body postTest => cases postTest <;> machine_sem <;> machine_close
  case forOfTurn => machine_sem <;> machine_close
  case forOfNext => simp [Control.final] at hc

/-- The next turn of a `for … of` loop with `n + 1` turns left means entering it, the rest with `n` turns left. -/
theorem forOfNext_eq (S : Sem W) (n : Nat) (env : Env) (kind : DeclKind) (pattern : BindingPattern) (body : Stmt)
    (cursor : IteratorCursor) :
    Control.sem { S with fuel := n + 1 } (.forOfNext env kind pattern body cursor) =
      guarded (enter S.hooks (.forOfNext env kind pattern body cursor)) >>=
        Next.semWith { S with fuel := n } (Frame.rule { S with fuel := n }) := by
  machine_sem
  simp only [loopIterator]
  machine_sem <;> machine_close

end CoreJS.Machine

end
