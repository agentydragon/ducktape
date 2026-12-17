module

public import Operations.JointPlacement
public import Operations.LexicalExchange
public import Operations.MachineCapture
public import EsmSplit.CoreJS.HostPromise
public import EsmSplit.CoreJS.RegExpFactory
public import EsmSplit.CoreJS.StableIntrinsic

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
    (direct : d.DirectRead) (env : Env) (fuel : Nat) :
    (evalExpr fuel env d.readExpr : M w Val) = evalExpr fuel env (padded d.property.value) := by
  match fuel with
  | 0 | 1 | 2 => rfl
  | n + 3 =>
    rw [StableIntrinsic.evalRead_ok hw direct]
    cases d.property.value <;> rfl

private def replacement? (ds : List StableIntrinsic) (e : Expr) :
    Option ((r : Expr) × PLift (∀ w, StableIntrinsic.Worlds ds w → ∀ n env,
      (evalExpr n env e : M w Val) = evalExpr n env r)) :=
  ds.attach.findSome? fun ⟨d, hd⟩ => do
    let ⟨same⟩ ← d.readMatch e
    let ⟨direct⟩ ← d.directRead?
    return ⟨padded d.property.value, ⟨fun w hw n env => by
      rw [same, read_eq (hw d hd) direct]⟩⟩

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
      | ⟨.observations _ obs, mem⟩ => do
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

/-- Use the original read for publication. The evaluator needs four ticks
here, independently of the ten-tick machine budget. Both orders run out
of fuel before returning a pair of successful declarations below four. -/
private theorem captureSwap {w : World} {entry : StableIntrinsic} {s : State w}
    {x y : Name} {env scope : Env} {dest marker : Addr} {old : Val}
    (promised : entry.Satisfied w) (direct : entry.DirectRead)
    (bound : env.vars.lookup x = some dest) (live : s.cellAt dest = some ⟨some old, true⟩)
    (target : scope.vars.lookup y = some marker) (apart : dest ≠ marker)
    (i j : Nat) (num : Float) (fuel : Nat) :
    let capture : LinkedUnit := (i, .decl .var x entry.readExpr, env)
    let literal : LinkedUnit := (j, .decl .const y (.num num), scope)
    runUnits fuel [capture, literal] s = runUnits fuel [literal, capture] s := by
  intro capture literal
  have mark (n : Nat) (t : State w) :
      unitStep (n+2) literal t = .ok .normal {t.assign marker (.num num) with region := 0} := by
    simp only [literal, unitStep, LinkedUnit.id, LinkedUnit.env, runUnit, CoreJS.inRegion,
      execStmt, evalExpr, pure_bind, initVar, target]
    rfl
  let v := entry.property.value.val
  have save (n : Nat) (t : State w) (cell : t.cellAt dest = some ⟨some old, true⟩) :
      unitStep (n+4) capture t = .ok .normal {t.assign dest v with region := 0} := by
    have active : ({t with region := i+1} : State w).cellAt dest = some ⟨some old, true⟩ := cell
    simp only [capture, unitStep, LinkedUnit.id, LinkedUnit.env, runUnit, CoreJS.inRegion,
      execStmt, StableIntrinsic.evalRead_ok promised direct, pure_bind, writeVar, bound,
      M.bind_apply, getState, modifyState, active]
    rfl
  match fuel with
  | 0 | 1 => rfl
  | 2 | 3 =>
    rw [runUnits_cons_apply _ literal, mark]
    rfl
  | n+4 =>
    have kept : ({s.assign marker (.num num) with region := 0} : State w).cellAt dest =
        some ⟨some old, true⟩ := (s.cellAt_assign_other marker (.num num) dest apart).trans live
    have states :
        {({s.assign dest v with region := 0}).assign marker (.num num) with region := 0} =
          {({s.assign marker (.num num) with region := 0}).assign dest v with region := 0} := by
      simpa only [State.assign] using congrArg (fun t : State w => {t with region := 0})
        (s.assign_comm dest marker v (.num num) apart)
    simp only [runUnits_cons_apply, save n s live, mark (n+2), save n _ kept, states]

private theorem firstRuns {ps : List HostPromise} {ready : State World.probe} {a b : LinkedUnit}
    (first : MachineCapture.First ps ready a b) :
    ExactProjectedSwap.RunsFor (HostPromise.Worlds ps) ready [a,b] [b,a] := by
  cases first with
  | read capture marker apart =>
    intro w hw d n
    obtain ⟨old, live⟩ := capture.live
    obtain ⟨entry, mem, same, direct⟩ := capture.descriptor
    rw [same]
    exact captureSwap (HostPromise.intrinsics_worlds hw entry mem) direct capture.bound
      (old := old) live marker apart _ _ _ n

/-- Reuse the resolved descriptor, writable cell and matching candidate
rows already inspected by the machine. The two runners keep their own budgets. -/
theorem comparedRuns {ps : List HostPromise} {ready : State World.probe} {us vs : List LinkedUnit}
    (comparison : MachineCapture.Comparison ps ready us vs) :
    ExactProjectedSwap.RunsFor (HostPromise.Worlds ps) ready us vs := by
  obtain ⟨a, b, rfl, seen, tail⟩ := comparison.rows
  intro w hw d n
  rw [← runUnits_same n tail]
  cases seen with
  | inl first => exact firstRuns first w hw d n
  | inr back => exact (firstRuns back w hw d n).symm

