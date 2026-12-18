module

public import EsmSplit.CoreJS.AliasLocal
public import EsmSplit.CoreJS.AliasPair
public import EsmSplit.CoreJS.AppendExchange
public import EsmSplit.CoreJS.CaughtAllocation
public import EsmSplit.CoreJS.CellFootprint
public import EsmSplit.CoreJS.ConstantCallSwap
public import EsmSplit.CoreJS.EvaluatorFrame
public import EsmSplit.CoreJS.ExchangeScript
public import EsmSplit.CoreJS.ExchangeTrace
public import EsmSplit.CoreJS.IndepSwap
public import EsmSplit.CoreJS.LinkedPivotReads
public import EsmSplit.CoreJS.LinkedPivotCheck
public import EsmSplit.CoreJS.LinkedPivotInit
public import EsmSplit.CoreJS.LinkedScheduleDifference
public import EsmSplit.CoreJS.LiteralArray
public import EsmSplit.CoreJS.PrefixProjection
public import EsmSplit.CoreJS.ReadyCompletion

public section

/-! Exact adjacent exchanges of primitive and function initializers. Prefix
projection can prove that a linked read has the same bounded behavior as a
closed expression. No projection or swap evaluates a retained operation. -/

namespace CoreJS.ExactProjectedSwap

open LinkedBehavior

abbrev EqualRuns (ready : State World.probe) (a b : List LinkedUnit) :=
  ∀ w display n, runUnits n a (linkState w display ready) = runUnits n b (linkState w display ready)

private structure Closed (expr : Expr) where
  value : Val
  result : ∀ (w : World) fuel env,
    (evalExpr (W := w) fuel env expr = outOfFuel) ∨
      evalExpr (W := w) fuel env expr = pure value

private def checkClosed : (expr : Expr) → Option (Closed expr)
  | .undef => some ⟨.undef, fun _ n _ => by cases n; exact .inl rfl; exact .inr rfl⟩
  | .null => some ⟨.null, fun _ n _ => by cases n; exact .inl rfl; exact .inr rfl⟩
  | .host h => some ⟨.host h, fun _ n _ => by cases n; exact .inl rfl; exact .inr rfl⟩
  | .bool b => some ⟨.bool b, fun _ n _ => by cases n; exact .inl rfl; exact .inr rfl⟩
  | .num n => some ⟨.num n, fun _ f _ => by cases f; exact .inl rfl; exact .inr rfl⟩
  | .str s => some ⟨.str s, fun _ n _ => by cases n; exact .inl rfl; exact .inr rfl⟩
  | .binary op x y => do
    guard op.numberArithmetic
    let a ← checkClosed x
    let b ← checkClosed y
    match convert : objectAddition op a.value b.value, opResult : binop op a.value b.value with
    | false, .ok (.num v) =>
      return ⟨.num v, by
        intro w fuel env
        cases fuel with
        | zero => exact .inl rfl
        | succ fuel =>
          rw [evalExpr]
          rcases a.result w fuel env with exhausted | value
          · rw [exhausted]; exact .inl rfl
          rw [value, pure_bind]
          rcases b.result w fuel env with exhausted | value
          · rw [exhausted]; exact .inl rfl
          rw [value, pure_bind, applyBinary, convert, ite_eq_right (by decide), binop_numericResult opResult w.hostObject]
          exact .inr rfl⟩
    | _, _ => none
  -- A projected own read `.seq .undef literal`.
  | .seq x y => do
    let a ← checkClosed x
    let b ← checkClosed y
    return ⟨b.value, by
      intro w fuel env
      cases fuel with
      | zero => exact .inl rfl
      | succ fuel =>
        rw [evalExpr]
        rcases a.result w fuel env with exhausted | value
        · rw [exhausted]; exact .inl rfl
        rw [value, pure_bind]
        exact b.result w fuel env⟩
  | _ => none

private theorem runDeclValue {w : World} {env : Env} {kind : DeclKind} {name : Name}
    {expr : Expr} {cell : Addr} {v : Val} {n : Nat}
    (linked : env.vars.lookup name = some cell)
    (value : evalExpr (W := w) n env expr = pure v) (id : Nat) (s : State w)
    (writable : kind = .var → Writable s cell) :
    runUnit (n+1) env id (.decl kind name expr) s =
      .ok .normal { s.assign cell v with region := 0 } := by
  cases kind with
  | let_
  | «const» =>
    simp only [runUnit, inRegion, execStmt, value, pure_bind, initVar, linked]
    rfl
  | var =>
    obtain ⟨old, found⟩ := writable rfl
    have active : ({ s with region := id + 1 } : State w).cellAt cell =
        some { value := some old, mutable := true } := found
    simp only [runUnit, inRegion_result, execStmt, value, pure_bind, writeVar, linked,
      M.bind_apply, getState, active]
    rfl

private theorem runDecl {w : World} {expr : Expr} (closed : Closed expr)
    {env : Env} {kind : DeclKind} {name : Name} {cell : Addr}
    (linked : env.vars.lookup name = some cell) (fuel id : Nat) :
    ((runUnit (W := w) fuel env id (.decl kind name expr)) = outOfFuel) ∨
      ∀ s : State w, (kind = .var → Writable s cell) →
        runUnit fuel env id (.decl kind name expr) s =
          .ok .normal { s.assign cell closed.value with region := 0 } := by
  cases fuel with
  | zero => exact .inl rfl
  | succ fuel =>
    rcases closed.result w fuel env with exhausted | value
    · left
      funext s
      cases kind <;> simp only [runUnit, inRegion, execStmt, exhausted, M.bind_apply] <;> rfl
    · right
      intro s writable
      exact runDeclValue linked value id s writable

private theorem arrayModifyAt_eq_self {α : Type} {xs : Array α} {i : Nat} {f : α → α} {x : α}
    (found : xs[i]? = some x) (same : f x = x) : xs.modify i f = xs := by
  apply Array.ext_getElem?
  intro j
  by_cases h : i = j
  · subst j
    simp [Array.getElem?_modify, found, same]
  · simp [Array.getElem?_modify, h]

theorem assign_same {w : World} {s : State w} {a : Addr} {old : Binding} {value : Val}
    (found : s.cellAt a = some old) (same : { old with value := some value } = old) :
    s.assign a value = s := by
  obtain ⟨row, rowFound, cellFound⟩ := Option.bind_eq_some_iff.mp found
  let updateBinding : Binding → Binding := fun b => { b with value := some value }
  have rowSame : row.modify a.index updateBinding = row :=
    arrayModifyAt_eq_self cellFound (f := updateBinding) same
  have cellsSame := arrayModifyAt_eq_self rowFound
    (f := fun cells => cells.modify a.index updateBinding) rowSame
  dsimp [updateBinding] at cellsSame
  cases s
  simp only [State.assign, cellsSame]

/-- An initialized mutable `var` declaration whose initializer is `undefined`
is a state identity. This lets the schedule checker move this precise
initializer across a framed call, including calls that throw. -/
private theorem runVarUndefined {w : World} {id : Nat} {name : Name} {env : Env}
    {cell : Addr} {s : State w} (linked : env.vars.lookup name = some cell)
    (initialized : s.cellAt cell = some ⟨some .undef, true⟩) (root : s.region = 0)
    (fuel : Nat) :
    runUnit fuel env id (.decl .var name .undef) s =
      if fuel < 2 then .fuel else .ok .normal s := by
  cases fuel with
  | zero => rfl
  | succ fuel =>
    cases fuel with
    | zero => rfl
    | succ fuel =>
      have active : ({ s with region := id + 1 } : State w).cellAt cell =
          some ⟨some .undef, true⟩ := by simpa [State.cellAt] using initialized
      have unchanged :
          ({ s with region := id + 1 } : State w).assign cell .undef =
            { s with region := id + 1 } :=
        assign_same active (by rfl)
      have value : evalExpr (W := w) (fuel + 1) env .undef = (pure .undef : M w Val) :=
        by cases fuel <;> rfl
      simp only [runUnit, inRegion_result, execStmt, value, pure_bind, writeVar, linked,
        M.bind_apply, getState, active, setCell]
      change Res.ok (W := w) Flow.normal
        ({ ({ s with region := id + 1 } : State w).assign cell .undef with region := 0 }) =
        Res.ok (W := w) Flow.normal s
      rw [unchanged]
      have rootState : ({ s with region := 0 } : State w) = s := by
        cases s
        simp_all
      exact congrArg (Res.ok Flow.normal) rootState

private theorem runCallInitializerSmallFuel {w : World} {fuel : Nat} {env : Env}
    {id : Nat} {kind : DeclKind} {name : Name} {callee : Expr} {args : List Expr}
    (small : fuel < 2) (s : State w) :
    runUnit fuel env id (.decl kind name (.call callee args)) s = .fuel := by
  cases fuel with
  | zero => rfl
  | succ fuel =>
    cases fuel with
    | zero => cases kind <;>
        simp [runUnit, inRegion, execStmt, evalExpr, M.bind_apply, modifyState, outOfFuel]
    | succ fuel => omega

private theorem swapFuelUnits {w : World} {fuel : Nat} {pivot call : LinkedUnit}
    {tail : List LinkedUnit} {s : State w}
    (pivotFuel : unitStep fuel pivot s = .fuel) (callFuel : unitStep fuel call s = .fuel) :
    runUnits fuel (pivot :: call :: tail) s = runUnits fuel (call :: pivot :: tail) s := by
  simp only [runUnits_cons_apply, pivotFuel, callFuel]

private theorem runUnits_rootRegion {w : World} {fuel : Nat} {units : List LinkedUnit}
    {s t : State w} (root : s.region = 0) (run : runUnits fuel units s = .ok () t) :
    t.region = 0 := by
  induction units generalizing s with
  | nil => cases run; exact root
  | cons unit units ih =>
    obtain ⟨id, stmt, env⟩ := unit
    obtain ⟨_, middle, step, rest⟩ := bind_ok run
    have middleRoot : middle.region = 0 := by
      simpa using congrArg State.region (runUnit_region_zero step)
    exact ih middleRoot rest

private theorem isolatedUnits_keepCell {w : World} {q : Nat} (nonzero : q ≠ 0)
    {fuel : Nat} {units : List LinkedUnit} {s t : State w} {cell : Addr} {binding : Binding}
    (safe : ∀ u ∈ units, IsolatedUnit q u) (access : Access [] (Outside q) s)
    (cellRegion : cell.region = q) (initialized : s.cellAt cell = some binding)
    (run : runUnits fuel units s = .ok () t) :
    Access [] (Outside q) t ∧ t.cellAt cell = some binding := by
  induction units generalizing s with
  | nil =>
    cases run
    exact ⟨access, initialized⟩
  | cons unit units ih =>
    obtain ⟨id, stmt, env⟩ := unit
    obtain ⟨_, middle, step, rest⟩ := bind_ok run
    have kept := isolated_rows nonzero (safe (id, stmt, env) List.mem_cons_self) access step
    have cellSame : middle.cellAt cell = s.cellAt cell := by
      simp only [State.cellAt, cellRegion, kept.2.2]
    exact ih (fun u hu => safe u (List.mem_cons_of_mem _ hu)) kept.1
      (cellSame.trans initialized) rest

private theorem isolatedUnit_keepCell {w : World} {q : Nat} (nonzero : q ≠ 0)
    {fuel : Nat} {unit : LinkedUnit} {s t : State w} {cell : Addr} {binding : Binding}
    (safe : IsolatedUnit q unit) (access : Access [] (Outside q) s)
    (cellRegion : cell.region = q) (initialized : s.cellAt cell = some binding)
    {flow : Flow} (run : runUnit fuel unit.env unit.id unit.stmt s = .ok flow t) :
    t.cellAt cell = some binding := by
  have kept := isolated_rows nonzero safe access run
  have cellSame : t.cellAt cell = s.cellAt cell := by
    simp only [State.cellAt, cellRegion, kept.2.2]
  exact cellSame.trans initialized

