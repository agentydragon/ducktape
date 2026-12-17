module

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

/-- The exact descriptor or native constructor selected by projection. The
replacement costs the same fuel as the original expression. -/
inductive Replacement (ps : List HostPromise) : Expr → Expr → Prop where
  | descriptor (d : StableIntrinsic) (mem : d ∈ HostPromise.intrinsics ps) (direct : d.DirectRead) :
      Replacement ps d.readExpr (padded d.property.value)
  | regexp {text : JSString} {data : RegExpData}
      (read : ∀ w, HostPromise.Worlds ps w → w.StableRead (.binding "RegExp") (.identity IntrinsicName.regExp))
      (valid : regexpConstructorData [.str text] = .ok data) :
      Replacement ps (.new (.prim (.globalRef "RegExp") []) [.str text]) (.seq .undef (.seq .undef (.regexp data)))

private def initializer? (ps : List HostPromise) (e : Expr) :
    Option ((r : Expr) × PLift (Replacement ps e r)) :=
  match e with
  | .new (.prim (.globalRef "RegExp") []) [.str text] =>
    match h : regexpConstructorData [.str text] with
    | .error _ => none
    | .ok data => ps.attach.findSome? fun
      | ⟨.observations _ obs, mem⟩ => do
        let ⟨read⟩ ← HostPromise.readEvidence obs (.binding "RegExp") (.identity IntrinsicName.regExp)
        return ⟨_, ⟨.regexp (fun w hw => read w (hw _ mem)) h⟩⟩
      | _ => none
  | .get (.prim (.globalRef binding) []) (.str key) =>
    (HostPromise.intrinsics ps).attach.findSome? fun ⟨d, mem⟩ => do
      let ⟨same⟩ ← d.readMatch (.get (.prim (.globalRef binding) []) (.str key))
      let ⟨direct⟩ ← d.directRead?
      return ⟨padded d.property.value, ⟨by rw [same]; exact .descriptor d mem direct⟩⟩
  | _ => none

inductive ProjectedRow (ps : List HostPromise) : LinkedUnit → LinkedUnit → Prop where
  | keep (u) : ProjectedRow ps u u
  | decl {id kind name env e r} (rhs : Replacement ps e r) :
      ProjectedRow ps (id, .decl kind name e, env) (id, .decl kind name r, env)

inductive ProjectionRows (ps : List HostPromise) : List LinkedUnit → List LinkedUnit → Prop where
  | nil : ProjectionRows ps [] []
  | cons {u v us vs} (first : ProjectedRow ps u v) (rest : ProjectionRows ps us vs) :
      ProjectionRows ps (u :: us) (v :: vs)

private def project (ps : List HostPromise) (u : LinkedUnit) :
    (v : LinkedUnit) × PLift (ProjectedRow ps u v) :=
  match u with
  | (id, .decl kind name e, env) =>
    match initializer? ps e with
    | some ⟨r, ⟨same⟩⟩ => ⟨_, ⟨.decl same⟩⟩
    | none => ⟨_, ⟨.keep _⟩⟩
  | other => ⟨_, ⟨.keep other⟩⟩

def projected (ps : List HostPromise) (us : List LinkedUnit) :=
  us.map fun u => (project ps u).1

/-- The row witnesses come from the same map that supplies the replay
input. The audit receives them without matching descriptors again. -/
theorem projectedRows (ps : List HostPromise) (us : List LinkedUnit) :
    ProjectionRows ps us (projected ps us) := by
  induction us with
  | nil => exact .nil
  | cons u us ih => exact .cons (project ps u).2.down ih

inductive Replay (ps : List HostPromise) (ready : State World.probe) (a b : List LinkedUnit) : Type where
  | raw (runs : ExactProjectedSwap.RunsFor (HostPromise.Worlds ps) ready a b)
  | projected (saved : ∃ left right, ProjectionRows ps a left ∧
      ProjectionRows ps b right ∧ ExactProjectedSwap.RunsFor (HostPromise.Worlds ps) ready left right)

