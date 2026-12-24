module

public import Checker.Machine.Projection
public import Checker.SharedPrefix
public import EsmSplit.CoreJS.FreshCell
public import EsmSplit.CoreJS.RegExpFactoryRuntime
import EsmSplit.CoreJS.Machine.MachineCall

@[expose] public section

namespace Debundle.Checker.MachineConstruction

open CoreJS CoreJS.Machine MachineProjection

variable {w : World} {text : JSString} {data : RegExpData}

variable {binding identity : String}

/-- [EvaluateNew](https://tc39.es/ecma262/#sec-evaluatenew) first resolves
the global binding, then evaluates the arguments. Only stable reads of
identities outside the modeled realm tables yield the host handle directly. -/
theorem callee (read : w.StableRead (.binding binding) (.identity identity))
    (plain : modeledRealmAddr? (.host identity) = none)
    (env : Env) (es : List Expr) (k : List Frame) (n : Nat) :
    (Machine.run (n+5) (.expr env (.new (.prim (.globalRef binding) []) es), k) : M w Ret) =
      Machine.run n (.args env es, .newArgs (.host identity) :: k) := by
  funext s
  exact (Evaluates.beforeArguments (Evaluates.stableBinding (s := s) (env := env) read plain) es k n).2

/-- [ArgumentListEvaluation](https://tc39.es/ecma262/#sec-argument-lists-runtime-semantics-argumentlistevaluation)
at the reached state. The argument proof supplies the values and remaining
fuel; this subset requires evaluation to preserve the state. -/
def Arguments (s : State w) (env : Env) (es : List Expr) (vs : List Val) (fuel n : Nat) : Prop :=
  ∀ k, Machine.run fuel (.args env es, k) s =
    Machine.run (n+1) (.ret (.vals vs), k) s

/-- [Construct](https://tc39.es/ecma262/#sec-construct) uses the resolved
callee as newTarget. Keep the machine guard so an abrupt result goes to the
original continuation. -/
theorem evaluateNew {s : State w} {env : Env} {es : List Expr} {vs : List Val}
    {fuel n : Nat} {make : M w Val}
    (read : w.StableRead (.binding binding) (.identity identity))
    (plain : modeledRealmAddr? (.host identity) = none)
    (args : Arguments s env es vs fuel n)
    (construct : Machine.construct n (.host identity) (.host identity) vs = make)
    (k : List Frame) :
    Machine.run (fuel+5) (.expr env (.new (.prim (.globalRef binding) []) es), k) s =
      ((Next.over k <$> guarded (do give (.val (← make)))) >>= Machine.run n) s := by
  rw [callee read plain, args]
  subst make
  -- Config.pause? distinguishes a singleton result list for await.
  cases vs with
  | nil => rfl
  | cons _ rest => cases rest <;> rfl

def store (env : Env) (x : Name) (make : M w Val) : M w Flow := do
  writeVar env x (← make)
  pure .normal

abbrev Native (w : World) := w.StableRead (.binding "RegExp") (.identity IntrinsicName.regExp)

theorem regexpConstruct (valid : regexpConstructorData [.str text] = .ok data) (n : Nat) :
    (Machine.construct (n+1) (.host IntrinsicName.regExp) (.host IntrinsicName.regExp)
      [.str text] : M w Val) = (alloc (regexpObject data) >>= fun a => pure (.obj a)) := by
  change constructRegExp [.str text] = _
  unfold constructRegExp
  rw [valid]
  rfl

private theorem parameter {env : Env} {p : Name} {s : State w}
    (arg : readVar env p s = .ok (.str text) s) (n : Nat) :
    Arguments s env [.var p] [.str text] (n+6) n := by
  intro k
  let stack := Frame.argHead env false [] :: k
  change ((Next.over stack <$> guarded (do give (.val (← readVar env p)))) >>=
    Machine.run (n+4)) s = _
  simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, arg]
  rfl

private theorem factoryBody (read : Native w) (valid : regexpConstructorData [.str text] = .ok data)
    (env : Env) (p : Name) (s : State w) (arg : readVar env p s = .ok (.str text) s) (n : Nat) :
    (Machine.run (n+16) (.stmts env [.ret (RegExpFactory.body p)], []) >>= Ret.flow? >>=
      Flow.functionResult) s =
      (alloc (regexpObject data) >>= fun a => pure (.obj a)) s := by
  let k := [Frame.retStmt, Frame.stmtsRest env []]
  change (Machine.run (n+14) (.expr env (.new (.prim (.globalRef "RegExp") []) [.var p]), k)
    >>= Ret.flow? >>= Flow.functionResult) s = _
  simp only [M.bind_apply, evaluateNew read (by decide) (parameter arg (n+3))
    (regexpConstruct valid (n+2)) k, map_eq_pure_bind, guarded, attempt]
  cases alloc (W := w) (regexpObject data) s <;> rfl


open RegExpFactory (allocate)

private theorem invoke {s : State w} {a : Addr} {o : Obj} {label : DisplayName}
    {self : Bool} {p : Name} {site : Option (Nat × Nat)} {closed : Env}
    (read : Native w) (valid : regexpConstructorData [.str text] = .ok data)
    (noArgs : "arguments" ∉ freeStmts [.ret (RegExpFactory.body p)])
    (noTarget : newTargetName ∉ freeStmts [.ret (RegExpFactory.body p)])
    (obj : s.objAt a = some o) (plain : o.proxy = none)
    (code : o.code = some (.closure (RegExpFactory.factory label self p site) closed [])) (n : Nat) :
    Machine.call (n+17) (.obj a) .undef [.str text] s = allocate text data s := by
  rw [Machine.call_local obj plain code rfl rfl (n+16) .undef [.str text]]
  change (enterFunction (RegExpFactory.factory label self p site) closed .undef [.str text] >>= fun env =>
    Machine.run (n+16) (.stmts env [.ret (RegExpFactory.body p)], []) >>= Ret.flow? >>=
      Flow.functionResult) s = _
  rw [RegExpFactory.enter _ _ _ _ _ _ noArgs noTarget]
  simp only [allocate, M.bind_apply]
  cases made : newCell ⟨some (.str text), true⟩ s with
  | ok cell t =>
    let env := { closed with this := Val.undef, vars := (p, cell) :: closed.vars }
    have arg : readVar env p t = .ok (.str text) t := by
      simp [env, readVar, getState, M.bind_apply, newCell_value made]
      rfl
    exact factoryBody read valid env p t arg n
  | _ => rfl


/-- Entering the initializer, resolving the callee, evaluating its argument
and dispatching the call take ten ticks. -/
private theorem dispatchFactory {s : State w} {a : Addr} {env : Env} {f : Name}
    (live : readVar env f s = .ok (.obj a) s) (x : Name) (n : Nat) :
    Machine.execStmt (n+10) env (.decl .var x (.call (.var f) [.str text])) s =
      ((Next.over [.declStmt env .var x] <$> guarded (do
        give (.val (← Machine.call n (.obj a) .undef [.str text])))) >>=
        Machine.run n >>= Ret.flow?) s := by
  let k := [Frame.declStmt env .var x]
  change (Machine.run (n+9) (.expr env (.call (.var f) [.str text]), k) >>= Ret.flow?) s = _
  rw [M.bind_apply, (Evaluates.beforeArguments (Reads.named live) [.str text] k (n+6)).1]
  rfl

/-- With one tick missing, construction still allocates, but the nested
return cannot leave the body. Check both allocations before claiming fuel. -/
theorem callDeclFuel {s : State w} {a : Addr} {o : Obj} {label : DisplayName}
    {self : Bool} {p : Name} {site : Option (Nat × Nat)} {closed : Env}
    (read : Native w) (valid : regexpConstructorData [.str text] = .ok data)
    (noArgs : "arguments" ∉ freeStmts [.ret (RegExpFactory.body p)])
    (noTarget : newTargetName ∉ freeStmts [.ret (RegExpFactory.body p)])
    (obj : s.objAt a = some o) (plain : o.proxy = none)
    (code : o.code = some (.closure (RegExpFactory.factory label self p site) closed []))
    {env : Env} {f : Name} (live : readVar env f s = .ok (.obj a) s) (x : Name)
    {cell addr : Addr} {t u : State w}
    (made : newCell ⟨some (.str text), true⟩ s = .ok cell t)
    (allocated : alloc (regexpObject data) t = .ok addr u) :
    Machine.execStmt 26 env (.decl .var x (.call (.var f) [.str text])) s = .fuel := by
  let inner := { closed with this := Val.undef, vars := (p, cell) :: closed.vars }
  have arg : readVar inner p t = .ok (.str text) t := by
    simp [inner, readVar, getState, M.bind_apply, newCell_value made]
    rfl
  have short : Machine.call 16 (.obj a) .undef [.str text] s = .fuel := by
    rw [Machine.call_local obj plain code rfl rfl 15 .undef [.str text]]
    change (enterFunction (RegExpFactory.factory label self p site) closed .undef [.str text] >>= fun env =>
      Machine.run 15 (.stmts env [.ret (RegExpFactory.body p)], []) >>= Ret.flow? >>=
        Flow.functionResult) s = _
    rw [RegExpFactory.enter _ _ _ _ _ _ noArgs noTarget]
    simp only [M.bind_apply, made]
    let k := [Frame.retStmt, Frame.stmtsRest inner []]
    change (Machine.run 13 (.expr inner (RegExpFactory.body p), k) >>= Ret.flow? >>=
      Flow.functionResult) t = _
    simp only [RegExpFactory.body, M.bind_apply, evaluateNew read (by decide) (parameter arg 2)
      (regexpConstruct valid 1) k, map_eq_pure_bind, guarded, attempt, allocated] <;> rfl
  rw [dispatchFactory live x 16]
  simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, short]

theorem callDecl {s : State w} {a : Addr} {o : Obj} {label : DisplayName}
    {self : Bool} {p : Name} {site : Option (Nat × Nat)} {closed : Env}
    (read : Native w) (valid : regexpConstructorData [.str text] = .ok data)
    (noArgs : "arguments" ∉ freeStmts [.ret (RegExpFactory.body p)])
    (noTarget : newTargetName ∉ freeStmts [.ret (RegExpFactory.body p)])
    (obj : s.objAt a = some o) (plain : o.proxy = none)
    (code : o.code = some (.closure (RegExpFactory.factory label self p site) closed []))
    {env : Env} {f : Name} (live : readVar env f s = .ok (.obj a) s) (x : Name) (n : Nat) :
    Machine.execStmt (n+27) env (.decl .var x (.call (.var f) [.str text])) s =
      store env x (allocate text data) s := by
  rw [dispatchFactory live x (n+17)]
  simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply,
    invoke read valid noArgs noTarget obj plain code, store, allocate]
  cases newCell ⟨some (.str text), true⟩ s with
  | ok cell t =>
    simp only
    cases alloc (regexpObject data) t with
    | ok addr u =>
      have done := congrFun (SharedPrefix.finish (w := w) env .var x (.obj addr) (n+14)) u
      simp only [M.bind_apply] at done
      exact done
    | _ => rfl
  | _ => rfl

end Debundle.Checker.MachineConstruction

end