/-- Equal runs for a specific local exchange: a linked `var x = undefined`
binding that still contains its link-time `undefined` moves across one direct
call initializer. The checked frame excludes `x` from the call and every
earlier unit, including objects that can reenter through callbacks. Thus the
call may have arbitrary host effects or throw; on success its actual suffix is
unchanged. Non-idempotent initializers are deliberately outside this rule. -/
theorem swapVarUndefinedAcrossCall {ready : State World.probe} {pre : List LinkedUnit}
    {id : Nat} {name : Name} {env : Env} {cell : Addr}
    {callId : Nat} {callKind : DeclKind} {callName : Name} {callEnv : Env}
    {callee : Expr} {args : List Expr}
    (linked : env.vars.lookup name = some cell) (cellRegion : cell.region = id + 1)
    (initialized : ready.cellAt cell = some ⟨some .undef, true⟩)
    (root : ready.region = 0) (access : Access [] (Outside (id + 1)) ready)
    (safe : ∀ u ∈ pre ++ [(callId, .decl callKind callName (.call callee args), callEnv)],
      IsolatedUnit (id + 1) u) :
    EqualRuns ready
      (pre ++ [(id, .decl .var name .undef, env), (callId, .decl callKind callName (.call callee args), callEnv)])
      (pre ++ [(callId, .decl callKind callName (.call callee args), callEnv),
        (id, .decl .var name .undef, env)]) := by
  intro w display fuel
  let start := linkState w display ready
  have startAccess : Access [] (Outside (id + 1)) start :=
    CoreJS.LinkedBehavior.Access.linkState access
  have startCell : start.cellAt cell = some ⟨some .undef, true⟩ := by
    simpa [start, linkState, State.cellAt] using initialized
  have startRoot : start.region = 0 := by simpa [start, linkState] using root
  have prefixSafe : ∀ u ∈ pre, IsolatedUnit (id + 1) u := by
    intro u member
    exact safe u (List.mem_append_left _ member)
  have safeCall : IsolatedUnit (id + 1)
      (callId, .decl callKind callName (.call callee args), callEnv) :=
    safe _ (by simp)
  simp only [runUnits_append, M.bind_apply]
  cases prefixRun : runUnits fuel pre start with
  | throw | unknown | fuel | violated => rfl
  | ok _ state =>
    have prefixState : Access [] (Outside (id + 1)) state ∧
        state.cellAt cell = some ⟨some .undef, true⟩ :=
      isolatedUnits_keepCell (by omega) prefixSafe startAccess cellRegion startCell prefixRun
    have stateRoot := runUnits_rootRegion startRoot prefixRun
    cases fuel with
    | zero =>
      have pivotFuel :
          unitStep 0 (id, .decl .var name .undef, env) state = .fuel := by
        change runUnit 0 env id (.decl .var name .undef) state = .fuel
        rw [runVarUndefined linked prefixState.2 stateRoot]
        rfl
      have callFuel : unitStep 0
          (callId, .decl callKind callName (.call callee args), callEnv) state = .fuel := by
        change runUnit 0 callEnv callId (.decl callKind callName (.call callee args)) state = .fuel
        exact runCallInitializerSmallFuel (by omega) state
      exact swapFuelUnits pivotFuel callFuel
    | succ fuel =>
      cases fuel with
      | zero =>
        have pivotFuel :
            unitStep 1 (id, .decl .var name .undef, env) state = .fuel := by
          change runUnit 1 env id (.decl .var name .undef) state = .fuel
          rw [runVarUndefined linked prefixState.2 stateRoot]
          rfl
        have callFuel : unitStep 1
            (callId, .decl callKind callName (.call callee args), callEnv) state = .fuel := by
          change runUnit 1 callEnv callId (.decl callKind callName (.call callee args)) state = .fuel
          exact runCallInitializerSmallFuel (by omega) state
        exact swapFuelUnits pivotFuel callFuel
      | succ fuel =>
        have pivotRun :
            runUnit (fuel + 2) env id (.decl .var name .undef) state = .ok .normal state := by
          rw [runVarUndefined linked prefixState.2 stateRoot]
          split
          · omega
          · rfl
        cases callRun : runUnit (fuel + 2) callEnv callId
            (.decl callKind callName (.call callee args)) state with
        | ok flow after =>
          have cellAfter := isolatedUnit_keepCell (by omega) safeCall prefixState.1 cellRegion
            prefixState.2 callRun
          have afterRoot : after.region = 0 := by
            simpa using congrArg State.region (runUnit_region_zero callRun)
          have pivotAfter :
              runUnit (fuel + 2) env id (.decl .var name .undef) after = .ok .normal after := by
            rw [runVarUndefined linked cellAfter afterRoot]
            split
            · omega
            · rfl
          simp [runUnits_cons_apply, unitStep, pivotRun, callRun, pivotAfter]
        | throw value after => simp [runUnits_cons_apply, unitStep, pivotRun, callRun]
        | unknown why after => simp [runUnits_cons_apply, unitStep, pivotRun, callRun]
        | fuel => simp [runUnits_cons_apply, unitStep, pivotRun, callRun]
        | violated promise => simp [runUnits_cons_apply, unitStep, pivotRun, callRun]

/-- A direct call initializer has no extra structural promise here: its
effects and abrupt completion remain arbitrary. -/
@[expose] def IsDirectCallInitializer (unit : LinkedUnit) : Prop :=
  ∃ callId callKind callName callEnv callee args,
    unit = (callId, .decl callKind callName (.call callee args), callEnv)

private theorem equalRuns_appendSuffix {ready : State World.probe} {before after suffix : List LinkedUnit}
    (runs : EqualRuns ready before after) :
    EqualRuns ready (before ++ suffix) (after ++ suffix) := by
  intro w display fuel
  simp only [runUnits_append, M.bind_apply]
  rw [runs w display fuel]

/-- Move one linked `var x = undefined` initializer across a consecutive list
of independent direct-call initializers. The ordinary prefix is included in
the frame check, and the arbitrary suffix runs only after the same successful
state. A call may throw or exhaust its bound; both schedules retain that early
completion. The theorem quantifies over every fuel bound, including bounds too
small to execute either initializer. -/
theorem swapVarUndefinedAcrossCalls {ready : State World.probe} {pre calls suffix : List LinkedUnit}
    {id : Nat} {name : Name} {env : Env} {cell : Addr}
    (linked : env.vars.lookup name = some cell) (cellRegion : cell.region = id + 1)
    (initialized : ready.cellAt cell = some ⟨some .undef, true⟩)
    (root : ready.region = 0) (access : Access [] (Outside (id + 1)) ready)
    (direct : ∀ call ∈ calls, IsDirectCallInitializer call)
    (safe : ∀ unit ∈ pre ++ calls, IsolatedUnit (id + 1) unit) :
    EqualRuns ready
      (pre ++ [(id, .decl .var name .undef, env)] ++ calls ++ suffix)
      (pre ++ calls ++ [(id, .decl .var name .undef, env)] ++ suffix) := by
  induction calls generalizing pre with
  | nil =>
    intro w display fuel
    simp [List.append_assoc]
  | cons call calls ih =>
    rcases direct call (List.mem_cons_self ..) with
      ⟨callId, callKind, callName, callEnv, callee, args, rfl⟩
    let callUnit : LinkedUnit :=
      (callId, .decl callKind callName (.call callee args), callEnv)
    have safePair : ∀ unit ∈ pre ++ [callUnit], IsolatedUnit (id + 1) unit := by
      intro unit member
      rcases List.mem_append.mp member with before | current
      · exact safe unit (List.mem_append_left _ before)
      · simp only [List.mem_singleton] at current
        subst unit
        exact safe callUnit (List.mem_append_right _ (List.mem_cons_self ..))
    have directRest : ∀ unit ∈ calls, IsDirectCallInitializer unit := by
      intro unit member
      exact direct unit (List.mem_cons_of_mem callUnit member)
    have safeRest : ∀ unit ∈ (pre ++ [callUnit]) ++ calls, IsolatedUnit (id + 1) unit := by
      intro unit member
      rcases List.mem_append.mp member with before | after
      · exact safePair unit before
      · exact safe unit (List.mem_append_right pre (List.mem_cons_of_mem callUnit after))
    have first := swapVarUndefinedAcrossCall linked cellRegion initialized root access safePair
    have firstWithTail := equalRuns_appendSuffix (suffix := calls ++ suffix) first
    have rest := ih directRest safeRest
    intro w display fuel
    let pivot : LinkedUnit := (id, .decl .var name .undef, env)
    have firstStep :
        runUnits fuel (pre ++ [pivot, callUnit] ++ calls ++ suffix) (linkState w display ready) =
          runUnits fuel (pre ++ [callUnit, pivot] ++ calls ++ suffix) (linkState w display ready) := by
      simpa [List.append_assoc, pivot, callUnit] using firstWithTail w display fuel
    have restStep :
        runUnits fuel (pre ++ [callUnit, pivot] ++ calls ++ suffix) (linkState w display ready) =
          runUnits fuel (pre ++ [callUnit] ++ calls ++ [pivot] ++ suffix) (linkState w display ready) := by
      simpa [List.append_assoc, pivot, callUnit] using rest w display fuel
    simpa [List.append_assoc, pivot, callUnit] using firstStep.trans restStep

/-- A live, initialized pivot and the checked isolation frame for the
actual prefix and calls. No execution equality is needed to select it. -/
inductive VarCallFrame (ready : State World.probe) (pre calls : List LinkedUnit) :
    LinkedUnit → Prop where
  | checked {id : Nat} {name : Name} {env : Env} {cell : Addr}
      (linked : env.vars.lookup name = some cell) (region : cell.region = id + 1)
      (initialized : ready.cellAt cell = some ⟨some .undef, true⟩)
      (root : ready.region = 0) (access : Access [] (Outside (id + 1)) ready)
      (direct : ∀ call ∈ calls, IsDirectCallInitializer call)
      (safe : ∀ unit ∈ pre ++ calls, IsolatedUnit (id + 1) unit) :
      VarCallFrame ready pre calls (id, .decl .var name .undef, env)

theorem VarCallFrame.runs {ready pre calls pivot} (frame : VarCallFrame ready pre calls pivot)
    (suffix : List LinkedUnit) :
    EqualRuns ready (pre ++ [pivot] ++ calls ++ suffix) (pre ++ calls ++ [pivot] ++ suffix) := by
  cases frame with
  | checked linked region initialized root access direct safe =>
    exact swapVarUndefinedAcrossCalls linked region initialized root access direct safe

/-- Count only adjacent direct calls crossed by this pivot. An insertion
script can continue in the same direction across unrelated initializers.
Stop at that boundary before preparing or checking the isolation frame. -/
def callRun (forward : Bool) (expected : Nat) (indices : ExchangeScript.Plan) : List LinkedUnit → Nat
  | (_, .decl _ _ (.call ..), _) :: calls =>
    match indices.uncons with
    | some (index, rest) =>
      if index != expected then 0
      else 1 + callRun forward (if forward then expected + 1 else expected - 1) rest calls
    | none => 0
  | _ => 0

