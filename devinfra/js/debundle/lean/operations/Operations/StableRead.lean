module

public import Operations.LexicalExchange
public import EsmSplit.CoreJS.HostPromise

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

private def project (ds : List StableIntrinsic) (u : LinkedUnit) :
    (v : LinkedUnit) × PLift (∀ w, StableIntrinsic.Worlds ds w → ∀ n,
      (unitStep n u : M w Flow) = unitStep n v) :=
  match u with
  | (id, .decl kind name e, env) =>
    match replacement? ds e with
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

def projected (ds : List StableIntrinsic) (us : List LinkedUnit) :=
  us.map fun u => (project ds u).1

theorem project_runs {ds : List StableIntrinsic} {w : World} (hw : StableIntrinsic.Worlds ds w)
    (n : Nat) (us : List LinkedUnit) : (runUnits n us : M w Unit) = runUnits n (projected ds us) := by
  induction us with
  | nil => rfl
  | cons u us ih =>
    funext s
    simp only [projected, List.map_cons, runUnits_cons_apply, (project ds u).2.down w hw n, ih]

/-- Retry the exact checker on proof-only projections. Preserve the original
diagnostic on failure; no substituted unit reaches the emitter. -/
def check (ps : List HostPromise) (ready : State World.probe) (a b : List LinkedUnit) :
    Except ExactProjectedSwap.ExchangeRefusal (PLift (∀ w, HostPromise.Worlds ps w → ∀ display n,
      runUnits n a (linkState w display ready) = runUnits n b (linkState w display ready))) := do
  match ExactProjectedSwap.checkScheduleWith LexicalExchange.check? ready a b with
  | .ok (_, ⟨runs⟩) => return ⟨fun w _ => runs w⟩
  | .error reason =>
    let ds := HostPromise.intrinsics ps
    unless !ds.isEmpty && a.any (fun u => match u.stmt with
        | .decl _ _ (.get (.prim (.globalRef _) []) (.str _)) => true
        | _ => false) do throw reason
    let .ok (_, ⟨runs⟩) := ExactProjectedSwap.checkScheduleWith LexicalExchange.check? ready
        (projected ds a) (projected ds b) |
      throw reason
    return ⟨by
      intro w hw display n
      have facts := HostPromise.intrinsics_worlds hw
      rw [project_runs facts n a, project_runs facts n b]
      exact runs w display n⟩

end EsmSplit.Approaches.Operations.StableRead

end
