module

public import Operations.LexicalExchange
public import EsmSplit.CoreJS.HostPromise
public import EsmSplit.CoreJS.RegExpFactory

public section

namespace EsmSplit.Approaches.Operations.StableRead

open CoreJS CoreJS.LinkedBehavior

/-- A resolved host identity is a value, not another global lookup. Two
sequence nodes preserve the cost of evaluating the receiver and key. -/
def padded (v : HostValue) : Expr :=
  .seq .undef (.seq .undef (match v with
    | .number bits => .num (Float.ofBits bits)
    | .identity name => .host name
    | .undef => .undef))

theorem read_eq {d : StableIntrinsic} {w : World} (hw : d.Satisfied w)
    (route : d.dispatched = true)
    (owner : modeledRealmAddr? (.host d.binding.identity.handle) = none)
    (value : modeledRealmAddr? d.property.value.val = none) (env : Env) (fuel : Nat) :
    (evalExpr fuel env d.readExpr : M w Val) = evalExpr fuel env (padded d.property.value) := by
  match fuel with
  | 0 | 1 | 2 => rfl
  | n + 3 =>
    rw [StableIntrinsic.evalRead_ok hw route owner value]
    cases d.property.value <;> rfl

private def replacement? (ds : List StableIntrinsic) (e : Expr) :
    Option ((r : Expr) × PLift (∀ w, StableIntrinsic.Worlds ds w → ∀ n env,
      (evalExpr n env e : M w Val) = evalExpr n env r)) :=
  ds.attach.findSome? fun ⟨d, hd⟩ => do
    let ⟨same⟩ ← d.readMatch e
    if ok : d.dispatched = true ∧ modeledRealmAddr? (.host d.binding.identity.handle) = none ∧
        modeledRealmAddr? d.property.value.val = none then
      return ⟨padded d.property.value, ⟨fun w hw n env => by
        rw [same, read_eq (hw d hd) ok.1 ok.2.1 ok.2.2]⟩⟩
    else none

/-- The intrinsic constructor takes two extra steps to evaluate the global
and literal argument. Preserve exhaustion at those bounds while projecting
only the modeled primitive-string constructor to a local allocation. -/
theorem regexp_eq {w : World} (read : w.StableRead (.binding "RegExp") (.identity IntrinsicName.regExp))
    {text : JSString} {data : RegExpData} (valid : regexpConstructorData [.str text] = .ok data)
    (env : Env) (fuel : Nat) :
    (evalExpr fuel env (.new (.prim (.globalRef "RegExp") []) [.str text]) : M w Val) =
      evalExpr fuel env (.seq .undef (.seq .undef (.regexp data))) := by
  match fuel with
  | 0 | 1 | 2 => rfl
  | n + 3 =>
    change (readObservedRef (.binding "RegExp") >>= fun f =>
      constructTarget (n + 2) f f [.str text] : M w Val) = _
    rw [read.readObservedRef_eq_pure (by decide), pure_bind]
    change (constructRegExp [.str text] : M w Val) = _
    unfold constructRegExp
    rw [valid]
    rfl

private def initializer? (ps : List HostPromise) (e : Expr) :
    Option ((r : Expr) × PLift (∀ w, HostPromise.Worlds ps w → ∀ n env,
      (evalExpr n env e : M w Val) = evalExpr n env r)) :=
  match e with
  | .new (.prim (.globalRef "RegExp") []) [.str text] =>
    match h : regexpConstructorData [.str text] with
    | .error _ => none
    | .ok data => ps.attach.findSome? fun
      | ⟨.observations name obs, mem⟩ => do
        let ⟨read⟩ ← HostPromise.readEvidence obs (.binding "RegExp") (.identity IntrinsicName.regExp)
        return ⟨.seq .undef (.seq .undef (.regexp data)), ⟨fun w hw n env =>
          regexp_eq (read w (hw _ mem)) h env n⟩⟩
      | _ => none
  | .get (.prim (.globalRef binding) []) (.str key) => do
    let ⟨r, ⟨same⟩⟩ ← replacement? (HostPromise.intrinsics ps) (.get (.prim (.globalRef binding) []) (.str key))
    return ⟨r, ⟨fun w hw => same w (HostPromise.intrinsics_worlds hw)⟩⟩
  | _ => none

private def project (ps : List HostPromise) (u : LinkedUnit) :
    (v : LinkedUnit) × PLift (∀ w, HostPromise.Worlds ps w → ∀ n,
      (unitStep n u : M w Flow) = unitStep n v) :=
  match u with
  | (id, .decl kind name e, env) =>
    match initializer? ps e with
    | some ⟨r, ⟨same⟩⟩ =>
      ⟨(id, .decl kind name r, env), ⟨by
        intro w hw n
        cases n with
        | zero => rfl
        | succ n =>
          change inRegion _ (execStmt (n + 1) env (.decl kind name e)) =
            inRegion _ (execStmt (n + 1) env (.decl kind name r))
          cases kind <;> simp only [execStmt, same w hw n env]⟩⟩
    | none => ⟨_, ⟨fun _ _ _ => rfl⟩⟩
  | other => ⟨other, ⟨fun _ _ _ => rfl⟩⟩

def projected (ps : List HostPromise) (us : List LinkedUnit) :=
  us.map fun u => (project ps u).1

theorem project_runs {ps : List HostPromise} {w : World} (hw : HostPromise.Worlds ps w)
    (n : Nat) (us : List LinkedUnit) : (runUnits n us : M w Unit) = runUnits n (projected ps us) := by
  induction us with
  | nil => rfl
  | cons u us ih =>
    funext s
    simp only [projected, List.map_cons, runUnits_cons_apply, (project ps u).2.down w hw n, ih]

/-- Retry the exact checker on proof-only projections. Preserve the original
diagnostic on failure; no substituted unit reaches the emitter. -/
def check (ps : List HostPromise) (ready : State World.probe) (a b : List LinkedUnit) :
    Except ExactProjectedSwap.ExchangeRefusal (PLift (∀ w, HostPromise.Worlds ps w → ∀ display n,
      runUnits n a (linkState w display ready) = runUnits n b (linkState w display ready))) := do
  let rule : ExactProjectedSwap.RuleFor (HostPromise.Worlds ps) := fun state pre x y =>
    ExactProjectedSwap.liftRule _ LexicalExchange.check? state pre x y <|>
      RegExpFactory.check? ps state pre x y
  match ExactProjectedSwap.checkScheduleFor rule ready a b with
  | .ok (_, ⟨runs⟩) => return ⟨runs⟩
  | .error reason =>
    unless !ps.isEmpty && a.any (fun u => match u.stmt with
        | .decl _ _ (.new (.prim (.globalRef "RegExp") []) [.str _])
        | .decl _ _ (.get (.prim (.globalRef _) []) (.str _)) => true
        | _ => false) do throw reason
    let .ok (_, ⟨runs⟩) := ExactProjectedSwap.checkScheduleFor rule ready
        (projected ps a) (projected ps b) |
      throw reason
    return ⟨by
      intro w hw display n
      rw [project_runs hw n a, project_runs hw n b]
      exact runs w hw display n⟩

end EsmSplit.Approaches.Operations.StableRead

end