/-- Keep the direction, source cut and exact unconsumed script with the
checked frame. A single-call fallback cannot be a grouped step. -/
inductive VarCallScan (ready : State World.probe) (units : List LinkedUnit) :
    ExchangeScript.Plan → List LinkedUnit → ExchangeScript.Plan → Prop where
  | forward {indices : ExchangeScript.Plan} {first rest pre pivot calls suffix count afterPivot}
      (head : indices.uncons = some (first, rest))
      (start : pre = units.take first) (cut : units.drop first = pivot :: afterPivot)
      (scan : count = callRun true first indices afterPivot)
      (enough : 2 ≤ count) (width : List.length calls = count)
      (source : units = pre ++ [pivot] ++ calls ++ suffix)
      (frame : VarCallFrame ready pre calls pivot) :
      VarCallScan ready units indices (pre ++ calls ++ [pivot] ++ suffix)
        (indices.drop count)
  | backward {indices : ExchangeScript.Plan} {first rest pre pivot calls suffix count}
      (head : indices.uncons = some (first, rest))
      (scan : count = callRun false first indices (units.take (first + 1)).reverse)
      (start : pre = units.take (first + 1 - count))
      (endpoint : first + 1 - count + count = first + 1)
      (enough : 2 ≤ count) (width : List.length calls = count)
      (source : units = pre ++ calls ++ [pivot] ++ suffix)
      (frame : VarCallFrame ready pre calls pivot) :
      VarCallScan ready units indices (pre ++ [pivot] ++ calls ++ suffix)
        (indices.drop count)

def VarCallBatch (ready : State World.probe) (units out : List LinkedUnit) : Prop :=
  ∃ indices remaining, VarCallScan ready units indices out remaining

theorem VarCallBatch.runs {ready units out} (batch : VarCallBatch ready units out) :
    EqualRuns ready units out := by
  obtain ⟨_, _, scan⟩ := batch
  cases scan with
  | forward _ _ _ _ _ _ source frame =>
    rw [source]
    exact frame.runs _
  | backward _ _ _ _ _ _ source frame =>
    rw [source]
    exact fun w d n => (frame.runs _ w d n).symm

private structure GroupedVarCallExchange (ready : State World.probe)
    (units : List LinkedUnit) (indices : ExchangeScript.Plan) where
  remaining : ExchangeScript.Plan
  out : List LinkedUnit
  shorter : remaining.length < indices.length
  checked : VarCallScan ready units indices out remaining

private def directCallInitializer? (unit : LinkedUnit) :
    Option (PLift (IsDirectCallInitializer unit)) :=
  match unit with
  | (callId, .decl callKind callName (.call callee args), callEnv) =>
    some ⟨⟨callId, callKind, callName, callEnv, callee, args, rfl⟩⟩
  | _ => none

private def directCallInitializers? : (calls : List LinkedUnit) →
    Option (PLift (∀ call ∈ calls, IsDirectCallInitializer call))
  | [] => some ⟨by simp⟩
  | call :: calls => do
    let ⟨callProof⟩ ← directCallInitializer? call
    let ⟨restProof⟩ ← directCallInitializers? calls
    return ⟨by
      intro unit member
      simp only [List.mem_cons] at member
      rcases member with same | member
      · cases same
        exact callProof
      · exact restProof unit member⟩

/-- Apply the list theorem only to a contiguous direct-call run whose full
prefix and calls stay outside the moving binding's frame. -/
private def checkVarUndefinedCallGroup (ready : State World.probe)
    (pre calls : List LinkedUnit) (pivot : LinkedUnit) :
    Option (PLift (VarCallFrame ready pre calls pivot)) := do
  match pivotEq : pivot with
  | (id, .decl .var name .undef, env) =>
    if root : ready.region = 0 then
      match linked : env.vars.lookup name with
      | none => none
      | some cell => do
        if cellRegion : cell.region = id + 1 then
          if initialized : ready.cellAt cell = some ⟨some .undef, true⟩ then
            let prepared := PreparedUnit.ofUnits (pre ++ calls)
            let some ⟨isolation⟩ := checkIsolated? ready (id + 1) prepared | none
            let ⟨_, access, isolated⟩ := isolation
            have preparedUnits : prepared.map PreparedUnit.unit = pre ++ calls :=
              PreparedUnit.ofUnits_units (pre ++ calls)
            have safe : ∀ unit ∈ pre ++ calls, IsolatedUnit (id + 1) unit := by
              intro unit member
              have preparedMember : unit ∈ prepared.map PreparedUnit.unit := by
                rw [preparedUnits]
                exact member
              exact isolated unit preparedMember
            let some ⟨directCalls⟩ := directCallInitializers? calls | none
            return ⟨by rw [pivotEq]; exact .checked linked cellRegion initialized root access directCalls safe⟩
          else none
        else none
    else none
  | _ => none

/-- A single call uses the same checked frame as a batch. Record which
side holds the pivot so the audit can orient the exchange. -/
inductive VarCallPair (ready : State World.probe) (pre : List LinkedUnit) (a b : LinkedUnit) : Prop where
  | forward (frame : VarCallFrame ready pre [b] a)
  | backward (frame : VarCallFrame ready pre [a] b)

theorem VarCallPair.runs {ready pre a b} (pair : VarCallPair ready pre a b) :
    EqualRuns ready (pre ++ [a,b]) (pre ++ [b,a]) := by
  cases pair with
  | forward frame => simpa [List.append_assoc] using frame.runs []
  | backward frame =>
    have reverse : EqualRuns ready (pre ++ [b,a]) (pre ++ [a,b]) := by
      simpa [List.append_assoc] using frame.runs []
    exact fun w d n => (reverse w d n).symm

/-- Reject unrelated pairs before preparing the prefix for the isolation check. -/
private def varUndefinedCallSwap? (ready : State World.probe) (pre : List LinkedUnit)
    (a b : LinkedUnit) :
    Option (PLift (VarCallFrame ready pre [b] a)) := do
  let .decl .var _ .undef := a.stmt | none
  let .decl _ _ (.call ..) := b.stmt | none
  checkVarUndefinedCallGroup ready pre [b] a

private def groupedVarCallForward? (ready : State World.probe) (units : List LinkedUnit)
    (indices : ExchangeScript.Plan) {first : Nat} {rest : ExchangeScript.Plan}
    (head : indices.uncons = some (first, rest)) : Option (GroupedVarCallExchange ready units indices) := do
  match dropEq : units.drop first with
  | pivot :: afterPivot => do
    let (_, .decl .var _ .undef, _) := pivot | none
    let count := callRun true first indices afterPivot
    if countEnough : 2 ≤ count then
      let pre := units.take first
      let calls := afterPivot.take count
      if callsLength : calls.length = count then
        let suffix := afterPivot.drop count
        let some ⟨frame⟩ := checkVarUndefinedCallGroup ready pre calls pivot | none
        have sourceSplit : units = pre ++ [pivot] ++ calls ++ suffix := by
          have callsSplit := (List.take_append_drop count afterPivot).symm
          calc
          units = pre ++ units.drop first := by simp [pre]
            _ = pre ++ pivot :: afterPivot := by rw [dropEq]
            _ = pre ++ pivot :: (calls ++ suffix) := by rw [callsSplit]
            _ = pre ++ [pivot] ++ calls ++ suffix := by simp [List.append_assoc]
        have shorter : (indices.drop count).length < indices.length := by
          rw [ExchangeScript.Plan.length_drop]
          have := ExchangeScript.Plan.uncons_length head
          omega
        return {
          remaining := indices.drop count
          out := pre ++ calls ++ [pivot] ++ suffix
          shorter
          checked := .forward head rfl dropEq rfl countEnough callsLength sourceSplit frame
        }
      else none
    else none
  | [] => none

private def groupedVarCallBackward? (ready : State World.probe) (units : List LinkedUnit)
    (indices : ExchangeScript.Plan) {first : Nat} {rest : ExchangeScript.Plan}
    (head : indices.uncons = some (first, rest)) : Option (GroupedVarCallExchange ready units indices) := do
  let (_, .decl _ _ (.call ..), _) :: (_, .decl .var _ .undef, _) :: _ := units.drop first | none
  let count := callRun false first indices (units.take (first + 1)).reverse
  if countEnough : 2 ≤ count then
    let start := first + 1 - count
    if endpoint : start + count = first + 1 then
      let pre := units.take start
      let segment := units.drop start
      let calls := segment.take count
      let tail := segment.drop count
      if callsLength : calls.length = count then
        match tailEq : tail with
        | pivot :: suffix => do
          let some ⟨frame⟩ := checkVarUndefinedCallGroup ready pre calls pivot | none
          have segmentSplit : segment = calls ++ pivot :: suffix := by
            calc
              segment = segment.take count ++ segment.drop count :=
                (List.take_append_drop count segment).symm
              _ = calls ++ pivot :: suffix := by
                have tailValue : segment.drop count = pivot :: suffix := by simpa [tail] using tailEq
                exact congrArg (fun rest => segment.take count ++ rest) tailValue
          have sourceSplit : units = pre ++ calls ++ [pivot] ++ suffix := by
            calc
              units = pre ++ units.drop start := by simp [pre]
              _ = pre ++ segment := by simp [segment]
              _ = pre ++ calls ++ pivot :: suffix := by rw [segmentSplit]; simp [List.append_assoc]
              _ = pre ++ calls ++ [pivot] ++ suffix := by simp [List.append_assoc]
          have shorter : (indices.drop count).length < indices.length := by
            rw [ExchangeScript.Plan.length_drop]
            have := ExchangeScript.Plan.uncons_length head
            omega
          return {
            remaining := indices.drop count
            out := pre ++ [pivot] ++ calls ++ suffix
            shorter
            checked := .backward head rfl rfl endpoint countEnough callsLength sourceSplit frame
          }
        | [] => none
      else none
    else none
  else none

private def groupedVarCallExchange? (ready : State World.probe) (units : List LinkedUnit)
    (indices : ExchangeScript.Plan) {first : Nat} {rest : ExchangeScript.Plan}
    (head : indices.uncons = some (first, rest)) : Option (GroupedVarCallExchange ready units indices) := do
  -- Only these two source shapes can start a group. An ordinary refusal
  -- needs no lookahead into the remaining insertion runs.
  match units.drop first with
  | (_, .decl .var _ .undef, _) :: (_, .decl _ _ (.call ..), _) :: _ =>
    let (second, _) ← rest.uncons
    guard (second == first + 1)
    groupedVarCallForward? ready units indices head
  | (_, .decl _ _ (.call ..), _) :: (_, .decl .var _ .undef, _) :: _ =>
    let (second, _) ← rest.uncons
    guard (first == second + 1)
    groupedVarCallBackward? ready units indices head
  | _ => none

/-- The common prefix can end abruptly. When the swap is reached, each
initializer either exhausts its bound or writes its own distinct cell. If
either exhausts, CoreJS returns the same state-free `Res.fuel`. Otherwise
the suffix receives the same complete state in both schedules. -/
private theorem commute {w : World} {e f : Expr} {envX envY : Env} {x y : Name}
    {kindX kindY : DeclKind} {cx cy : Addr} (first : Closed e) (second : Closed f)
    (hx : envX.vars.lookup x = some cx) (hy : envY.vars.lookup y = some cy) (distinct : cx ≠ cy)
    (i j fuel : Nat) (pre tail : List LinkedUnit) {s : State w}
    (wx : kindX = .var → Writable s cx) (wy : kindY = .var → Writable s cy) :
    runUnits fuel (pre ++ (i, .decl kindX x e, envX) :: (j, .decl kindY y f, envY) :: tail) s =
      runUnits fuel (pre ++ (j, .decl kindY y f, envY) :: (i, .decl kindX x e, envX) :: tail) s := by
  simp only [runUnits_append, M.bind_apply]
  cases ranPrefix : runUnits fuel pre s with
  | throw | unknown | fuel | violated => rfl
  | ok done state =>
    cases done
    have xWritable (hv : kindX = .var) := runUnits_preservesWritable ranPrefix (wx hv)
    have yWritable (hv : kindY = .var) := runUnits_preservesWritable ranPrefix (wy hv)
    simp only [runUnits, M.bind_apply]
    rcases runDecl (w := w) (kind := kindX) first hx fuel i with stopX | runX <;>
      rcases runDecl (w := w) (kind := kindY) second hy fuel j with stopY | runY
    · rw [stopX, stopY]
    · rw [stopX, runY state yWritable]; rfl
    · rw [stopY, runX state xWritable]; rfl
    · let afterX := { state.assign cx first.value with region := 0 }
      let afterY := { state.assign cy second.value with region := 0 }
      have yAfterX (hv : kindY = .var) : Writable afterX cy :=
        State.assign_writable state cx first.value cy (yWritable hv)
      have xAfterY (hv : kindX = .var) : Writable afterY cx :=
        State.assign_writable state cy second.value cx (xWritable hv)
      have nextX := runX afterY xAfterY
      have nextY := runY afterX yAfterX
      dsimp only [afterY] at nextX
      dsimp only [afterX] at nextY
      simp only [runX state xWritable, runY state yWritable, nextX, nextY]
      have same := congrArg (fun t : State w => { t with region := 0 })
        (State.assign_comm state cx cy first.value second.value distinct)
      exact congrArg (runUnits fuel tail) same

