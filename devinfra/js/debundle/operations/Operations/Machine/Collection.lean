module

public import Operations.Machine.Object
public import Operations.Machine.Region
public import EsmSplit.CoreJS.AllocationShape
public import EsmSplit.CoreJS.Machine.Frame.MachineArgumentFrame
public import EsmSplit.CoreJS.Machine.MachineStableIntrinsic

public section

namespace EsmSplit.Approaches.Operations.MachineCollection

open CoreJS CoreJS.Machine MachineRegion

variable {w : World} {c : CollectionKind} {env : Env}

theorem constructEmpty (c : CollectionKind) (n : Nat) :
    (construct (n+1) (.host c.identity) (.host c.identity) [] : M w Val) =
      (alloc (collectionObject c) >>= fun a => pure (.obj a)) := by
  cases c <;> rfl

abbrev Native (w : World) (c : CollectionKind) :=
  w.StableRead (.binding c.global) (.identity c.identity)

theorem enter (native : Native w c) (env : Env) (k : List Frame) (n : Nat) :
    (Machine.run (n+7) (.expr env c.newExpr, k) : M w Ret) =
      (Next.over k <$> guarded (do give (.val (← construct n (.host c.identity) (.host c.identity) []))) >>=
        Machine.run n) := by
  rw [← run_newArgs]
  funext s
  have base : Evaluates s env (.prim (.globalRef c.global) []) 3 (.host c.identity) s :=
    Evaluates.stableBinding native (by cases c <;> decide)
  exact (base.beforeArguments [] k (n+2)).2


theorem evaluates {s t : State w} {a : Addr} (native : Native w c)
    (made : alloc (collectionObject c) s = .ok a t) :
    Evaluates s env c.newExpr 7 (.obj a) t := by
  intro k n
  rw [enter native]
  cases n with
  | zero => rfl
  | succ n =>
    apply resumeValue
    rw [constructEmpty, M.bind_apply, made]
    rfl

theorem operand {r R} (native : Native w c) : Operand w r R env c.newExpr := by
  intro k h cont n
  match n with
  | 0 | 1 | 2 | 3 => exact local_outOfFuel
  | 4 | 5 | 6 =>
    have early (n : Nat) :
        (Machine.run (n+4) (.expr env c.newExpr,k) : M w Ret) =
          Machine.run n (.ret (.val (.host c.identity)), .newCallee env [] :: k) := by
      funext s
      exact Evaluates.stableBinding native (by cases c <;> decide) _ n
    rw [early]
    exact local_outOfFuel
  | n+7 =>
    rw [enter native]
    apply advance (next := fun v => (.ret (.val v), [])) h
    · cases n with
      | zero => exact local_outOfFuel
      | succ n =>
        rw [constructEmpty]
        exact (local_alloc _).bind' fun _ => local_pure _
    · exact fun v _ => cont n v

open CoreJS.LinkedBehavior

structure Initializer (ps : List HostPromise) (s : State World.probe) (env : Env) (e : Expr) where
  cost : Nat
  value : Val
  next : State World.probe
  own : ∀ w, HostPromise.Worlds ps w → ∀ r, Operand w r (fun _ => False) env e
  step : ∀ w, HostPromise.Worlds ps w → ∀ d,
    Evaluates (linkState w d s) env e cost value (linkState w d next)

def direct? (ps : List HostPromise) (s : State World.probe) (env : Env) (e : Expr) :
    Option (Initializer ps s env e) := do
  let some ⟨c, eq, mem⟩ := HostPromise.newCollection? ps e | none
  match made : alloc (collectionObject c) s with
  | .ok a t =>
    have native : ∀ w, HostPromise.Worlds ps w → Native w c :=
      fun w hw => HostPromise.closure_worlds hw _ mem
    return ⟨7,.obj a,t,by
      intro w hw r
      rw [eq]
      exact operand (native w hw),by
      intro w hw d
      have linked := wi_alloc (display := d) w (collectionObject c) s
      rw [made,transportResult] at linked
      rw [eq]
      exact evaluates (native w hw) linked⟩
  | _ => none

