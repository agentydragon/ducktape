module

public import Operations.Machine.PathArray
public import EsmSplit.CoreJS.Machine.MachineCallIsolation

public section

namespace EsmSplit.Approaches.Operations.MachineArrayArgument

open CoreJS CoreJS.Machine MachinePathArray

variable {w : World}

def invoke (env : Env) (x : Name) (callee : Val) (values : List Val) (n : Nat) : M w Flow := do
  let a ← alloc (arrayObject values)
  let v ← Machine.construct (n+3) callee callee [.obj a]
  initVar env x v
  pure .normal

theorem finish (env : Env) (x : Name) (callee : Val) (a : Addr) (n : Nat) :
    (Machine.run (n+4) (.ret (.vals [.obj a]), [.newArgs callee,.declStmt env .const x]) >>=
      Ret.flow? : M w Flow) =
    (do let v ← Machine.construct (n+3) callee callee [.obj a]
        initVar env x v
        pure .normal) := by
  funext s
  change ((Next.over [.declStmt env .const x] <$> guarded (do
    give (.val (← Machine.construct (n+3) callee callee [.obj a])))) >>= Machine.run (n+3) >>= Ret.flow?) s = _
  simp only [map_eq_pure_bind,guarded,attempt,M.bind_apply]
  cases Machine.construct (n+3) callee callee [.obj a] s with
  | ok v t => exact congrFun (SharedPrefix.finish env .const x v n) t
  | _ => rfl

theorem consume (env : Env) (x : Name) (callee : Val) (values : List Val) (n : Nat) :
    (Machine.run (n+8) (.ret (.vals values),
      [.arrayDone,.argHead env false [],.newArgs callee,.declStmt env .const x]) >>= Ret.flow? : M w Flow) =
      invoke env x callee values n := by
  let k := [Frame.argHead env false [],.newArgs callee,.declStmt env .const x]
  have step : (Machine.run (n+8) (.ret (.vals values),.arrayDone :: k) : M w Ret) =
      (Next.over k <$> guarded (do give (.val (.obj (← alloc (arrayObject values))))) >>= Machine.run (n+7)) := by
    match values with
    | [] | [_] | _ :: _ :: _ => rfl
  funext s
  rw [step]
  simp only [invoke, map_eq_pure_bind, guarded, attempt, M.bind_apply]
  cases alloc (arrayObject values) s with
  | ok a t => exact congrFun (finish env x callee a n) t
  | _ => rfl

private theorem decoded {t u : State w} {v : Val} {r}
    (eq : decodeHostRef r t = .ok v u) : u = t := by
  cases r with
  | inl value => exact (Res.ok.inj eq).2.symm
  | inr value =>
    cases value <;> try exact (Res.ok.inj eq).2.symm
    simp only [decodeHostRef, fromW] at eq
    split at eq <;> cases eq
    rfl

private theorem lookup {keep s} {t u : State w} {v : Val} {ref}
    (holds : PreservedOn keep s t) (eq : readObservedRef ref t = .ok v u) : PreservedOn keep s u := by
  simp only [readObservedRef, M.bind_apply] at eq
  cases read : readHostRef ref t with
  | ok value next =>
    rw [read] at eq
    obtain ⟨reply,state,_,hit⟩ := (worldAnswer_success_iff _ _).mp read
    have same := decoded hit
    subst next
    simp only [M.bind_apply] at eq
    by_cases special : value == .host IntrinsicName.functionPrototypeToString <;>
      simp only [special, ↓reduceIte] at eq <;> cases eq <;> exact ⟨holds.kept⟩
  | _ => rw [read] at eq; cases eq

def call (env : Env) (x : Name) (binding : String) (values : List Val) (n : Nat) : M w Flow :=
  readObservedRef (.binding binding) >>= fun callee => invoke env x callee values n

theorem reduce {keep s env es} (args : Arguments keep s env es false)
    {t : State w} (holds : PreservedOn keep s t)
    (x : Name) (binding : String) (n : Nat) (enough : args.need ≤ n+8) :
    Machine.execStmt (n+8+args.frames+1+2+6) env
      (.decl .const x (.new (.prim (.globalRef binding) []) [.arr es])) t =
      call env x binding args.values n t := by
  let k := [Frame.newCallee env [.arr es],.declStmt env .const x]
  change ((Next.over k <$> guarded (do give (.val (← readObservedRef (.binding binding))))) >>=
    Machine.run (n+8+args.frames+1+2+1) >>= Ret.flow?) t = _
  simp only [map_eq_pure_bind,guarded,attempt,M.bind_apply,call]
  cases read : readObservedRef (.binding binding) t with
  | ok callee u =>
    have before := lookup holds read
    change (Machine.run (n+8+args.frames+1) (.args env es,
      [.arrayDone,.argHead env false [],.newArgs callee,.declStmt env .const x]) >>= Ret.flow?) u = _
    rw [M.bind_apply, args.run u before (by simp) _ _ enough]
    exact congrFun (consume env x callee _ n) u
  | _ => rfl

theorem frame {G : Nat → Prop} {r : Nat} {A : HeapNode → Prop}
    (away : Away r (fun _ => False) A)
    (objects : ∀ a : Addr, Runs G r a.region → A (.obj a))
    (cells : ∀ a : Addr, Runs G r a.region → A (.cell a))
    (intrinsic : ∀ i, A (.obj ⟨0,i⟩))
    {env : Env} {x : Name} {binding : String} {values : List Val}
    (dest : ∀ a, env.vars.lookup x = some a → A (.cell a))
    (safe : ∀ v ∈ values, SafeVal A v) (n : Nat) :
    ReachFrame G r (fun _ => False) [] A (FlowSafe A) (call env x binding values n : M w Flow) := by
  apply (reachFrame_readObservedRef intrinsic (.binding binding)).bind
  intro callee hc
  apply (reachFrame_alloc _ (literalArray_nodes (intrinsic _) values safe) objects).bind
  intro a ha
  have frames := machineFrames (W := w) (n+3) away objects cells intrinsic
  apply (frames.constructorFrame [] (by simp) callee callee [.obj a] hc hc
    (by simpa using safeVal_obj.mpr ha)).bind
  intro v hv
  have write : ReachFrame G r (fun _ => False) [] A (fun _ => True) (initVar env x v : M w Unit) := by
    unfold initVar
    split
    · rename_i address resolved
      exact reachFrame_setCell away _ (dest address resolved) v hv
    · exact reachFrame_unknown _ _ _ _ _ _
  exact write.bind fun _ _ => reachFrame_pure _ _ _ _ _ (FlowSafe.normal A)

end EsmSplit.Approaches.Operations.MachineArrayArgument