/-- At execution time a taken assignment has the same effect as a var
initializer. The two sequences account for the depth of the conditional
and the assignment expression, including exhaustion at small bounds.
This comparison is on linked units only: it introduces no declaration. -/
private theorem runTrueWrite {w : World} (fuel id : Nat) (env : Env)
    (x : Name) (rhs : Expr) (other : Stmt) :
    runUnit (W := w) fuel env id (.ite (.bool true) (.expr (.assign (.var x) rhs)) other) =
      runUnit fuel env id (.decl .var x (.seq .undef (.seq .undef rhs))) := by
  match fuel with
  | 0 | 1 | 2 | 3 => rfl
  | n + 4 =>
    change inRegion id ((evalExpr (W := w) (n + 1) env rhs >>= fun v =>
      writeVar env x v >>= fun _ => pure v) >>= fun _ => pure Flow.normal) =
        inRegion id (evalExpr (n + 1) env rhs >>= fun v => writeVar env x v >>= fun _ => pure .normal)
    simp only [bind_assoc, pure_bind]

/-- A leading mutable lexical initializer establishes the write capability
that a linked var already has. Any successful intervening prefix preserves it. -/
private def trueWriteSwap? (ready : State World.probe) :
    (pre : List LinkedUnit) → (a b : LinkedUnit) →
      Option (PLift (EqualRuns ready (pre ++ [a, b]) (pre ++ [b, a])))
  | (p, .decl .let_ z init, envZ) :: rest,
    (i, .ite (.bool true) (.expr (.assign (.var x) rhs)) other, envX),
    (j, .decl .const y value, envY) => do
    let initial ← checkClosed init
    let write ← checkClosed (.seq .undef (.seq .undef rhs))
    let moved ← checkClosed value
    match hx : envX.vars.lookup x, hy : envY.vars.lookup y with
    | some cx, some cy =>
      if valid : cx ≠ cy ∧ envZ.vars.lookup z = some cx ∧ ready.cellAt cx = some ⟨none, true⟩ then
        return ⟨by
          intro w display n
          let start := linkState w display ready
          simp only [List.cons_append, runUnits_cons_apply, unitStep]
          rcases runDecl (w := w) (kind := .let_) initial valid.2.1 n p with stopped | done
          · rw [stopped]; rfl
          rw [done start nofun]
          let state := { start.assign cx initial.value with region := 0 }
          have live : Writable state cx := by
            refine ⟨initial.value, ?_⟩
            change (start.assign cx initial.value).cellAt cx = _
            have pending : start.cellAt cx = some ⟨none, true⟩ := valid.2.2
            rw [State.cellAt_assign_self, pending]
            rfl
          have swap := commute (kindX := .var) (kindY := .const) write moved hx hy valid.1
            i j n rest [] (s := state) (fun _ => live) nofun
          simp only [runUnits_append, runUnits, runTrueWrite] at swap ⊢
          exact swap⟩
      else none
    | _, _ => none
  | _, _, _ => none

private def checkSwap (ready : State World.probe) (before after : List LinkedUnit) :
    Option (PLift (∀ w display n, runUnits n before (linkState w display ready) =
      runUnits n after (linkState w display ready))) := do
  let index ← (before.zip after).findIdx? fun (u, v) => u.id != v.id
  match ExchangeScript.position? before index with
  | some ⟨pre, (i, .decl kindX x e, envX), (j, .decl kindY y f, envY), tail, split⟩ =>
    let a ← checkClosed e
    let b ← checkClosed f
    match hx : envX.vars.lookup x, hy : envY.vars.lookup y with
    | some cx, some cy =>
      if distinct : cx ≠ cy then
        let ⟨writableX⟩ ← declWritable? kindX ready cx
        let ⟨writableY⟩ ← declWritable? kindY ready cy
        let ⟨same⟩ ← sameUnits?
          (pre ++ (j, .decl kindY y f, envY) :: (i, .decl kindX x e, envX) :: tail) after
        return ⟨by
          intro w display fuel
          have wx : kindX = .var → Writable (linkState w display ready) cx := writableX
          have wy : kindY = .var → Writable (linkState w display ready) cy := writableY
          rw [split, commute a b hx hy distinct i j fuel pre tail wx wy, runUnits_same fuel same]⟩
      else none
    | _, _ => none
  | _ => none

/-- Check the actual linked schedules after proof-only projection, then
transport equality back to the original units, including the opaque suffix. -/
def check (pivots : Std.HashSet Nat) (ready : State World.probe) (before after : List LinkedUnit) :
    Option (PLift (∀ w display n, runUnits n before (linkState w display ready) =
      runUnits n after (linkState w display ready))) := do
  let ⟨left, ⟨source⟩⟩ := PrefixProjection.prepareExact pivots ready before
  let ⟨right, ⟨candidate⟩⟩ := PrefixProjection.prepareExact pivots ready after
  let ⟨swap⟩ ← checkSwap ready left right
  return ⟨fun w display n => (source w display n).trans ((swap w display n).trans (candidate w display n).symm)⟩

export ExchangeScript (exchanges scriptFor)

/-- At a given bound the unit exhausts fuel in every state, or completes after
each eligible successful linked prefix. Fuel exhaustion needs no readiness check. -/
private abbrev Uniform (ready : State World.probe) (u : LinkedUnit)
    (eligible : List LinkedUnit → Prop := fun _ => True) :=
  UniformUnit (fun w display => linkState w display ready) u eligible

private theorem sizedAfterPrefix {ready : State World.probe} {r : Nat}
    (heap : r + 1 < ready.heap.size) (cells : r + 1 < ready.cells.size) {s : State w}
    (run : runUnits n pre (linkState w display ready) = .ok () s) :
    Sized { s with region := r + 1 } := by
  obtain ⟨hh, hc⟩ := runUnits_preservesRegionCounts run
  exact ⟨by change (s.heap[r + 1]?).isSome; simp [hh, heap, linkState],
    by change (s.cells[r + 1]?).isSome; simp [hc, cells, linkState], Nat.succ_ne_zero _⟩

private theorem LiteralFieldValue.allocOnly {e} (checked : LiteralFieldValue e) : e.allocOnly = true := by
  cases checked with
  | primitive literal => cases e <;> simp_all [Expr.isLiteral, Expr.allocOnly]
  | notNumber => rfl

private theorem LiteralFieldValue.evaluate {e} (checked : LiteralFieldValue e)
    (w : World) (fuel : Nat) (env : Env) :
    ∃ v, evalExpr (W := w) fuel env e = if fuel < e.need then outOfFuel else pure v := by
  cases checked with
  | primitive literal =>
    cases e <;> simp only [Expr.isLiteral, Bool.false_eq_true] at literal
    all_goals exact ⟨_, by cases fuel <;> rfl⟩
  | notNumber n =>
    refine ⟨.bool (!(!(n == 0.0 || n.isNaN))), ?_⟩
    cases fuel with
    | zero => rfl
    | succ remaining => cases remaining <;> rfl

private theorem LiteralFields.allocOnly {props names} (checked : LiteralFields props names) :
    (Expr.obj props).allocOnly = true := by
  induction checked with
  | nil => rfl
  | @cons key value name props names decoded field _ ih =>
    simpa [Expr.allocOnly, allocOnlyProps, Expr.propertyKey, field.allocOnly] using ih

/-- The exact bound accounts for both the value of each field and its position. -/
private theorem LiteralFields.evaluate {w : World} {props names}
    (checked : LiteralFields props names) (distinct : names.Nodup)
    (env : Env) (a : Addr) (fuel : Nat) (s : State w) (sized : Sized s)
    (fresh : Fresh s a names) :
    if fuel < needProps props then evalProps fuel env a props s = .fuel
    else ∃ t, evalProps fuel env a props s = .ok () t ∧ Sized t := by
  induction checked generalizing fuel s with
  | nil =>
    cases fuel with
    | zero => rfl
    | succ n => exact ⟨s, rfl, sized⟩
  | @cons key value name props names decoded field _ ih =>
    match fuel with
    | 0 => rfl
    | 1 =>
      have insufficient : 1 < needProps (.init (.str key) value :: props) := by
        simp only [needProps, Expr.need]
        omega
      rw [ite_eq_left insufficient]
      rfl
    | n + 2 =>
      have compare : n + 2 < needProps (.init (.str key) value :: props) ↔
          n + 1 < value.need ∨ n + 1 < needProps props := by
        simp only [needProps, Expr.need]
        omega
      obtain ⟨v, valueRun⟩ := field.evaluate w (n + 1) env
      have withKey : evalProps (n + 2) env a (.init (.str key) value :: props) s =
          (evalExpr (n + 1) env value >>= fun v =>
            createData a (.str name) v >>= fun _ => evalProps (n + 1) env a props) s := by
        simp only [evalProps, M.bind_apply]
        change (toKey (.str key) >>= fun k =>
          evalExpr (n + 1) env value >>= fun v =>
            createData a k v >>= fun _ => evalProps (n + 1) env a props) s = _
        rw [M.bind_apply, toKey_literal decoded]
        rfl
      by_cases exhausted : n + 1 < value.need
      · rw [ite_eq_left (compare.mpr (.inl exhausted)), withKey, valueRun, ite_eq_left exhausted]
        rfl
      · obtain ⟨t, wrote, sizedT, _, _, freshT⟩ :=
          createData_fresh (v := v) fresh (List.nodup_cons.mp distinct).1 sized
        have step : evalProps (n + 2) env a (.init (.str key) value :: props) s =
            evalProps (n + 1) env a props t := by
          rw [withKey, valueRun, ite_eq_right exhausted, pure_bind, M.bind_apply, wrote]
        simpa only [compare, exhausted, false_or, step] using
          ih (List.nodup_cons.mp distinct).2 (n + 1) t sizedT freshT

private theorem LiteralFields.evalRecord {w : World} {props names}
    (checked : LiteralFields props names) (distinct : names.Nodup)
    (env : Env) (fuel : Nat) (s : State w) (sized : Sized s) :
    if fuel ≤ needProps props then evalExpr fuel env (.obj props) s = .fuel
    else ∃ v t, evalExpr fuel env (.obj props) s = .ok v t ∧ Sized t := by
  cases fuel with
  | zero => rfl
  | succ n =>
    obtain ⟨a, t, allocated, sizedT, _⟩ :=
      total_alloc (W := w) { proto := some objectProto, props := [] } s sized
    have fresh : Fresh t a names :=
      ⟨_, alloc_objAt allocated, rfl, rfl, rfl, rfl, alloc_region allocated ▸ sized.2.2, fun _ _ => rfl⟩
    have fields := checked.evaluate distinct env a n t sizedT fresh
    by_cases h : n < needProps props
    · have insufficient : n + 1 ≤ needProps props := by omega
      simp only [h, ite_true] at fields
      simp only [insufficient, ite_true, evalExpr, M.bind_apply, allocated, fields]
    · have completes : ¬ n + 1 ≤ needProps props := by omega
      simp only [h, ite_false] at fields
      obtain ⟨u, run, sizedU⟩ := fields
      simp only [completes, ite_false, evalExpr, M.bind_apply, allocated, run]
      exact ⟨.obj a, u, rfl, sizedU⟩

