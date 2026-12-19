module

public import Operations.StableRead
import Operations.LexicalExchange
import EsmSplit.CoreJS.AppendExchangeReplay
import EsmSplit.CoreJS.StableIntrinsic

public section

namespace EsmSplit.Approaches.Operations.StableRead

open CoreJS CoreJS.LinkedBehavior

theorem read_eq {d : StableIntrinsic} {w : World} (hw : d.Satisfied w)
    (direct : d.DirectRead) (env : Env) (fuel : Nat) :
    (evalExpr fuel env d.readExpr : M w Val) = evalExpr fuel env (padded d.property.value) := by
  match fuel with
  | 0 | 1 | 2 => rfl
  | n + 3 =>
    rw [StableIntrinsic.evalRead_ok hw direct]
    cases d.property.value <;> rfl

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

private theorem Replacement.eval {ps e r} (rhs : Replacement ps e r) {w : World}
    (hw : HostPromise.Worlds ps w) (n : Nat) (env : Env) :
    (evalExpr n env e : M w Val) = evalExpr n env r := by
  cases rhs with
  | descriptor d mem direct => exact read_eq (HostPromise.intrinsics_worlds hw d mem) direct env n
  | regexp read valid => exact regexp_eq (read w hw) valid env n

private theorem ProjectedRow.step {ps u v} (row : ProjectedRow ps u v) {w : World}
    (hw : HostPromise.Worlds ps w) (n : Nat) : (unitStep n u : M w Flow) = unitStep n v := by
  cases row with
  | keep => rfl
  | @decl id kind name env e r rhs =>
    cases n with
    | zero => rfl
    | succ n =>
      change inRegion _ (execStmt (n+1) env (.decl kind name e)) =
        inRegion _ (execStmt (n+1) env (.decl kind name r))
      cases kind <;> simp only [execStmt, rhs.eval hw n env]

private theorem rowsRun {ps a b} (rows : ProjectionRows ps a b) {w : World}
    (hw : HostPromise.Worlds ps w) (n : Nat) : (runUnits n a : M w Unit) = runUnits n b := by
  induction rows with
  | nil => rfl
  | cons first _ ih =>
    funext s
    simp only [runUnits_cons_apply, first.step hw n, ih]

theorem project_runs {ps : List HostPromise} {w : World} (hw : HostPromise.Worlds ps w)
    (n : Nat) (us : List LinkedUnit) : (runUnits n us : M w Unit) = runUnits n (projected ps us) :=
  rowsRun (projectedRows ps us) hw n

private theorem Step.runs {ps ready us vs} (step : Step ps ready us vs) :
    ExactProjectedSwap.RunsFor (HostPromise.Worlds ps) ready us vs := by
  induction step with
  | @projected us vs _ ih =>
    intro w hw d n
    rw [project_runs hw n us, project_runs hw n vs]
    exact ih w hw d n
  | exactRuns h => exact h
  | batch checked | single checked | constant checked | partner checked => exact fun w _ => checked.runs w
  | aliases pre cert => exact fun w _ => cert.runs pre w
  | append cert => exact fun w _ => ExactProjectedSwap.certReplay cert w
  | lexical a b left right safe prefixRun live =>
    exact fun w _ => LexicalExchange.runs (LexicalExchange.ofWrite a left)
      (LexicalExchange.ofWrite b right) safe prefixRun live w

theorem Replay.runs {ps ready a b} (checked : Replay ps ready a b) :
    ExactProjectedSwap.RunsFor (HostPromise.Worlds ps) ready a b := by
  cases checked with
  | raw trace => exact ExactProjectedSwap.TraceFor.runs (trace.map Step.runs)

end EsmSplit.Approaches.Operations.StableRead

end
