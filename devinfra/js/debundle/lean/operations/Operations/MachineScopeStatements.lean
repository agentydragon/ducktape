module

public import Operations.MachineScopeLogic

@[expose] public section

namespace EsmSplit.Approaches.Operations.MachineScope

open CoreJS CoreJS.Machine

variable {w : World} {e e' : Env} {k l : List Frame} {a : Expr} {s : Stmt} {ss : List Stmt}

/-- Two stacks agree on every completion of a statement, including a
throw with the state left by the failing operation. -/
structure ReturnsFlow (w : World) (k l : List Frame) : Prop where
  flow : ∀ n f, (Machine.run n (.ret (.flow f), k) : M w Ret) =
    Machine.run n (.ret (.flow f), l)
  raised : ∀ n v, (Machine.run n (.raise v, k) : M w Ret) =
    Machine.run n (.raise v, l)

def ScopedStmt (s : Stmt) : Prop :=
  ∀ {w : World} {e e' : Env}, Agree s.free e e' → ∀ {k l}, ReturnsFlow w k l →
    ∀ n, (Machine.run n (.stmt e s, k) : M w Ret) = Machine.run n (.stmt e' s, l)

/-- For a recursive statement continuation it suffices to match all
[Completion Records](https://tc39.es/ecma262/#sec-completion-record-specification-type)
at the remaining step bounds, including nonlocal exits. -/
theorem ScopedStmt.bounded (scope : ScopedStmt s) (agree : Agree s.free e e') (n : Nat)
    (flow : ∀ m ≤ n, ∀ f, (Machine.run m (.ret (.flow f), k) : M w Ret) =
      Machine.run m (.ret (.flow f), l))
    (raised : ∀ m ≤ n, ∀ v, (Machine.run m (.raise v, k) : M w Ret) =
      Machine.run m (.raise v, l)) :
    (Machine.run n (.stmt e s, k) : M w Ret) = Machine.run n (.stmt e' s, l) := by
  refine (scope agree (k := k) (l := k) ⟨fun _ _ => rfl, fun _ _ => rfl⟩ n).trans ?_
  apply ResultKind.flow.bounded (.stmt e' s) n _ flow raised
  intro i j ret err
  exact scope (e := e') (e' := e') ⟨rfl, rfl, fun _ _ => rfl⟩ ⟨ret, err⟩ n

def ScopedStmts (ss : List Stmt) : Prop :=
  ∀ {w : World} {e e' : Env}, Agree (freeStmts ss) e e' → ∀ {k l}, ReturnsFlow w k l →
    ∀ n, (Machine.run n (.stmts e ss, k) : M w Ret) = Machine.run n (.stmts e' ss, l)

theorem ScopedStmts.nil : ScopedStmts [] := by
  intro w e e' _ k l ret n
  cases n with
  | zero => rfl
  | succ n => exact ret.flow n .normal

theorem ScopedStmts.cons (head : ScopedStmt s) (tail : ScopedStmts ss) : ScopedStmts (s :: ss) := by
  intro w e e' agree k l ret n
  cases n with
  | zero => rfl
  | succ n =>
    simp only [freeStmts] at agree
    apply head (agree.mono fun x hx => List.mem_append_left _ hx)
      (k := .stmtsRest e ss :: k) (l := .stmtsRest e' ss :: l) _ n
    constructor
    · intro m f
      cases m with
      | zero => rfl
      | succ m =>
        cases f with
        | normal => exact tail (agree.mono fun x hx => List.mem_append_right _ hx) ret m
        | _ => exact ret.flow m _
    · intro m err
      cases m with
      | zero => rfl
      | succ m => exact ret.raised m err

/-- A scope operation produces the same next computation on success,
or the same abrupt completion before the new scope is entered. -/
theorem enterAt (m m' : M w Env) (next next' : Env → Next) (n : Nat)
    (raised : ∀ v, (Machine.run n (.raise v, k) : M w Ret) = Machine.run n (.raise v, l))
    (same : (m >>= fun env => pure (Machine.run n (Next.over k (next env)) : M w Ret)) =
      (m' >>= fun env => pure (Machine.run n (Next.over l (next' env)) : M w Ret))) :
    (Next.over k <$> guarded (do pure (next (← m))) >>= Machine.run n) =
      (Next.over l <$> guarded (do pure (next' (← m'))) >>= Machine.run n) := by
  funext state
  have eq := congrFun same state
  rw [M.bind_apply, M.bind_apply] at eq
  simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply]
  cases h : m state <;> cases h' : m' state <;> simp only [h, h', pure] at eq <;> try contradiction
  case ok.ok =>
    obtain ⟨runEq, rfl⟩ := Res.ok.inj eq
    exact congrFun runEq _
  case throw.throw =>
    cases eq
    exact congrFun (raised _) _
  all_goals cases eq <;> rfl

theorem ReturnsFlow.enter (ret : ReturnsFlow w k l) (m m' : M w Env) (next : Env → Next) (n : Nat)
    (same : (m >>= fun env => pure (Machine.run n (Next.over k (next env)) : M w Ret)) =
      (m' >>= fun env => pure (Machine.run n (Next.over l (next env)) : M w Ret))) :
    (Next.over k <$> guarded (do pure (next (← m))) >>= Machine.run n) =
      (Next.over l <$> guarded (do pure (next (← m'))) >>= Machine.run n) :=
  enterAt m m' next next n (ret.raised n) same

theorem ScopedStmt.throwStmt (operand : Scoped a) : ScopedStmt (.throw a) := by
  intro w e e' agree k l ret n
  cases n with
  | zero => rfl
  | succ n =>
    apply operand agree (k := .throwStmt :: k) (l := .throwStmt :: l) _ n
    constructor <;> intro m err <;> cases m with
    | zero => rfl
    | succ m => exact ret.raised m err

/-- [Variable Statement](https://tc39.es/ecma262/#sec-variable-statement).
Instantiation already created the binding. A declarator without an
initializer must leave any earlier write intact. -/
theorem ScopedStmt.varDecl (x : Name) : ScopedStmt (.varDecl x) := by
  intro w e e' _ k l ret n
  cases n with
  | zero => rfl
  | succ n => exact ret.flow n .normal

/-- Opaque code is a host boundary in CoreJS. Its view of the
[Environment Record](https://tc39.es/ecma262/#sec-environment-records)
is the ordered list of declared, hoisted and free cells and the receiver.
Closure initialization writes through the same declared bindings. -/
theorem ScopedStmt.opaqueStmt (code : Nat) (decls : List (Name × DeclKind))
    (funs : List OpaqueHoist) (free : List Name) (action : OpaqueRun) :
    ScopedStmt (.opaque code decls funs free action) := by
  intro w e e' agree k l ret n
  cases n with
  | zero => rfl
  | succ n =>
    cases action with
    | world =>
      simp only [Machine.run, Config.stop?, Config.finished?, Config.pause?, Machine.step, Machine.enter,
        agree.this, opaqueCells_agree agree]
      refine advanceBind (ret.raised n) rfl fun _ => ?_
      exact advanceBind (ret.raised n) rfl fun _ => ret.flow n .normal
    | closures fns =>
      simp only [Machine.run, Config.stop?, Config.finished?, Config.pause?, Machine.step, Machine.enter,
        opaqueCells_agree agree]
      refine advanceBind (ret.raised n) ?_ fun _ => ret.flow n .normal
      exact initClosures_agree code _ decls fns _ fun x hx =>
        agree.vars x (List.mem_append_left _ hx)

theorem ScopedStmt.decl (kind : DeclKind) (x : Name) (operand : Scoped a) :
    ScopedStmt (.decl kind x a) := by
  intro w e e' agree k l ret n
  cases n with
  | zero => rfl
  | succ n =>
    have same := agree.vars x (by simp [Stmt.free])
    apply operand (agree.mono fun y hy => by simp [Stmt.free, hy])
      (k := .declStmt e kind x :: k) (l := .declStmt e' kind x :: l) _ n
    constructor
    · intro m v
      cases m with
      | zero => rfl
      | succ m =>
        let init (env : Env) : M w Unit :=
          if kind == .var then writeVar env x v else initVar env x v
        have initEq : init e = init e' := by
          simp only [init, writeVar_agree same, initVar_agree same]
        have step (env : Env) (stack : List Frame) :
            (Machine.run (m+1) (.ret (.val v), .declStmt env kind x :: stack) : M w Ret) =
            (Next.over stack <$> guarded (do init env; give (.flow .normal)) >>= Machine.run m) := by
          cases kind <;> rfl
        rw [step, step]
        rw [initEq]
        funext state
        simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply]
        cases init e' state with
        | ok _ t => exact congrFun (ret.flow m .normal) t
        | throw err t => exact congrFun (ret.raised m err) t
        | _ => rfl
    · intro m err
      cases m with
      | zero => rfl
      | succ m => exact ret.raised m err

/-- [BlockDeclarationInstantiation](https://tc39.es/ecma262/#sec-blockdeclarationinstantiation)
allocates the lexical frame before any statement executes. -/
theorem ScopedStmt.block (body : ScopedStmts ss) : ScopedStmt (.block ss) := by
  intro w e e' agree k l ret n
  cases n with
  | zero => rfl
  | succ n =>
    refine ret.enter (enterBlock e ss) (enterBlock e' ss) (fun env => (.stmts env ss, [])) n ?_
    refine enterBlock_congr (N' := freeStmts ss) ss agree (fun x hx => ?_) (fun f hf x hx => ?_)
      fun env env' inner => congrArg pure (body inner ret n)
    · by_cases hc : x ∈ lexNames ss
      · exact Or.inr hc
      · exact Or.inl (by simp [Stmt.free, hx, hc])
    · exact free_mem_freeStmts (funDecl_of_mem hf) x (by simp [Stmt.free, hx])

/-- [The if Statement](https://tc39.es/ecma262/#sec-if-statement).
ToBoolean selects one arm; a throwing test runs neither. -/
theorem ScopedStmt.ite {t f : Stmt} (test : Scoped a) (yes : ScopedStmt t) (no : ScopedStmt f) :
    ScopedStmt (.ite a t f) := by
  intro w e e' agree k l ret n
  cases n with
  | zero => rfl
  | succ n =>
    apply test (agree.mono fun x hx => List.mem_append_left _ hx) _ n
    have arms : Agree (t.free ++ f.free) e e' := agree.mono fun x hx => List.mem_append_right _ hx
    exact branch ret.raised (fun env => .iteTest env t f) (fun v => lift (toBoolean v w.hostObject))
      (fun _ env => (.stmt env t, [])) (fun _ env => (.stmt env f, []))
      (fun _ _ _ _ => rfl) (fun _ _ _ _ => rfl)
      (fun _ m => yes (arms.mono fun x hx => List.mem_append_left _ hx) ret m)
      (fun _ m => no (arms.mono fun x hx => List.mem_append_right _ hx) ret m)

/-- [CatchClauseEvaluation](https://tc39.es/ecma262/#sec-runtime-semantics-catchclauseevaluation)
with no parameter or a single binding identifier. Only a throw enters
the handler; the catch binding shadows the outer name only there. -/
theorem ScopedStmt.tryCatch {body handler : Stmt} (param : Option Name)
    (protectedBody : ScopedStmt body) (caught : ScopedStmt handler) :
    ScopedStmt (.tryCatch body param handler) := by
  intro w e e' agree k l ret n
  cases n with
  | zero => rfl
  | succ n =>
    apply protectedBody (agree.mono fun x hx => by simp [Stmt.free, hx])
      (k := .catch e param handler :: k) (l := .catch e' param handler :: l) _ n
    constructor
    · intro m f
      cases m with
      | zero => rfl
      | succ m => exact ret.flow m f
    · intro m err
      cases m with
      | zero => rfl
      | succ m =>
        cases param with
        | none => exact caught (agree.mono fun x hx => by simp [Stmt.free, hx]) ret m
        | some p =>
          let bindings : List (Name × Binding) := [(p, ⟨some err, true⟩)]
          refine ret.enter (declare e bindings) (declare e' bindings) (fun env => (.stmt env handler, [])) m ?_
          refine declare_congr (N' := handler.free) bindings agree (fun x hx => ?_)
            fun env env' inner => congrArg pure (caught inner ret m)
          by_cases hp : x = p
          · exact Or.inr (by simp [bindings, hp])
          · exact Or.inl (by simp [Stmt.free, hx, Ne.symm hp])

/-- A normal finalizer restores the saved completion. Its own throw or
jump replaces the saved completion, keeping the finalizer's effects. -/
private theorem ReturnsFlow.afterFinally (ret : ReturnsFlow w k l) (saved : Except Val Flow) :
    ReturnsFlow w (.afterFinally saved :: k) (.afterFinally saved :: l) := by
  constructor
  · intro n f
    cases n with
    | zero => rfl
    | succ n =>
      cases f with
      | normal =>
        cases saved with
        | ok flow => exact ret.flow n flow
        | error err => exact ret.raised n err
      | _ => exact ret.flow n _
  · intro n err
    cases n with
    | zero => rfl
    | succ n => exact ret.raised n err

/-- [The try Statement](https://tc39.es/ecma262/#sec-try-statement).
The finalizer runs in the enclosing scope on every completion of the body. -/
theorem ScopedStmt.tryFinally {body finalizer : Stmt} (before : ScopedStmt body)
    (cleanup : ScopedStmt finalizer) : ScopedStmt (.tryFinally body finalizer) := by
  intro w e e' agree k l ret n
  cases n with
  | zero => rfl
  | succ n =>
    have finish (saved : Except Val Flow) :=
      cleanup (agree.mono fun x hx => List.mem_append_right _ hx) (ret.afterFinally saved)
    apply before (agree.mono fun x hx => List.mem_append_left _ hx)
      (k := .finally e finalizer :: k) (l := .finally e' finalizer :: l) _ n
    constructor
    · intro m f
      cases m with
      | zero => rfl
      | succ m => exact finish (.ok f) m
    · intro m err
      cases m with
      | zero => rfl
      | succ m => exact finish (.error err) m

/-- [Break](https://tc39.es/ecma262/#sec-break-statement) and
[Continue](https://tc39.es/ecma262/#sec-continue-statement) carry a
[Completion Record](https://tc39.es/ecma262/#sec-completion-record-specification-type)
target, not a lexical reference. CoreJS models the type and optional target in `Flow`. -/
theorem jump (s : Stmt) (f : Flow) (step : ∀ (w : World) env stack n,
    (Machine.run (n+1) (.stmt env s, stack) : M w Ret) =
      Machine.run n (.ret (.flow f), stack)) : ScopedStmt s := by
  intro w e e' _ k l ret n
  cases n with
  | zero => rfl
  | succ n => rw [step, step, ret.flow]

/-- [Labelled Statements](https://tc39.es/ecma262/#sec-labelled-statements)
and switch boundaries transform flow without catching exceptions. -/
private theorem boundary (frame : Frame) (ret : ReturnsFlow w k l)
    (flow : ∀ n f, (Machine.run (n+1) (.ret (.flow f), frame :: k) : M w Ret) =
      Machine.run (n+1) (.ret (.flow f), frame :: l))
    (raised : ∀ stack n err, (Machine.run (n+1) (.raise err, frame :: stack) : M w Ret) =
      Machine.run n (.raise err, stack)) : ReturnsFlow w (frame :: k) (frame :: l) := by
  constructor
  · intro n f
    cases n with
    | zero => rfl
    | succ n => exact flow n f
  · intro n err
    cases n with
    | zero => rfl
    | succ n => rw [raised, raised, ret.raised]

theorem ScopedStmt.breakScope (body : ScopedStmt s) : ScopedStmt (.breakScope s) := by
  intro w e e' agree k l ret n
  cases n with
  | zero => rfl
  | succ n =>
    refine body agree (boundary .breakScope ret ?_ (fun _ _ _ => rfl)) n
    intro m f
    cases f <;> exact ret.flow m _

theorem ScopedStmt.labelScope (label : Name) (body : ScopedStmt s) : ScopedStmt (.labelScope label s) := by
  intro w e e' agree k l ret n
  cases n with
  | zero => rfl
  | succ n =>
    refine body agree (boundary (.labelScope label) ret ?_ (fun _ _ _ => rfl)) n
    intro m f
    cases f <;> exact ret.flow m _

theorem ScopedStmt.labelContinue (label : Name) (body : ScopedStmt s) : ScopedStmt (.labelContinue label s) := by
  intro w e e' agree k l ret n
  cases n with
  | zero => rfl
  | succ n =>
    refine body agree (boundary (.labelContinue label) ret ?_ (fun _ _ _ => rfl)) n
    intro m f
    cases f <;> exact ret.flow m _

end EsmSplit.Approaches.Operations.MachineScope

end