private theorem uniformAlloc {ready : State World.probe} {id : Nat} {kind : DeclKind}
    {name : Name} {env : Env} {cell : Addr} {e : Expr}
    (linked : env.vars.lookup name = some cell) (writable : kind = .var → Writable ready cell)
    (rows : id + 1 < ready.heap.size ∧ id + 1 < ready.cells.size)
    (bound : Nat)
    (evaluate : ∀ (w : World) fuel (s : State w), Sized s →
      if fuel ≤ bound then evalExpr fuel env e s = .fuel
      else ∃ v t, evalExpr fuel env e s = .ok v t ∧ Sized t ∧ Extends s t) :
    Uniform ready (id, .decl kind name e, env) := by
  intro w n
  match n with
  | 0 => exact .inl (fun _ _ _ _ => rfl)
  | n + 1 =>
    by_cases h : n ≤ bound
    · left
      intro display pre s run
      have eval := evaluate w n _ (sizedAfterPrefix rows.1 rows.2 run)
      simp only [h, ite_true] at eval
      change runUnit (W := w) (n + 1) env id (.decl kind name e) s = _
      rw [runUnit, inRegion_result]
      cases kind <;> simp only [execStmt, M.bind_apply, eval]
    · right
      intro display pre s run _
      have eval := evaluate w n _ (sizedAfterPrefix rows.1 rows.2 run)
      simp only [h, ite_false] at eval
      obtain ⟨v, t, evaluated, sizedT, keep⟩ := eval
      have initial : kind = .var → Writable (linkState w display ready) cell := writable
      have own : DeclReady env kind name { s with region := id + 1 } :=
        ⟨cell, linked, fun hk => (show Writable s cell from runUnits_preservesWritable run (initial hk))⟩
      obtain ⟨f, u, finished, _⟩ := decl_finish evaluated sizedT keep own
      exact ⟨f, _, runUnit_of finished⟩

/-- An allocating initializer with a one-step bound and no immediate reads
either exhausts its bound before evaluating, or completes in its local region. -/
private theorem uniformFresh {ready : State World.probe} {id : Nat} {kind : DeclKind}
    {name : Name} {env : Env} {cell : Addr} {e : Expr}
    (linked : env.vars.lookup name = some cell) (writable : kind = .var → Writable ready cell)
    (rows : id + 1 < ready.heap.size ∧ id + 1 < ready.cells.size)
    (total : e.total = true) (allocOnly : e.allocOnly = true) (need : e.need = 1)
    (reads : e.readsNow = []) (keys : e.keyReads = []) :
    Uniform ready (id, .decl kind name e, env) := by
  intro w n
  match n with
  | 0 => exact .inl (fun _ _ _ _ => rfl)
  | 1 => exact .inl (fun _ _ _ _ => by cases kind <;> rfl)
  | n + 2 =>
    right
    intro display pre s run _
    have initial : kind = .var → Writable (linkState w display ready) cell := writable
    have own : DeclReady env kind name { s with region := id + 1 } :=
      ⟨cell, linked, fun hk => (show Writable s cell from runUnits_preservesWritable run (initial hk))⟩
    obtain ⟨f, t, h, _⟩ := decl_completes total allocOnly (n := n + 2) (by rw [need]; omega) env _
      (sizedAfterPrefix rows.1 rows.2 run) (by simp [Initialized, reads]) (by simp [Keyed, keys]) own
    exact ⟨f, _, runUnit_of h⟩

private theorem uniformClosed {ready : State World.probe} {id : Nat} {kind : DeclKind}
    {name : Name} {env : Env} {c : Addr} {e : Expr}
    (linked : env.vars.lookup name = some c) (writable : kind = .var → Writable ready c)
    (closed : Closed e) : Uniform ready (id, .decl kind name e, env) := by
  intro w n
  rcases runDecl (w := w) (kind := kind) closed linked n id with stop | done
  · exact .inl (fun _ _ s _ => congrFun stop s)
  · right
    intro display pre s run _
    have initial : kind = .var → Writable (linkState w display ready) c := writable
    exact ⟨_, _, done s fun hk => runUnits_preservesWritable run (initial hk)⟩

private theorem PartnerInit.uniform {ready : State World.probe} {id : Nat} {kind : DeclKind}
    {name : Name} {env : Env} {cell : Addr} {e : Expr} (checked : PartnerInit ready id e)
    (linked : env.vars.lookup name = some cell) (writable : kind = .var → Writable ready cell) :
    Uniform ready (id, .decl kind name e, env) := by
  cases checked with
  | literal ok =>
    have existsClosed : Nonempty (Closed e) := by
      cases e <;> simp only [Expr.isLiteral, Bool.false_eq_true] at ok
      all_goals exact ⟨⟨_, fun _ n _ => by cases n; exact .inl rfl; exact .inr rfl⟩⟩
    obtain ⟨closed⟩ := existsClosed
    exact uniformClosed linked writable closed
  | arithmetic ok =>
    intro w n
    cases n with
    | zero => exact .inl (fun _ _ _ _ => rfl)
    | succ n =>
      rcases evalExpr_literalArithmetic (W := w) n env e ok with stop | ⟨x, value⟩
      · left
        intro _ _ s _
        cases kind <;> simp only [unitStep, runUnit, inRegion, execStmt, stop, M.bind_apply] <;> rfl
      · right
        intro display pre s run _
        have initial : kind = .var → Writable (linkState w display ready) cell := writable
        exact ⟨_, _, runDeclValue linked value id s fun hk => runUnits_preservesWritable run (initial hk)⟩
  | func rows | regexp rows => exact uniformFresh linked writable rows rfl rfl rfl rfl rfl
  | @record props names rows checked distinct =>
    apply uniformAlloc linked writable rows (needProps props)
    intro w fuel s sized
    have step := checked.evalRecord distinct env fuel s sized
    split <;> rename_i h
    · simpa only [h, ite_true] using step
    · simp only [h, ite_false] at step
      obtain ⟨v, t, run, size⟩ := step
      have keep := allocOnly_extends checked.allocOnly fuel env s
      rw [run] at keep
      exact ⟨v, t, run, size, keep⟩

private def uniform? (ready : State World.probe) : (u : LinkedUnit) → Option (PLift (Uniform ready u))
  | (id, .decl kind name e, env) => do
    match linked : env.vars.lookup name with
    | none => none
    | some c =>
      let ⟨writable⟩ ← declWritable? kind ready c
      match shape : e with
      | .func _ | .regexp _ | .obj _ =>
        let ⟨checked⟩ ← partnerInit? ready id e
        return ⟨checked.uniform linked writable⟩
      | .seq .undef (.seq .undef (.regexp data)) =>
        if rows : id + 1 < ready.heap.size ∧ id + 1 < ready.cells.size then
          return ⟨by
            subst e
            apply uniformAlloc linked writable rows 2
            intro w fuel s sized
            match fuel with
            | 0 | 1 | 2 => rfl
            | n + 3 =>
              rw [ite_eq_right (by omega)]
              obtain ⟨a, t, allocated, ht, _⟩ := total_alloc (W := w) (regexpObject data) s sized
              refine ⟨.obj a, t, ?_, ht, (alloc_ok allocated).2⟩
              change (alloc (regexpObject data) >>= fun a => pure (Val.obj a)) s = _
              rw [M.bind_apply, allocated]
              rfl⟩
        else none
      | .arr elems => do
        let ⟨checked⟩ ← literalElements? elems
        if rows : id + 1 < ready.heap.size ∧ id + 1 < ready.cells.size then
          return ⟨by
            subst e
            exact uniformAlloc linked writable rows (needAll elems)
              (fun _ => checked.evalArray env none)⟩
        else none
      | .prim (.sparseArray holes) elems => do
        let ⟨checked⟩ ← literalElements? elems
        if rows : id + 1 < ready.heap.size ∧ id + 1 < ready.cells.size then
          return ⟨by
            subst e
            exact uniformAlloc linked writable rows (needAll elems)
              (fun _ => checked.evalArray env (some holes))⟩
        else none
      | _ =>
        let closed ← checkClosed e
        return ⟨uniformClosed linked writable closed⟩
  | _ => none

private def closureUnit (u : LinkedUnit) : Bool :=
  match u.stmt with
  | .decl _ _ (.func _) => true
  | _ => false

/-- A bounded local exchange agrees on exhaustion as well as on successful
runs. Read and write independence is proved separately by the caller. -/
private theorem swapUniform {ready : State World.probe} {a b : LinkedUnit}
    {P Q : List LinkedUnit → Prop} (pre : List LinkedUnit)
    (first : Uniform ready a P) (second : Uniform ready b Q)
    (left : P pre) (right : Q pre ∧ Q (pre ++ [a]))
    (commutes : ∀ w n, Commute (unitStep (W := w) n a) (unitStep n b)) :
    EqualRuns ready (pre ++ [a, b]) (pre ++ [b, a]) := by
  intro w display n
  simp only [runUnits_append, M.bind_apply]
  cases run : runUnits n pre (linkState w display ready) with
  | throw | unknown | fuel | violated => rfl
  | ok _ s =>
    change runUnits n [a, b] s = runUnits n [b, a] s
    rw [runUnits_cons_apply n a [b] s, runUnits_cons_apply n b [a] s]
    rcases first w n with stopA | okA <;> rcases second w n with stopB | okB
    · rw [stopA display pre s run, stopB display pre s run]
    · obtain ⟨f, t, step⟩ := okB display pre s run right.1
      have afterB : runUnits n (pre ++ [b]) (linkState w display ready) = .ok () t := by
        simp only [runUnits_append, M.bind_apply, run, runUnits_cons_apply, step]
        rfl
      rw [stopA display pre s run, step]
      change (.fuel : Res w Unit) = runUnits n [a] t
      rw [runUnits_cons_apply, stopA display _ t afterB]
    · obtain ⟨f, t, step⟩ := okA display pre s run left
      have afterA : runUnits n (pre ++ [a]) (linkState w display ready) = .ok () t := by
        simp only [runUnits_append, M.bind_apply, run, runUnits_cons_apply, step]
        rfl
      rw [stopB display pre s run, step]
      change runUnits n [b] t = (.fuel : Res w Unit)
      rw [runUnits_cons_apply, stopB display _ t afterA]
    · obtain ⟨f, t, stepA⟩ := okA display pre s run left
      have afterA : runUnits n (pre ++ [a]) (linkState w display ready) = .ok () t := by
        simp only [runUnits_append, M.bind_apply, run, runUnits_cons_apply, stepA]
        rfl
      obtain ⟨g, final, stepB⟩ := okB display _ t afterA right.2
      obtain ⟨t', stepB', stepA'⟩ := commutes w n s t final f g stepA stepB
      simp only [runUnits_cons_apply, stepA, stepB, stepB', stepA']

private def literalAllocationUnit (u : LinkedUnit) : Bool :=
  match u.stmt with
  | .decl _ _ (.obj _) | .decl _ _ (.arr _) | .decl _ _ (.regexp _)
  | .decl _ _ (.seq .undef (.seq .undef (.regexp _)))
  | .decl _ _ (.prim (.sparseArray _) _) => true
  | _ => false