/-- A collection as the first value of a fresh object. The remaining
fields run on the store containing both allocations and the first write. -/
def record? (ps : List HostPromise) (s : State World.probe) (env : Env) :
    (e : Expr) → Option (Initializer ps s env e)
  | .obj (.init (.str text) rhs :: tail) => do
    let ⟨key,decoded⟩ ← text.toString?.attach
    match made : alloc { proto := some objectProto, props := [] } s with
    | .ok a t =>
      let .isTrue own := (inferInstance : Decidable (a.region ≠ 0)) | none
      let field ← direct? ps t env rhs
      match put : createData a (.str key) field.value field.next with
      | .ok () mid =>
        let rest ← MachineObject.remaining? a own mid env tail
        return ⟨field.cost+5+rest.cost+1,.obj a,rest.next,
          fun w hw r => Operand.record (Fields.init (Operand.literal (v := .str text) rfl)
            (field.own w hw r) (rest.operand w r)),by
          intro w hw d k n
          have linked := wi_alloc (display := d) w { proto := some objectProto, props := [] } s
          rw [made,transportResult] at linked
          let enter : M w Next := do
            let addr ← alloc { proto := some objectProto, props := [] }
            pure (.props env addr (.init (.str text) rhs :: tail), [.objectDone addr])
          change ((Next.over k <$> guarded enter) >>= Machine.run (n+(field.cost+5+rest.cost))) (linkState w d s) = _
          simp only [enter,map_eq_pure_bind,guarded,attempt,M.bind_apply,linked]
          change Machine.run (n+(field.cost+5+rest.cost))
            (.props env a (.init (.str text) rhs :: tail),.objectDone a :: k) (linkState w d t) = _
          rw [MachineObject.initStep decoded (field.step w hw d) (createData_from_probe own put w d),
            ite_eq_right (by omega), show n+(field.cost+5+rest.cost)-(field.cost+5) = n+rest.cost by omega]
          exact rest.step w d k n⟩
      | _ => none
    | _ => none
  | _ => none

theorem finish {s t u : State w} {x : Name} {e : Expr} {kind : DeclKind} {v : Val} {cost : Nat}
    (hit : Evaluates s env e cost v t)
    (write : (if kind == .var then writeVar env x v else initVar env x v) t = .ok () u) (n : Nat) :
    Machine.execStmt (n+3+cost+1) env (.decl kind x e) s = .ok .normal u := by
  change (Machine.run (n+3+cost) (.expr env e,[.declStmt env kind x]) >>= Ret.flow?) s = _
  rw [M.bind_apply,hit,← M.bind_apply,SharedPrefix.finish,M.bind_apply,write]
  rfl

structure Declaration (ps : List HostPromise) (s : State World.probe) (u : LinkedUnit) where
  ticks : Nat
  next : State World.probe
  localStep : ∀ w, HostPromise.Worlds ps w → ∀ n,
    Local (u.id+1) (fun _ => False) (Machine.execStmt n u.env u.stmt : M w Flow)
  step : ∀ w, HostPromise.Worlds ps w → ∀ d n, ticks ≤ n →
    CoreJS.inRegion u.id (Machine.execStmt n u.env u.stmt) (linkState w d s) =
      .ok .normal (linkState w d next)

def publish? (ps : List HostPromise) (s : State World.probe)
    (check : ∀ t env e, Option (Initializer ps t env e)) : (u : LinkedUnit) → Option (Declaration ps s u)
  | (id, .decl kind x e, env) => do
    let ⟨dest,bound⟩ ← (env.vars.lookup x).attach
    let .isTrue own := (inferInstance : Decidable (dest.region = id+1)) | none
    guard (s.cellAt dest).isSome
    let h ← check {s with region := id+1} env e
    let ⟨_,written⟩ ← MachineObject.publish? h.next kind env x dest h.value bound
    return ⟨h.cost+4, {h.next.assign dest h.value with region := 0},by
      intro w hw
      exact MachineRegion.declaration (h.own w hw _) (by
        intro c eq
        rw [bound] at eq
        cases eq
        exact own) kind,by
      intro w hw d n enough
      obtain ⟨k,rfl⟩ : ∃ k, n = k+3+h.cost+1 := ⟨n-(h.cost+4),by omega⟩
      have ran := finish (h.step w hw d) (written w d) k
      rw [CoreJS.inRegion_result]
      change Machine.execStmt _ env (.decl kind x e) {linkState w d s with region := id+1} = _ at ran
      simp only [LinkedUnit.id, LinkedUnit.stmt, LinkedUnit.env, ran]
      rfl⟩
  | _ => none

def check? (ps : List HostPromise) (s : State World.probe) : (u : LinkedUnit) → Option (Declaration ps s u) :=
  publish? ps s fun t env e => direct? ps t env e <|> record? ps t env e

end EsmSplit.Approaches.Operations.MachineCollection

end