/-- Certify the actual displaced capture once for both placement and startup. -/
def jointCapture? (ps : List HostPromise) (work : MachineFamily.Prepared p q)
    (saved : Thunk (Option (PLift (MachineFamily.Boundary work.pair)))) :
    Option (PLift (MachineFamily.CheckedFor (HostPromise.Worlds ps) p q ∧
      ExactProjectedSwap.RunsFor (HostPromise.Worlds ps) work.pair.before.ready
        work.rows.before.units work.rows.after.units)) := do
  let ⟨comparison⟩ ← MachineCapture.compared? ps work.pair.before.ready
    (work.rows.before.units.take work.count) (work.rows.after.units.take work.count)
  JointPlacement.finishFor (HostPromise.Worlds ps) work saved (comparedRuns comparison) comparison.machine

/-- Compare the two actual lexical prefixes, including the value of
each alias at its read. The machine writes also determine the evaluator
result, so placement needs no second exchange script for these rows. -/
def jointLexical? (work : MachineFamily.Prepared p q)
    (saved : Thunk (Option (PLift (MachineFamily.Boundary work.pair)))) :
    Option (MachineFamily.Checked p q × PLift (∀ w d fuel,
      runUnits fuel work.rows.before.units (linkState w d work.pair.before.ready) =
        runUnits fuel work.rows.after.units (linkState w d work.pair.before.ready))) := do
  let us := work.rows.before.units.take work.count
  let vs := work.rows.after.units.take work.count
  let left ← MachinePrefix.lexicalBudget? work.pair.before.ready us
  let right ← MachinePrefix.lexicalBudget? work.pair.before.ready vs
  let ⟨same, machine⟩ ← MachinePrefix.compareBudgets? left.toPrefixBudget right.toPrefixBudget
  let .isTrue empty := (inferInstance : Decidable (us.isEmpty = vs.isEmpty)) | none
  let ⟨⟨checked, ran⟩⟩ ← JointPlacement.finishFor (fun _ => True) work saved
    (by
      intro w _ d n
      rw [LexicalExchange.lexicalRun left.lexical, LexicalExchange.lexicalRun right.lexical, same, empty])
    (fun w _ d n => machine w d (n+2))
  return (⟨checked.sameExports, fun w => checked.before w trivial⟩, ⟨fun w => ran w trivial⟩)

private def captureFirst? (ps : List HostPromise) (ready : State World.probe) :
    (a b : LinkedUnit) → Option (PLift (ExactProjectedSwap.RunsFor (HostPromise.Worlds ps) ready [a,b] [b,a]))
  | (i, .decl .var x e, env), (j, .decl .const y (.num num), scope) => do
    let capture ← MachineIntrinsicBudget.capture? ps ready i env x e
    let some marker := (scope.vars.lookup y).attach | none
    let .isTrue apart := (inferInstance : Decidable (capture.dest ≠ marker.val)) | none
    return ⟨firstRuns (.read capture marker.property apart)⟩
  | _, _ => none

/-- Discharge this exchange on the original rows without synthesizing
padded expressions. Only the initial pair has the checked link state. -/
def capture? (ps : List HostPromise) : ExactProjectedSwap.RuleFor (HostPromise.Worlds ps)
  | ready, [], a, b =>
    match captureFirst? ps ready a b with
    | some proof => some proof
    | none => do
      let ⟨back⟩ ← captureFirst? ps ready b a
      return ⟨fun w hw d n => (back w hw d n).symm⟩
  | _, _ :: _, _, _ => none

/-- Retry the exact checker on proof-only projections. Preserve the original
diagnostic on failure; no substituted unit reaches the emitter. -/
def check (ps : List HostPromise) (ready : State World.probe) (a b : List LinkedUnit)
    (plan : Option (List Nat)) :
    Except ExactProjectedSwap.ExchangeRefusal (PLift (∀ w, HostPromise.Worlds ps w → ∀ display n,
      runUnits n a (linkState w display ready) = runUnits n b (linkState w display ready))) := do
  let rule : ExactProjectedSwap.RuleFor (HostPromise.Worlds ps) := fun state pre x y =>
    ExactProjectedSwap.liftRule _ LexicalExchange.check? state pre x y <|>
      capture? ps state pre x y <|> RegExpFactory.check? ps state pre x y
  match ExactProjectedSwap.checkScheduleFor rule ready a b plan with
  | .ok (_, ⟨runs⟩) => return ⟨runs⟩
  | .error reason =>
    unless !ps.isEmpty && a.any (fun u => match u.stmt with
        | .decl _ _ (.new (.prim (.globalRef "RegExp") []) [.str _])
        | .decl _ _ (.get (.prim (.globalRef _) []) (.str _)) => true
        | _ => false) do throw reason
    let .ok (_, ⟨runs⟩) := ExactProjectedSwap.checkScheduleFor rule ready
        (projected ps a) (projected ps b) plan |
      throw reason
    return ⟨by
      intro w hw display n
      rw [project_runs hw n a, project_runs hw n b]
      exact runs w hw display n⟩

end EsmSplit.Approaches.Operations.StableRead

end