private def allocationLocal? (u : LinkedUnit) :
    Option (PLift (∀ (w : World) n, Local (u.id + 1) (fun _ => False) (execStmt (W := w) n u.env u.stmt))) := do
  if ok : localPivotOk u then return ⟨fun _ => localPivotOk_sound ok⟩
  match shape : u with
  | (id, .decl kind name (.seq .undef (.seq .undef (.regexp data))), env) =>
    if own : LinkedBehavior.inRegion (id + 1) env name then
      return ⟨by
        rw [shape]
        intro w n
        match n with
        | 0 | 1 | 2 | 3 => cases kind <;> exact local_outOfFuel
        | n + 4 =>
          have localStep := decl_local (W := w) (R := fun _ => False) (e := .regexp data)
            rfl (n + 2) env kind name (by simp [Within, Expr.readsNow]) (fun _ h => inRegion_owns own h)
          cases kind <;> exact localStep⟩
    else none
  | (id, .decl kind name (.prim (.sparseArray holes) es), env) =>
    let ⟨checked⟩ ← literalElements? es
    if own : LinkedBehavior.inRegion (id + 1) env name then
      return ⟨by
        rw [shape]
        exact fun _ => checked.localDecl env (some holes) _ kind name (fun _ h => inRegion_owns own h)⟩
    else none
  | _ => none

/-- If either side allocates, try the local proof even when its partner is a
scalar. Both units still need independent regions and uniform bounded runs.
Capturing a live cell does not read it. -/
private def checkLocalSwap (ready : State World.probe) (pre : List LinkedUnit) (a b : LinkedUnit) :
    Option (PLift (EqualRuns ready (pre ++ [a, b]) (pre ++ [b, a]))) := do
  guard (closureUnit a || closureUnit b || literalAllocationUnit a || literalAllocationUnit b)
  if different : a.id ≠ b.id then
    let ⟨left⟩ ← allocationLocal? a
    let ⟨right⟩ ← allocationLocal? b
    let ⟨first⟩ ← uniform? ready a
    let ⟨second⟩ ← uniform? ready b
    return ⟨swapUniform pre first second trivial ⟨trivial, trivial⟩ fun w n =>
      local_units_commute different (left w n) (right w n) nofun nofun⟩
  else none

/-- States a successful linked prefix reaches at bound `n`. -/
private def Reached (ready : State World.probe) (w : World) (n : Nat) (s : State w) : Prop :=
  ∃ display pre, runUnits n pre (linkState w display ready) = .ok () s

private theorem reached_keeps {ready : State World.probe} {w : World} {n : Nat} (u : LinkedUnit) :
    IndepSwap.Keeps (Reached ready w n) (unitStep n u : M w Flow) := by
  rintro s f t ⟨display, pre, run⟩ step
  refine ⟨display, pre ++ [u], ?_⟩
  rw [runUnits_append, M.bind_apply, run]
  show runUnits n [u] s = _
  rw [runUnits_cons_apply, step]
  rfl

/-- After every successful linked prefix the unit completes or exhausts its bound:
it never throws or stops, so it exchanges with an independent unit in every outcome. -/
private def Settles (ready : State World.probe) (u : LinkedUnit) : Prop :=
  ∀ w n, IndepSwap.OkOrFuel (Reached ready w n) (unitStep n u : M w Flow)

private theorem Uniform.settles {ready : State World.probe} {u : LinkedUnit} (h : Uniform ready u) :
    Settles ready u := by
  intro w n s ⟨display, pre, run⟩
  rcases h w n with stop | done
  · exact .inr (stop display pre s run)
  · exact .inl (done display pre s run trivial)

private theorem unitStep_le {w : World} {n m : Nat} (le : n ≤ m) (u : LinkedUnit) :
    M.le (unitStep n u : M w Flow) (unitStep m u) := by
  unfold unitStep runUnit inRegion
  exact M.le_bind (M.le_refl _) fun _ =>
    M.le_bind ((mono n m le).stmt _ _) fun _ =>
      M.le_bind (M.le_refl _) fun _ => M.le_refl _

/-- A total allocating declaration that reads no binding completes above its
syntactic bound; below it, fuel monotonicity leaves only exhaustion. -/
private theorem settlesTotal {ready : State World.probe} {id : Nat} {kind : DeclKind}
    {name : Name} {env : Env} {cell : Addr} {e : Expr}
    (linked : env.vars.lookup name = some cell) (writable : kind = .var → Writable ready cell)
    (rows : id + 1 < ready.heap.size ∧ id + 1 < ready.cells.size)
    (total : e.total = true) (allocOnly : e.allocOnly = true)
    (reads : e.readsNow = []) (keys : e.keyReads = []) :
    Settles ready (id, .decl kind name e, env) := by
  intro w n s ⟨display, pre, run⟩
  have initial : kind = .var → Writable (linkState w display ready) cell := writable
  have own : DeclReady env kind name { s with region := id + 1 } :=
    ⟨cell, linked, fun hk => (show Writable s cell from runUnits_preservesWritable run (initial hk))⟩
  obtain ⟨f, t, h, _⟩ := decl_completes total allocOnly (n := max n (e.need + 1)) (by omega) env _
    (sizedAfterPrefix rows.1 rows.2 run) (by simp [Initialized, reads]) (by simp [Keyed, keys]) own
  have big : (unitStep (max n (e.need + 1)) (id, .decl kind name e, env) : M w Flow) s =
      .ok f { t with region := 0 } := runUnit_of h
  rcases unitStep_le (Nat.le_max_left n (e.need + 1)) (id, .decl kind name e, env) s with stop | same
  · exact .inr stop
  · exact .inl ⟨f, _, same.trans big⟩

private def settles? (ready : State World.probe) (u : LinkedUnit) : Option (PLift (Settles ready u)) :=
  ((uniform? ready u).map fun ⟨h⟩ => ⟨h.settles⟩) <|>
    match u with
    | (id, .decl kind name e, env) =>
      match linked : env.vars.lookup name with
      | none => none
      | some c => do
        let ⟨writable⟩ ← declWritable? kind ready c
        if valid : (id + 1 < ready.heap.size ∧ id + 1 < ready.cells.size) ∧ e.total = true ∧
            e.allocOnly = true ∧ e.readsNow = [] ∧ e.keyReads = [] then
          return ⟨settlesTotal linked writable valid.1 valid.2.1 valid.2.2.1 valid.2.2.2.1 valid.2.2.2.2⟩
        else none
    | _ => none

/-- Give a caller with a concrete successful prefix the bounded outcomes
of an initializer, without exposing the checker's reachability invariant. -/
def settlesAfter? (ready : State World.probe) (u : LinkedUnit) :
    Option (PLift (∀ w n d pre (s : State w), runUnits n pre (linkState w d ready) = .ok () s →
      (∃ f t, unitStep n u s = .ok f t) ∨ unitStep n u s = .fuel)) :=
  (settles? ready u).map fun ⟨h⟩ => ⟨fun w n d pre s run => h w n s ⟨d, pre, run⟩⟩

/-- Two local units that each settle after every linked prefix are independent
(`IndepSwap.Indep`), so they exchange in every outcome. -/
private def checkIndepSwap (ready : State World.probe) (pre : List LinkedUnit) (a b : LinkedUnit) :
    Option (PLift (EqualRuns ready (pre ++ [a, b]) (pre ++ [b, a]))) := do
  if valid : a.id ≠ b.id ∧ localPivotOk a = true ∧ localPivotOk b = true then
    let ⟨first⟩ ← settles? ready a
    let ⟨second⟩ ← settles? ready b
    return ⟨by
      intro w display n
      simp only [runUnits_append, M.bind_apply]
      cases run : runUnits n pre (linkState w display ready) with
      | throw | unknown | fuel | violated => rfl
      | ok _ s =>
        change runUnits n [a, b] s = runUnits n [b, a] s
        have indep : IndepSwap.Indep (Reached ready w n) n a b :=
          { uv := fun t _ => local_units_commute valid.1 (localPivotOk_sound valid.2.1 n)
              (localPivotOk_sound valid.2.2 n) nofun nofun t
            vu := fun t _ => local_units_commute (Ne.symm valid.1) (localPivotOk_sound valid.2.2 n)
              (localPivotOk_sound valid.2.1 n) nofun nofun t
            uTotal := first w n
            vTotal := second w n
            uKeeps := reached_keeps a
            vKeeps := reached_keeps b }
        exact indep.swapWith (pure ()) s ⟨display, pre, run⟩⟩
  else none

/-- A numeric supplier may be in another unit. Prove its reads against
both actual prefixes, then exchange the same projected array with a
number or closed literal array.
The prefix and the unprojected suffix are never evaluated by this check. -/
def checkScalarArray (ready : State World.probe) (pre : List LinkedUnit) (array peer : LinkedUnit) :
    Option (PLift (EqualRuns ready (pre ++ [array, peer]) (pre ++ [peer, array]))) := do
  match peer.stmt with
  | .decl .const _ (.num _) => pure ()
  | .decl .const _ (.arr xs) => guard (xs.all Expr.isLiteral)
  | _ => none
  let .decl .const _ (.arr es) := array.stmt | none
  guard (es.any fun e => e matches .var _)
  let ⟨left, ⟨before⟩⟩ ← PrefixProjection.scalarArrayAfter? ready pre peer.id array
  let ⟨right, ⟨after⟩⟩ ← PrefixProjection.scalarArrayAfter? ready (pre ++ [peer]) peer.id array
  let ⟨same⟩ ← sameUnits? [left] [right]
  let ⟨swapped⟩ ← checkLocalSwap ready pre left peer
  return ⟨by
    have first : EqualRuns ready (pre ++ [array, peer]) (pre ++ [left, peer]) := by
      simpa only [List.append_assoc, List.cons_append, List.nil_append] using
        equalRuns_appendSuffix (suffix := [peer]) before
    intro w display n
    refine (first w display n).trans ((swapped w display n).trans ?_)
    rw [show pre ++ [peer, left] = (pre ++ [peer]) ++ [left] by simp,
        show pre ++ [peer, array] = (pre ++ [peer]) ++ [array] by simp, after w display n]
    simp only [runUnits_append, M.bind_apply, runUnits_same n same]⟩

private theorem trackInit_sound {w : World} {n : Nat} {c : Addr} {units : List LinkedUnit}
    {s t : State w} {known : Bool}
    (live : (s.cellAt c).isSome = true) (prior : known = true → CellInit s c)
    (run : runUnits n units s = .ok () t) (done : units.foldl (trackInit c) known = true) :
    CellInit t c := by
  induction units generalizing s known with
  | nil => cases run; exact prior done
  | cons u us ih =>
    obtain ⟨flow, next, step, rest⟩ := bind_ok run
    obtain ⟨middle, ran, rfl⟩ := runUnit_ok step
    let active := { s with region := u.id + 1 }
    have keeps := execStmt_preservesLiveAndSealed n u.env u.stmt { s with region := u.id + 1 }
    rw [ran] at keeps
    refine ih (s := { middle with region := 0 }) (known := trackInit c known u)
      (keeps.1 c live) ?_ rest done
    intro yes
    simp only [trackInit, Bool.or_eq_true, Bool.and_eq_true, bne_iff_ne] at yes
    rcases yes with declares | ⟨⟨earlier, localOk⟩, away⟩
    · obtain ⟨kind, x, e, shape, alloc, lookup⟩ := declaresCell_spec declares
      have actual : execStmt n u.env (.decl kind x e) active = .ok flow middle := by
        rw [← shape]; exact ran
      obtain ⟨b, hb⟩ := Option.isSome_iff_exists.mp live
      obtain ⟨_, v, _, _, b', found, value⟩ := decl_stores (s := active) alloc lookup hb actual
      exact ⟨b', v, found, value⟩
    · have sees : Sees (u.id + 1) (fun _ => False) active active :=
        ⟨rfl, rfl, rfl, rfl, fun _ _ => rfl⟩
      obtain ⟨H, C, rfl, _⟩ := localPivotOk_sound localOk n active active flow middle sees ran
      have same : (active.put (u.id + 1) H C).cellAt c = s.cellAt c := by
        simp only [State.cellAt_put, away, ↓reduceIte]; rfl
      obtain ⟨b, v, hb, hv⟩ := prior earlier
      exact ⟨b, v, same.trans hb, hv⟩

