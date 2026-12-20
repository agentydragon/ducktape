module

public import Operations.Machine.Projection
public import Operations.Machine.Reduction
public import Operations.SharedPrefix
public import EsmSplit.CoreJS.FreshCell
public import EsmSplit.CoreJS.RegExpFactoryRuntime
import EsmSplit.CoreJS.Machine.MachineCall

@[expose] public section

namespace EsmSplit.Approaches.Operations.MachineConstruction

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

/-- A var declaration stores the result only on normal completion. -/
theorem declaration {env : Env} {es : List Expr} {vs : List Val} {fuel n : Nat} {make : M w Val}
    (read : w.StableRead (.binding binding) (.identity identity))
    (plain : modeledRealmAddr? (.host identity) = none)
    (args : ∀ s : State w, Arguments s env es vs fuel (n+3))
    (construct : Machine.construct (n+3) (.host identity) (.host identity) vs = make)
    (x : Name) :
    Machine.execStmt (fuel+6) env (.decl .var x (.new (.prim (.globalRef binding) []) es)) =
      store env x make := by
  let k := [Frame.declStmt env .var x]
  change (Machine.run (fuel+5) (.expr env (.new (.prim (.globalRef binding) []) es), k)
    >>= Ret.flow?) = _
  funext s
  simp only [M.bind_apply, evaluateNew read plain (args s) construct, map_eq_pure_bind, guarded,
    attempt, store]
  cases make s with
  | ok v t => exact congrFun (SharedPrefix.finish env .var x v n) t
  | _ => rfl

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


theorem localStore {r : Nat} {R : Addr → Prop} {env : Env} {x : Name} {make : M w Val}
    (own : LinkedBehavior.inRegion r env x) (h : Local r R make) : Local r R (store env x make) :=
  h.bind' fun v => (local_writeVar (fun _ h => LinkedBehavior.inRegion_owns own h) v).bind' fun _ =>
    local_pure _

/-- A direct construction that allocates one object. The resolved constructor
must allocate this object with itself as newTarget at the remaining fuel.
Neither the literal argument nor the allocation reads the peer region. -/
def direct {i peer n : Nat} {env : Env} {x : Name} {arg : Expr} {v : Val}
    {s : State w} {o : Obj}
    (own : LinkedBehavior.inRegion (i+1) env x)
    (read : w.StableRead (.binding binding) (.identity identity))
    (plain : modeledRealmAddr? (.host identity) = none)
    (args : ∀ t : State w, Arguments t env [arg] [v] (n+21) (n+15))
    (construct : Machine.construct (n+15) (.host identity) (.host identity) [v] =
      (alloc o >>= fun a => pure (.obj a) : M w Val)) :
    MachineReduction.Reduction peer s (n+19)
      (i, .decl .var x (.new (.prim (.globalRef binding) []) [arg]), env) :=
  ⟨store env x (alloc o >>= fun a => pure (.obj a)),
    localStore own ((local_alloc _).bind' fun _ => local_pure _),
    fun t _ => congrFun (declaration (n := n+12) read plain args construct x) t⟩

/-- [Array ( ...values )](https://tc39.es/ecma262/#sec-array):
one Number is a uint32 length with no own indices. Other single
arguments are elements, even when they look like numbers. -/
theorem arrayLength (d : Float)
    (valid : (d == Float.ofNat (Num.truncInt d).toNat && (Num.truncInt d).toNat ≤ 4294967295) = true)
    (n : Nat) :
    (Machine.construct (n+1) (.host IntrinsicName.array) (.host IntrinsicName.array)
      [.num d] : M w Val) =
      (alloc (constructedArrayObject (Num.truncInt d).toNat []) >>= fun a => pure (.obj a)) := by
  change constructArray [.num d] = _
  simp only [constructArray, valid, ↓reduceIte, map_eq_pure_bind]

theorem arrayString (n : Nat) :
    (Machine.construct (n+1) (.host IntrinsicName.array) (.host IntrinsicName.array)
      [.str text] : M w Val) =
      (alloc (constructedArrayObject 1 [.str text]) >>= fun a => pure (.obj a)) := by
  change (Val.obj <$> alloc (constructedArrayObject 1 [.str text]) : M w Val) = _
  rw [map_eq_pure_bind]

/-- Direct Array and [RegExp](https://tc39.es/ecma262/#sec-regexp-pattern-flags)
initializers need their own binding evidence. The RegExp factory additionally
allocates a parameter cell even though it never escapes. -/
def reduce? (lookup : ∀ binding identity : String,
    Option (PLift (w.StableRead (.binding binding) (.identity identity)))) (s : State w) (peer : Nat) :
    (n : Nat) → (a : LinkedUnit) → Option (MachineReduction.Reduction peer s n a)
  | n+19, (i, .decl .var x e, env) => do
    if own : LinkedBehavior.inRegion (i+1) env x then
      match shape : e with
      | .new (.prim (.globalRef "Array") []) [.num d] =>
        let ⟨read⟩ ← lookup "Array" IntrinsicName.array
        let len := (Num.truncInt d).toNat
        if valid : d == Float.ofNat len && len ≤ 4294967295 then
          return by
            subst e
            exact direct own read (by decide) (fun _ _ => rfl) (arrayLength d valid (n+14))
        else none
      | .new (.prim (.globalRef "Array") []) [.str text] =>
        let ⟨read⟩ ← lookup "Array" IntrinsicName.array
        return by
          subst e
          exact direct own read (by decide) (fun _ _ => rfl) (arrayString (text := text) (n+14))
      | .new (.prim (.globalRef "RegExp") []) [.str text] =>
        let ⟨read⟩ ← lookup "RegExp" IntrinsicName.regExp
        match valid : regexpConstructorData [.str text] with
        | .error _ => none
        | .ok data =>
          return by
            subst e
            exact direct own read (by decide) (fun _ _ => rfl) (regexpConstruct valid (n+14))
      | .call (.var f) [.str text] =>
        let ⟨read⟩ ← lookup "RegExp" IntrinsicName.regExp
        match valid : regexpConstructorData [.str text], linked : env.vars.lookup f with
        | .ok data, some src =>
          match cell : s.cellAt src with
          | some ⟨some (.obj a), mutability⟩ =>
            match found : s.objAt a with
            | some o =>
              match plain : o.proxy, code : o.code with
              | none, some (.closure (.mk label .normal self [p] [.ret
                  (.new (.prim (.globalRef "RegExp") []) [.var y])] site) closed []) =>
                if safe : src.region ≠ peer+1 ∧ a.region ≠ peer+1 ∧ y = p ∧
                    "arguments" ∉ freeStmts [.ret (RegExpFactory.body p)] ∧
                    newTargetName ∉ freeStmts [.ret (RegExpFactory.body p)] then
                  return ⟨store env x (allocate text data),
                    localStore own ((local_newCell _).bind' fun _ =>
                      (local_alloc _).bind' fun _ => local_pure _), by
                    subst e
                    obtain ⟨hs, ha, rfl, noArgs, noTarget⟩ := safe
                    intro t stable
                    have live : readVar env f t = .ok (.obj a) t := by
                      simp only [readVar, linked, getState, M.bind_apply, stable.cells src hs, cell]
                      rfl
                    exact callDecl read valid noArgs noTarget ((stable.heap a ha).trans found) plain code live x n⟩
                else none
              | _, _ => none
            | _ => none
          | _ => none
        | _, _ => none
      | _ => none
    else none
  | _, _ => none


end EsmSplit.Approaches.Operations.MachineConstruction

end