/-- Use the original read for publication. The evaluator needs four ticks
here, independently of the ten-tick machine budget. Both orders run out
of fuel before returning a pair of successful declarations below four. -/
private theorem captureSwap {w : World} {entry : StableIntrinsic} {s : State w}
    {x y : Name} {env scope : Env} {dest marker : Addr} {kind : DeclKind}
    (promised : entry.Satisfied w) (direct : entry.DirectRead)
    (bound : env.vars.lookup x = some dest) (access : MachineIntrinsicBudget.Access s dest kind)
    (target : scope.vars.lookup y = some marker) (apart : dest ≠ marker)
    {rhs : Expr} {value : Val} (literalValue : rhs.literalValue? = some value) (i j fuel : Nat) :
    let capture : LinkedUnit := (i, .decl kind x entry.readExpr, env)
    let literal : LinkedUnit := (j, .decl .const y rhs, scope)
    runUnits fuel [capture, literal] s = runUnits fuel [literal, capture] s := by
  intro capture literal
  have mark (n : Nat) (t : State w) :
      unitStep (n+2) literal t = .ok .normal {t.assign marker value with region := 0} := by
    simp only [literal, unitStep, LinkedUnit.id, LinkedUnit.env, runUnit, CoreJS.inRegion,
      execStmt, evalExpr_literalValue literalValue, pure_bind, initVar, target]
    rfl
  let v := entry.property.value.val
  have save (n : Nat) (t : State w) (cell : t.cellAt dest = s.cellAt dest) :
      unitStep (n+4) capture t = .ok .normal {t.assign dest v with region := 0} := by
    cases access with
    | var live =>
      have active : ({t with region := i+1} : State w).cellAt dest = _ := cell.trans live
      simp only [capture, unitStep, LinkedUnit.id, LinkedUnit.env, runUnit, CoreJS.inRegion,
        execStmt, StableIntrinsic.evalRead_ok promised direct, pure_bind, writeVar, bound,
        M.bind_apply, getState, modifyState, active]
      rfl
    | lexical lex _ =>
      cases kind with
      | var => contradiction
      | let_ | «const» =>
        simp only [capture, unitStep, LinkedUnit.id, LinkedUnit.env, runUnit, CoreJS.inRegion,
          execStmt, StableIntrinsic.evalRead_ok promised direct, pure_bind, initVar, bound]
        rfl
  match fuel with
  | 0 | 1 => cases kind <;> rfl
  | 2 | 3 =>
    rw [runUnits_cons_apply _ literal, mark]
    cases kind <;> rfl
  | n+4 =>
    have kept : ({s.assign marker value with region := 0} : State w).cellAt dest =
        s.cellAt dest := s.cellAt_assign_other marker value dest apart
    have states :
        {({s.assign dest v with region := 0}).assign marker value with region := 0} =
          {({s.assign marker value with region := 0}).assign dest v with region := 0} := by
      simpa only [State.assign] using congrArg (fun t : State w => {t with region := 0})
        (s.assign_comm dest marker v value apart)
    simp only [runUnits_cons_apply, save n s rfl, mark (n+2), save n _ kept, states]

theorem firstRuns {ps : List HostPromise} {ready : State World.probe} {a b : LinkedUnit}
    (first : MachineCapture.First ps ready a b) :
    ExactProjectedSwap.RunsFor (HostPromise.Worlds ps) ready [a,b] [b,a] := by
  cases first with
  | @read i j env scope x y kind e rhs value dest capture literal marker apart =>
    intro w hw d n
    obtain ⟨entry, mem, same, direct⟩ := capture.descriptor
    rw [same]
    have access : MachineIntrinsicBudget.Access (linkState w d ready) capture.dest kind := by
      cases capture.access with
      | var live => exact .var live
      | lexical lex present => exact .lexical lex present
    exact captureSwap (HostPromise.intrinsics_worlds hw entry mem) direct capture.bound
      access marker apart literal _ _ n

private def captureFirst? (ps : List HostPromise) (ready : State World.probe) :
    (a b : LinkedUnit) → Option (PLift (ExactProjectedSwap.RunsFor (HostPromise.Worlds ps) ready [a,b] [b,a]))
  | (i, .decl .var x e, env), (_, .decl .const y (.num _), scope) => do
    let capture ← MachineIntrinsicBudget.capture? ps ready i env x e
    let some marker := (scope.vars.lookup y).attach | none
    let .isTrue apart := (inferInstance : Decidable (capture.dest ≠ marker.val)) | none
    return ⟨firstRuns (.read capture rfl marker.property apart)⟩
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
    Except ExactProjectedSwap.ExchangeRefusal (Replay ps ready a b) := do
  let rule : ExactProjectedSwap.RuleFor (HostPromise.Worlds ps) := fun state pre x y =>
    ExactProjectedSwap.liftRule _ LexicalExchange.check? state pre x y <|>
      capture? ps state pre x y <|> RegExpFactory.check? ps state pre x y
  match ExactProjectedSwap.checkScheduleFor rule ready a b plan with
  | .ok (_, ⟨runs⟩) => return .raw runs
  | .error reason =>
    unless !ps.isEmpty && a.any (fun u => match u.stmt with
        | .decl _ _ (.new (.prim (.globalRef "RegExp") []) [.str _])
        | .decl _ _ (.get (.prim (.globalRef _) []) (.str _)) => true
        | _ => false) do throw reason
    let .ok (_, ⟨runs⟩) := ExactProjectedSwap.checkScheduleFor rule ready
        (projected ps a) (projected ps b) plan |
      throw reason
    return .projected ⟨_, _, projectedRows ps a, projectedRows ps b, runs⟩

end EsmSplit.Approaches.Operations.StableRead

end