private theorem uniformAlias {ready : State World.probe} {id : Nat} {kind : DeclKind}
    {env : Env} {name input : Name} {target source : Addr}
    (targetLinked : env.vars.lookup name = some target)
    (sourceLinked : env.vars.lookup input = some source)
    (targetWritable : kind = .var → Writable ready target)
    (rows : id + 1 < ready.heap.size ∧ id + 1 < ready.cells.size) :
    Uniform ready (id, .decl kind name (.var input), env) (fun pre => readable ready source pre = true) := by
  intro w n
  match n with
  | 0 => exact .inl (fun _ _ _ _ => rfl)
  | 1 => exact .inl (fun _ _ _ _ => by cases kind <;> rfl)
  | n + 2 =>
    right
    intro display pre s run eligible
    have beforeWrite : kind = .var → Writable (linkState w display ready) target := targetWritable
    have init : CellInit s source := by
      simp only [readable, Bool.or_eq_true, Bool.and_eq_true] at eligible
      rcases eligible with early | ⟨present, known⟩
      · have initial : Writable (linkState w display ready) source := writable_of_writableAt early
        obtain ⟨v, found⟩ := runUnits_preservesWritable run initial
        exact ⟨_, v, found, rfl⟩
      · exact trackInit_sound (c := source) (known := false) present (by simp) run known
    obtain ⟨binding, value, found, stored⟩ := init
    let active : State w := { s with region := id + 1 }
    have own : DeclReady env kind name active :=
      ⟨target, targetLinked, fun hk => (show Writable s target from runUnits_preservesWritable run (beforeWrite hk))⟩
    have initialized : Initialized active env [input] := by
      intro x member
      have eq : x = input := by simpa [Expr.readsNow] using member
      subst x
      exact ⟨source, binding, value, sourceLinked, found, stored⟩
    obtain ⟨flow, state, finished, _⟩ := decl_completes (e := .var input) rfl rfl
      (n := n + 2) (by change 1 + 1 ≤ n + 2; omega) env active
      (sizedAfterPrefix rows.1 rows.2 run) initialized (by simp [Keyed, Expr.keyReads]) own
    exact ⟨flow, _, runUnit_of finished⟩

private theorem Alias.uniform {ready u} (a : Alias ready u) :
    Uniform ready u (fun pre => readable ready a.source pre = true) := by
  obtain ⟨id, kind, name, input, env, target, rfl, dst, src, writable, _, bounds⟩ := a.row
  exact uniformAlias dst src writable bounds

private theorem Alias.frames {ready u} (a : Alias ready u) (w : World) (n : Nat) :
    Local (u.id + 1) (fun c => c = a.source) (execStmt n u.env u.stmt : M w Flow) := by
  obtain ⟨id, kind, name, input, env, target, rfl, dst, src, _, region, _⟩ := a.row
  exact decl_local (W := w) (r := id + 1) (R := fun c => c = a.source) (e := .var input) rfl n env kind name
    (by
      intro x member c lookup
      have eq : x = input := by simpa [Expr.readsNow] using member
      subst x
      exact Or.inl (Option.some.inj (lookup.symm.trans src)))
    (fun _ lookup => (congrArg Addr.region (Option.some.inj (lookup.symm.trans dst))).trans region)

/-- Audit the alias at the exact prefix for which its source was proved ready. -/
theorem AliasLocal.runs {ready pre a b} (cert : AliasLocal ready pre a b) :
    EqualRuns ready (pre ++ [a, b]) (pre ++ [b, a]) := by
  cases cert with
  | checked alias apart away owns live partner =>
    obtain ⟨kind, name, e, cell, shape, linked, writable, checked⟩ := partner
    have other : Uniform ready b := by
      have unit : b = (b.id, .decl kind name e, b.env) := by rw [← shape]
      rw [unit]
      exact checked.uniform linked writable
    exact swapUniform pre alias.uniform other live ⟨trivial, trivial⟩ fun w n =>
      local_units_commute apart (alias.frames w n) (localPivotOk_sound owns n)
        (fun _ equal => equal ▸ away) nofun

/-- The linked prefix is the same whichever side contains the alias. -/
inductive AliasLocalPair (ready : State World.probe) (pre : List LinkedUnit) (a b : LinkedUnit) : Prop where
  | forward (cert : AliasLocal ready pre a b)
  | backward (cert : AliasLocal ready pre b a)

theorem AliasLocalPair.runs {ready pre a b} (pair : AliasLocalPair ready pre a b) :
    EqualRuns ready (pre ++ [a,b]) (pre ++ [b,a]) := by
  cases pair with
  | forward cert => exact cert.runs
  | backward cert => exact fun w d n => (cert.runs w d n).symm

/-- Audit both orientations at every fuel bound, including early exhaustion. -/
theorem AliasPair.runs {ready a b} (cert : AliasPair ready a b) (pre : List LinkedUnit) :
    EqualRuns ready (pre ++ [a, b]) (pre ++ [b, a]) := by
  cases cert with
  | checked x y apart left right liveX liveY =>
    exact swapUniform pre x.uniform y.uniform (by simp [readable, liveX])
      (by simp [readable, liveY]) fun w n =>
      local_units_commute apart (x.frames w n) (y.frames w n)
        (fun _ equal => equal ▸ left) (fun _ equal => equal ▸ right)

def checkAliasPair (ready : State World.probe) (pre : List LinkedUnit) (a b : LinkedUnit) :
    Option (PLift (EqualRuns ready (pre ++ [a, b]) (pre ++ [b, a]))) :=
  (aliasPair? ready a b).map fun ⟨cert⟩ => ⟨cert.runs pre⟩

/-- Project both orders and check that the same two independent units
remain in opposite order after a common projected prefix. -/
private def checkProjectedIndep (pivots : Std.HashSet Nat) (ready : State World.probe)
    (pre : List LinkedUnit) (a b : LinkedUnit) :
    Option (PLift (EqualRuns ready (pre ++ [a, b]) (pre ++ [b, a]))) := do
  let ⟨left, ⟨source⟩⟩ := PrefixProjection.prepareExact pivots ready (pre ++ [a, b])
  let ⟨right, ⟨candidate⟩⟩ := PrefixProjection.prepareExact pivots ready (pre ++ [b, a])
  let start := left.take pre.length
  let [x, y] := left.drop pre.length | none
  let ⟨before⟩ ← sameUnits? left (start ++ [x, y])
  let ⟨after⟩ ← sameUnits? (start ++ [y, x]) right
  let ⟨swap⟩ ← checkIndepSwap ready start x y
  return ⟨by
    intro w display n
    rw [source w display n, candidate w display n, runUnits_same n before, swap w display n,
      runUnits_same n after]⟩

/-- A computed record may cross a literal write if the suppliers give
the same projected keys on both sides. The independent-unit check still
requires disjoint regions, writable targets and completion or exhaustion. -/
private def checkKeyedWrite (ready : State World.probe) (pre : List LinkedUnit) (a b : LinkedUnit) :
    Option (PLift (EqualRuns ready (pre ++ [a, b]) (pre ++ [b, a]))) := do
  let .decl _ _ value := a.stmt | none
  let .decl _ _ (.obj ps) := b.stmt | none
  guard (value.isLiteral && ps.any fun | .init (.var _) _ => true | _ => false)
  checkProjectedIndep {b.id} ready pre a b

/-- The exact projection pass preserves the outer form of these initializers.
Skip the scalar fallback when it cannot produce a closed primitive. -/
private def mayProjectClosed (u : LinkedUnit) : Bool :=
  match u.stmt with
  | .decl _ _ (.obj _) | .decl _ _ (.arr _) | .decl _ _ (.func _) | .decl _ _ (.regexp _)
  | .decl _ _ (.new ..) | .decl _ _ (.call ..) | .decl _ _ (.var _) => false
  | .decl .. => true
  | _ => false

/-- Project both linked orders independently. An array of own reads can
cross a literal array only if projection leaves a common prefix and the
same two independent initializers, including the padding for each read. -/
private def checkMemberArrays (ready : State World.probe) (pre : List LinkedUnit) (a b : LinkedUnit) :
    Option (PLift (EqualRuns ready (pre ++ [a, b]) (pre ++ [b, a]))) := do
  let .decl .const _ (.arr xs) := a.stmt | none
  let .decl .const _ (.arr ys) := b.stmt | none
  guard ((xs.all Expr.isLiteral && ys.any PrefixProjection.memberRead) ||
         (ys.all Expr.isLiteral && xs.any PrefixProjection.memberRead))
  checkProjectedIndep {} ready pre a b

/-- A client rule must prove the entire exchange, including its current
prefix, for every world, display and fuel. -/
abbrev ExchangeRule :=
  (ready : State World.probe) → (pre : List LinkedUnit) → (a b : LinkedUnit) →
    Option (PLift (EqualRuns ready (pre ++ [a, b]) (pre ++ [b, a])))

theorem uniformAppendPeer {ready pivot} (peer : AppendExchange.Closure ready pivot) :
    UniformUnit (fun w display => linkState w display ready) pivot := by
  cases peer with
  | decl bound writable rows => exact uniformFresh bound writable rows rfl rfl rfl rfl rfl

/-- The checked constant call can move past the marker in either direction. -/
inductive ConstantCallPair (ready : State World.probe) (pre : List LinkedUnit) (a b : LinkedUnit) : Prop where
  | forward (cert : ConstantCallSwap.Certificate ready pre a b)
  | backward (cert : ConstantCallSwap.Certificate ready pre b a)

theorem ConstantCallPair.runs {ready pre a b} (pair : ConstantCallPair ready pre a b) :
    EqualRuns ready (pre ++ [a,b]) (pre ++ [b,a]) := by
  cases pair with
  | forward cert => exact cert.runs
  | backward cert => exact fun w d n => (cert.runs w d n).symm

/-- A discarded Number exhausts at zero or one tick. At larger bounds it
returns normally and only resets the statement region. The peer's own
GetValue may throw; keep that outcome and its state unchanged. -/
private theorem discardNumber {ready : State World.probe} (pre : List LinkedUnit)
    (id : Nat) (v : Float) (env : Env) (peer : LinkedUnit)
    (short : ∀ w n (s : State w), n < 2 → unitStep n peer s = .fuel) :
    EqualRuns ready (pre ++ [(id, .expr (.num v), env), peer])
      (pre ++ [peer, (id, .expr (.num v), env)]) := by
  intro w d n
  rw [runUnits_append, runUnits_append]
  apply congrFun (M.bind_congr rfl ?_)
  intro _
  funext s
  match n with
  | 0 => exact swapFuelUnits (by rfl) (short w 0 s (by decide))
  | 1 => exact swapFuelUnits (by rfl) (short w 1 s (by decide))
  | n+2 =>
    obtain ⟨j, st, scope⟩ := peer
    have skip (t : State w) : unitStep (n+2) (id, .expr (.num v), env) t =
        .ok .normal {t with region := 0} := rfl
    simp only [runUnits_cons_apply, skip]
    change (match runUnit (n+2) scope j st s with
      | .ok _ t => runUnits (n+2) [] t
      | .throw e t => .throw e t | .unknown why t => .unknown why t
      | .fuel => .fuel | .violated why => .violated why) = _
    cases h : runUnit (n+2) scope j st s with
    | ok f t =>
      simp only [unitStep, LinkedUnit.env, LinkedUnit.id, LinkedUnit.stmt, h]
      exact congrArg (Res.ok ()) (runUnit_region_zero h)
    | _ => simp only [unitStep, LinkedUnit.env, LinkedUnit.id, LinkedUnit.stmt, h]

private def discardNumber? (ready : State World.probe) (pre : List LinkedUnit) :
    (a b : LinkedUnit) → Option (PLift (EqualRuns ready (pre ++ [a,b]) (pre ++ [b,a])))
  | (id, .expr (.num v), env), (_, .expr (.num _), _)
  | (id, .expr (.num v), env), (_, .decl .const _ _, _) =>
    some ⟨discardNumber pre id v env _ (by
      intro w n s low
      match n with | 0 | 1 => rfl | n+2 => omega)⟩
  | _, _ => none

