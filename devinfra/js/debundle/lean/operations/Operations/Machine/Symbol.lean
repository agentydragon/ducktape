module

public import Operations.Machine.Collection

public section

namespace EsmSplit.Approaches.Operations.MachineSymbol

open CoreJS CoreJS.LinkedBehavior CoreJS.Machine MachineRegion

variable {w : World} {env : Env} {r : Nat} {R : Addr → Prop} {text : JSString}

abbrev fresh (text : JSString) : Expr := .call (.prim (.globalRef "Symbol") []) [.str text]

abbrev Native (w : World) := StableIntrinsic.unreplacedSymbol.Satisfied w

private theorem binding (hw : Native w) {s : State w} :
    Evaluates s env (.prim (.globalRef "Symbol") []) 3 (.host IntrinsicName.symbol) s :=
  Evaluates.stableBinding hw.1 (by decide)

theorem evaluates {s t : State w} {a : Addr} (hw : Native w)
    (made : alloc { proto := none, props := [] } s = .ok a t) :
    Evaluates s env (fresh text) 11 (.symbol (.fresh a)) t := by
  intro k n
  change Machine.run (n+7+3) (.expr env (.prim (.globalRef "Symbol") []),.callCallee env [.str text] :: k) s = _
  rw [binding hw]
  change ((Next.over k <$> guarded (do
    give (.val (← call n (.host IntrinsicName.symbol) .undef [.str text])))) >>= Machine.run n) s = _
  cases n with
  | zero => rfl
  | succ n =>
    apply resumeValue
    change allocSymbol s = _
    simp only [allocSymbol,map_eq_pure_bind,M.bind_apply,made]
    rfl

theorem operand (hw : Native w) : Operand w r R env (fresh text) := by
  intro k h cont n
  match n with
  | 0 | 1 | 2 | 3 => exact local_outOfFuel
  | n+4 =>
    have early :
        (Machine.run (n+4) (.expr env (fresh text),k) : M w Ret) =
          Machine.run n (.ret (.val (.host IntrinsicName.symbol)),.callCallee env [.str text] :: k) := by
      funext s
      exact binding hw _ n
    rw [early]
    match n with
    | 0 | 1 | 2 | 3 | 4 | 5 | 6 | 7 => exact local_outOfFuel
    | n+8 =>
      refine advance (n := n+1) (next := fun v => (.ret (.val v), []))
        (m := allocSymbol) h ?_ (fun v _ => cont (n+1) v)
      exact (local_alloc _).bind' fun _ => local_pure _

theorem registry (hw : Native w) (direct : StableIntrinsic.unreplacedSymbol.DirectRead) :
    Operand w r R env (StableIntrinsic.unreplacedSymbol.registryExpr text) := by
  intro k h cont n
  match n with
  | 0 | 1 | 2 | 3 => exact local_outOfFuel
  | 4 | 5 | 6 =>
    have early (n : Nat) :
        (Machine.run (n+4) (.expr env (StableIntrinsic.unreplacedSymbol.registryExpr text),k) : M w Ret) =
          Machine.run n (.ret (.val (.host IntrinsicName.symbol)),.methodBase env (.str "for") [.str text] :: k) := by
      funext s
      exact binding hw _ n
    rw [early]
    exact local_outOfFuel
  | n+7 =>
    let d := StableIntrinsic.unreplacedSymbol
    have start :
        (Machine.run (n+7) (.expr env (d.registryExpr text),k) : M w Ret) =
          Machine.run n (.args env [.str text],.callArgs (.host IntrinsicName.symbolFor)
            (.host IntrinsicName.symbol) :: k) := by
      funext s
      change Machine.run (n+3+3) (.expr env (.prim (.globalRef "Symbol") []),
        .methodBase env (.str "for") [.str text] :: k) s = _
      rw [binding hw]
      change ((Next.over k <$> guarded (do
        let f ← hostMember d.binding.identity.handle d.property.key
        pure (.args env [.str text], [.callArgs f (.host IntrinsicName.symbol)]))) >>= Machine.run n) s = _
      rw [StableIntrinsic.member_ok hw direct.1 direct.2.2]
      rfl
    rw [start]
    match n with
    | 0 | 1 | 2 | 3 | 4 | 5 | 6 => exact local_outOfFuel
    | n+7 => exact cont (n+1) (.symbol (.registered text))

def check? (ps : List HostPromise) (s : State World.probe) (env : Env) :
    (e : Expr) → Option (MachineCollection.Initializer ps s env e)
  | .call (.prim (.globalRef "Symbol") []) [.str text] => do
    if mem : .intrinsic .unreplacedSymbol ∈ HostPromise.closure ps then
      match made : alloc { proto := none, props := [] } s with
      | .ok a t =>
        return ⟨11,.symbol (.fresh a),t,
          fun _ hw _ => operand (HostPromise.closure_worlds hw (.intrinsic .unreplacedSymbol) mem),by
          intro w hw d
          have linked := wi_alloc (display := d) w { proto := none, props := [] } s
          rw [made,transportResult] at linked
          exact evaluates (HostPromise.closure_worlds hw (.intrinsic .unreplacedSymbol) mem) linked⟩
      | _ => none
    else none
  | .callMethod (.prim (.globalRef name) []) (.str key) [.str text] => do
    if h : name = "Symbol" ∧ key = "for" ∧ .intrinsic .unreplacedSymbol ∈ HostPromise.closure ps then
      let ⟨direct⟩ ← StableIntrinsic.unreplacedSymbol.directRead?
      return by
        obtain ⟨rfl,rfl,mem⟩ := h
        exact ⟨13,.symbol (.registered text),s,
          fun _ hw _ => registry (HostPromise.closure_worlds hw (.intrinsic .unreplacedSymbol) mem) direct,
          fun _ hw _ => Evaluates.registry (d := .unreplacedSymbol) (HostPromise.closure_worlds hw (.intrinsic .unreplacedSymbol) mem)
            direct rfl text⟩
    else none
  | _ => none

end EsmSplit.Approaches.Operations.MachineSymbol

end