/-- Retain the selected certificate at its original place in replay. -/
def checkExchangeWithAppend {α : Type} (ready : State World.probe) (pre : List LinkedUnit)
    (a b : LinkedUnit)
    (ordinary : EqualRuns ready (pre ++ [a, b]) (pre ++ [b, a]) → α)
    (append : AppendExchange.Certificate ready pre a b → Option α)
    (single : VarCallPair ready pre a b → α := fun pair => ordinary pair.runs)
    (constant : ConstantCallPair ready pre a b → α := fun pair => ordinary pair.runs)
    (aliases : AliasPair ready a b → α := fun cert => ordinary (cert.runs pre))
    (partner : AliasLocalPair ready pre a b → α := fun pair => ordinary pair.runs) : Option α :=
  let use := fun (h : Option (PLift (EqualRuns ready (pre ++ [a, b]) (pre ++ [b, a])))) =>
    h.map fun ⟨proof⟩ => ordinary proof
  use (discardNumber? ready pre a b <|>
    ((discardNumber? ready pre b a).map fun ⟨rev⟩ => ⟨fun w d n => (rev w d n).symm⟩) <|>
    checkLocalSwap ready pre a b <|>
    checkIndepSwap ready pre a b <|>
    checkMemberArrays ready pre a b) <|>
    ((ConstantCallSwap.certificate? ready pre a b).map fun ⟨cert⟩ => constant (.forward cert)) <|>
    ((ConstantCallSwap.certificate? ready pre b a).map fun ⟨cert⟩ => constant (.backward cert)) <|>
    use (checkScalarArray ready pre a b <|>
    ((checkScalarArray ready pre b a).map fun ⟨reverse⟩ => ⟨fun w display n => (reverse w display n).symm⟩) <|>
    trueWriteSwap? ready pre a b) <|>
    ((AppendExchange.check? ready pre a b).bind fun ⟨cert⟩ => append cert) <|>
    use (CaughtAllocation.check? ready pre a b) <|>
    ((varUndefinedCallSwap? ready pre a b).map fun ⟨frame⟩ => single (.forward frame)) <|>
    ((varUndefinedCallSwap? ready pre b a).map fun ⟨frame⟩ => single (.backward frame)) <|>
    ((aliasPair? ready a b).map fun ⟨cert⟩ => aliases cert) <|>
    ((aliasLocal? ready pre a b).map fun ⟨cert⟩ => partner (.forward cert)) <|>
    ((aliasLocal? ready pre b a).map fun ⟨cert⟩ => partner (.backward cert)) <|>
    use (checkKeyedWrite ready pre a b <|>
    (do
      guard (mayProjectClosed a && mayProjectClosed b)
      check {} ready (pre ++ [a, b]) (pre ++ [b, a])))

private theorem discardUniform {ready : State World.probe} {id : Nat} {env : Env} {es : List Expr}
    (checked : LiteralElements es)
    (rows : id + 1 < ready.heap.size ∧ id + 1 < ready.cells.size) :
    Uniform ready (id, .expr (.arr es), env) := by
  intro w fuel
  cases fuel with
  | zero => exact .inl (fun _ _ _ _ => rfl)
  | succ n =>
    by_cases short : n ≤ needAll es
    · left
      intro display pre s run
      have eval := checked.evalArray env none n _ (sizedAfterPrefix rows.1 rows.2 run)
      simp only [short, ite_true, arrayExpr] at eval
      change runUnit (W := w) (n+1) env id (.expr (.arr es)) s = _
      rw [runUnit, inRegion_result]
      simp only [execStmt, M.bind_apply, eval]
    · right
      intro display pre s run _
      have eval := checked.evalArray env none n _ (sizedAfterPrefix rows.1 rows.2 run)
      simp only [short, ite_false, arrayExpr] at eval
      obtain ⟨_, t, evaluated, _⟩ := eval
      refine ⟨.normal, _, runUnit_of (u := t) ?_⟩
      simp only [execStmt, M.bind_apply, evaluated]
      rfl

/-- A discarded array still allocates. Only cross a local declaration
when the two allocations use distinct regions. -/
private def discardFirst (ready : State World.probe) (pre : List LinkedUnit) :
    (a b : LinkedUnit) → Option (PLift (EqualRuns ready (pre ++ [a, b]) (pre ++ [b, a])))
  | (id, .expr (.arr es), env), peer => do
    let ⟨checked⟩ ← literalElements? es
    let ⟨localPeer⟩ ← allocationLocal? peer
    let ⟨done⟩ ← uniform? ready peer
    if ok : id ≠ peer.id ∧ id + 1 < ready.heap.size ∧ id + 1 < ready.cells.size then
      return ⟨swapUniform pre (discardUniform (env := env) checked ok.2) done trivial ⟨trivial, trivial⟩ fun w n =>
        local_units_commute (R1 := fun _ => False) (st1 := .expr (.arr es)) (e1 := env) ok.1 (by
          cases n with
          | zero => exact local_outOfFuel
          | succ n => exact (checked.localExpr (w := w) env none (id+1) n).bind' fun _ => local_pure _)
          (localPeer w n) nofun nofun⟩
    else none
  | _, _ => none

/-- Orient the proof once, regardless of which row the move advances. -/
def discardArray : ExchangeRule := fun ready pre a b =>
  if a.stmt matches .expr (.arr _) then discardFirst ready pre a b
  else (discardFirst ready pre b a).map fun ⟨same⟩ =>
    ⟨fun w d n => (same w d n).symm⟩

/-- Diagnostic replay assumes the earlier requested swaps even after a refusal.
The result supplies no proof about the requested schedule. -/
def diagnoseExchanges (ready : State World.probe) (before : List LinkedUnit) (script : List Nat) :
    Option (Nat × Array (Nat × Nat)) :=
  ExchangeScript.diagnoseWith (fun pre a b =>
    (checkExchangeWithAppend ready pre a b (fun _ => ()) (fun _ => some ())).isSome) before script

/-- Each step and the full schedule use the same class of admitted worlds. -/
abbrev RunsFor (P : World → Prop) (ready : State World.probe) (a b : List LinkedUnit) :=
  ∀ w, P w → ∀ display n, runUnits n a (linkState w display ready) = runUnits n b (linkState w display ready)

abbrev RuleFor (P : World → Prop) :=
  (ready : State World.probe) → (pre : List LinkedUnit) → (a b : LinkedUnit) →
    Option (PLift (RunsFor P ready (pre ++ [a, b]) (pre ++ [b, a])))

def liftRule (P : World → Prop) (rule : ExchangeRule) : RuleFor P :=
  fun ready pre a b => (rule ready pre a b).map fun ⟨step⟩ => ⟨fun w _ => step w⟩

/-- Map a verified group into a caller's trace without auditing the group
or rescanning the script. -/
def groupedVarCallBatch? (ready : State World.probe)
    {Step : List LinkedUnit → List LinkedUnit → Prop}
    (embed : ∀ {a b}, VarCallBatch ready a b → Step a b)
    (units : List LinkedUnit) (indices : ExchangeScript.Plan) {first : Nat} {rest : ExchangeScript.Plan}
    (head : indices.uncons = some (first, rest)) : Option (Batch Step units indices) := do
  let batch ← groupedVarCallExchange? ready units indices head
  return ⟨batch.remaining, batch.out, batch.shorter, embed ⟨indices, batch.remaining, batch.checked⟩⟩

abbrev TraceFor (P : World → Prop) (ready : State World.probe) :=
  ExchangeTrace (RunsFor P ready)

/-- The caller chooses how to retain ordinary, grouped and append steps. -/
def checkTraceWith {P : World → Prop} {ready : State World.probe}
    {Step : List LinkedUnit → List LinkedUnit → Prop}
    (embed : ∀ {us vs}, RunsFor P ready us vs → Step us vs)
    (group : ∀ {us vs}, VarCallBatch ready us vs → Step us vs)
    (single : ∀ {pre a b}, VarCallPair ready pre a b → Step (pre ++ [a,b]) (pre ++ [b,a]))
    (constant : ∀ {pre a b}, ConstantCallPair ready pre a b → Step (pre ++ [a,b]) (pre ++ [b,a]))
    (aliases : ∀ (pre : List LinkedUnit) {a b}, AliasPair ready a b → Step (pre ++ [a,b]) (pre ++ [b,a]))
    (partner : ∀ {pre a b}, AliasLocalPair ready pre a b → Step (pre ++ [a,b]) (pre ++ [b,a]))
    (append : ∀ {pre a b}, AppendExchange.Certificate ready pre a b →
      Option (PLift (Step (pre ++ [a,b]) (pre ++ [b,a]))))
    (extra : (pre : List LinkedUnit) → (a b : LinkedUnit) →
      Option (PLift (Step (pre ++ [a, b]) (pre ++ [b, a]))))
    (before after : List LinkedUnit) (plan : Option ExchangeScript.Plan) :
    Except ExchangeRefusal (Nat × PLift (ExchangeTrace Step before after)) := do
  let some script := plan |
    throw ("move does not enumerate the original executable units" : ExchangeRefusal)
  replay (Step := Step)
    (groupedVarCallBatch? ready group)
    (fun pre a b => extra pre a b <|>
      checkExchangeWithAppend ready pre a b (fun runs => ⟨embed (fun w _ => runs w)⟩)
        append (fun pair => ⟨single pair⟩) (fun pair => ⟨constant pair⟩)
        (fun cert => ⟨aliases pre cert⟩) (fun pair => ⟨partner pair⟩))
    after before script

/-- Retain the checked steps. A grouped exchange counts once, and extra
rules take precedence over ordinary adjacent exchanges. -/
def checkTraceUsing {P : World → Prop} (extra : RuleFor P) (ready : State World.probe)
    (append : ∀ {pre a b}, AppendExchange.Certificate ready pre a b →
      Option (PLift (RunsFor P ready (pre ++ [a,b]) (pre ++ [b,a]))))
    (before after : List LinkedUnit)
    (plan : Option (List Nat) := scriptFor before after) :
    Except ExchangeRefusal (Nat × PLift (TraceFor P ready before after)) :=
  checkTraceWith (P := P) (ready := ready) (fun h => h)
    (fun batch w _ => batch.runs w) (fun pair w _ => pair.runs w) (fun pair w _ => pair.runs w)
    (fun pre {_ _} cert w _ => cert.runs pre w) (fun pair w _ => pair.runs w)
    append (extra ready) before after (plan.map ExchangeScript.Plan.ofList)

/-- Audit an accepted trace at any display and fuel. A prefix that throws
or exhausts fuel delivers the same result to both untouched tails. -/
theorem TraceFor.runs {P : World → Prop} {ready : State World.probe} {before after : List LinkedUnit}
    (trace : TraceFor P ready before after) : RunsFor P ready before after := by
  intro w hw display n
  induction trace with
  | done same => exact congrFun (runUnits_same n same) _
  | grouped step _ ih => exact (step w hw display n).trans ih
  | @adjacent units target pos step _ ih =>
    obtain ⟨pre, a, b, tail, cut⟩ := pos
    refine Eq.trans ?_ ih
    have left : units = (pre ++ [a, b]) ++ tail := by simpa using cut
    have right : pre ++ b :: a :: tail = (pre ++ [b, a]) ++ tail := by simp
    change runUnits n units _ = runUnits n (pre ++ b :: a :: tail) _
    rw [left, right]
    rw [runUnits_append n (pre ++ [a, b]) tail, runUnits_append n (pre ++ [b, a]) tail]
    change RunsFor P ready (pre ++ [a, b]) (pre ++ [b, a]) at step
    simp only [M.bind_apply, step w hw display n]

end CoreJS.ExactProjectedSwap
