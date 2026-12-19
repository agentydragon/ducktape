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

/-- The evaluator has its own bound. Only the recorded cells need to
agree, so the result also holds after an unrelated declaration. -/
theorem derivationRead {ready : State World.probe} {env : Env}
    (h : MachineProjection.Derivation entries ready env e v cells cost)
    (hw : StableIntrinsic.Worlds entries w) (n : Nat) :
    (∀ t : State w, MachineProjection.Preserves ready cells t → evalExpr n env e t = .fuel) ∨
      (∀ t : State w, MachineProjection.Preserves ready cells t → evalExpr n env e t = .ok v t) := by
  induction h generalizing n with
  | literal hit =>
    cases n with
    | zero => exact .inl fun _ _ => rfl
    | succ n => exact .inr fun t _ => congrFun (evalExpr_literalValue hit n env) t
  | @named name src _ _ linked live =>
    cases n with
    | zero => exact .inl fun _ _ => rfl
    | succ n =>
      right
      intro t same
      simp only [evalExpr, readVar, linked, M.bind_apply, getState, (same src (by simp)).trans live]
      rfl
  | direct mem direct =>
    rcases StableIntrinsic.evalRead (hw _ mem) direct env n with low | ok
    · exact .inl fun t _ => congrFun low t
    · exact .inr fun t _ => congrFun ok t
  | binary _ _ ok left right =>
    cases n with
    | zero => exact .inl fun _ _ => rfl
    | succ n =>
      rcases left n with low | done
      · left; intro t same
        rw [evalExpr, M.bind_apply, low t fun a ha => same a (List.mem_append_left _ ha)]
      rcases right n with low | high
      · left; intro t same
        simp only [evalExpr, M.bind_apply, done t fun a ha => same a (List.mem_append_left _ ha),
          low t fun a ha => same a (List.mem_append_right _ ha)]
      · right; intro t same
        simp only [evalExpr, M.bind_apply, done t fun a ha => same a (List.mem_append_left _ ha),
          high t fun a ha => same a (List.mem_append_right _ ha), ok w hw]
        rfl
  | @conditional _ _ _ _ chosen _ _ _ _ _ _ truth _ test branch =>
    cases n with
    | zero => exact .inl fun _ _ => rfl
    | succ n =>
      rcases test n with low | done
      · left; intro t same
        simp only [evalExpr, M.bind_apply, low t fun a ha => same a (List.mem_append_left _ ha)]
      rcases branch n with low | high
      · left; intro t same
        simp only [evalExpr, M.bind_apply, done t fun a ha => same a (List.mem_append_left _ ha), truth w hw]
        cases chosen <;> exact low t fun a ha => same a (List.mem_append_right _ ha)
      · right; intro t same
        simp only [evalExpr, M.bind_apply, done t fun a ha => same a (List.mem_append_left _ ha), truth w hw]
        cases chosen <;> exact high t fun a ha => same a (List.mem_append_right _ ha)

theorem rowRun {ps ready env x e kind w}
    (c : MachineIntrinsicBudget.Capture ps ready env x e kind) (hw : HostPromise.Worlds ps w)
    (i fuel : Nat) :
    let u : LinkedUnit := (i, .decl kind x e, env)
    let agrees := MachineProjection.Preserves (w := w) ready (c.dest :: c.source.cells)
    (∀ t, agrees t → unitStep fuel u t = .fuel) ∨
      (∀ t, agrees t → unitStep fuel u t = .ok .normal {t.assign c.dest c.source.value with region := 0}) := by
  dsimp only
  cases fuel with
  | zero => exact .inl fun _ _ => rfl
  | succ n =>
    rcases derivationRead c.source.derivation (HostPromise.intrinsics_worlds hw) n with short | done
    · left
      intro t same
      have low := short {t with region := i+1} fun a ha => same a (List.mem_cons_of_mem _ ha)
      cases kind <;> simp only [unitStep, LinkedUnit.id, LinkedUnit.env, runUnit, CoreJS.inRegion,
        execStmt, modifyState, M.bind_apply, low] <;> rfl
    right
    intro t same
    have ok := done {t with region := i+1} fun a ha => same a (List.mem_cons_of_mem _ ha)
    have bound := c.bound
    cases kind with
    | var =>
      obtain ⟨old, live⟩ := c.access.live rfl
      have active : ({t with region := i+1} : State w).cellAt c.dest = _ := (same _ (by simp)).trans live
      simp only [unitStep, LinkedUnit.id, LinkedUnit.env, runUnit, CoreJS.inRegion, execStmt,
        writeVar, bound, M.bind_apply, getState, modifyState, ok, active]
      rfl
    | let_ | «const» =>
      simp only [unitStep, LinkedUnit.id, LinkedUnit.env, runUnit, CoreJS.inRegion, execStmt,
        initVar, bound, M.bind_apply, modifyState, ok]
      rfl

/-- An independent row may be a call or a pure initializer. Either row
can exhaust first; only the success case needs commutative writes. -/
theorem swapWith {ps ready env x e kind w} (p : MachineIntrinsicBudget.Capture ps ready env x e kind)
    (hw : HostPromise.Worlds ps w) (j : Nat) (d : Display) (n : Nat)
    {a : LinkedUnit} {dst : Addr} {v : Val} {P : State w → Prop}
    (apart : dst ≠ p.dest) (free : dst ∉ p.source.cells)
    (run : (∀ t, P t → unitStep n a t = .fuel) ∨
      (∀ t, P t → unitStep n a t = .ok .normal {t.assign dst v with region := 0}))
    (start : P (linkState w d ready))
    (keep : P ({(linkState w d ready).assign p.dest p.source.value with region := 0})) :
    let b : LinkedUnit := (j, .decl kind x e, env)
    runUnits n [a,b] (linkState w d ready) = runUnits n [b,a] (linkState w d ready) := by
  intro b
  let s := linkState w d ready
  change P ({s.assign p.dest p.source.value with region := 0}) at keep
  have kept : MachineProjection.Preserves ready (p.dest :: p.source.cells)
      ({s.assign dst v with region := 0} : State w) := by
    have miss : dst ∉ p.dest :: p.source.cells := by simp [apart, free]
    exact fun c mem => s.cellAt_assign_other dst v c fun h => miss (h ▸ mem)
  dsimp only [b]
  change runUnits n _ s = runUnits n _ s
  rcases run with low | ok <;> rcases rowRun p hw j n with miss | done
  · simp only [runUnits_cons_apply, low s start, miss s (fun _ _ => rfl)]
  · simp only [runUnits_cons_apply, low s start, done s (fun _ _ => rfl), low _ keep]
  · simp only [runUnits_cons_apply, miss s (fun _ _ => rfl), ok s start, miss _ kept]
  · simp only [runUnits_cons_apply, ok s start, done s (fun _ _ => rfl), done _ kept, ok _ keep]
    simpa only [State.assign] using congrArg (fun t : State w => runUnits n [] {t with region := 0})
      (s.assign_comm dst p.dest v p.source.value apart)

theorem firstRuns {ps : List HostPromise} {ready : State World.probe} {a b : LinkedUnit}
    (first : MachineCapture.First ps ready a b) :
    ExactProjectedSwap.RunsFor (HostPromise.Worlds ps) ready [a,b] [b,a] := by
  cases first with
  | @read i j env scope x y kind other e rhs c p apart left right =>
    intro w hw d n
    refine swapWith p hw j d n apart right (rowRun c hw i n) (fun _ _ => rfl) ?_
    have miss : p.dest ∉ c.dest :: c.source.cells := by simp [Ne.symm apart, left]
    exact fun a mem => (linkState w d ready).cellAt_assign_other _ _ a fun h => miss (h ▸ mem)

theorem walkRuns {ready pre us vs} (walk : MachineCapture.Walk ps us vs ready pre) :
    ExactProjectedSwap.RunsFor (HostPromise.Worlds ps) ready (pre ++ us) (pre ++ vs) := by
  intro w hw d n
  induction walk with
  | swap tail =>
    obtain ⟨a,b,rfl,first,same⟩ := tail.rows
    simp only [List.nil_append]
    rw [← runUnits_same n same]
    exact firstRuns first w hw d n
  | @step s env x e kind i pre row _ ih =>
    rcases StableRead.rowRun row hw i n with low | done
    · simp only [List.cons_append, runUnits_cons_apply, low (linkState w d s) (fun _ _ => rfl)]
    · simp only [List.cons_append, runUnits_cons_apply, done (linkState w d s) (fun _ _ => rfl)]
      exact ih

private theorem Step.runs {ps ready us vs} (step : Step ps ready us vs) :
    ExactProjectedSwap.RunsFor (HostPromise.Worlds ps) ready us vs := by
  cases step with
  | exactRuns h => exact h
  | batch checked | single checked | constant checked | partner checked => exact fun w _ => checked.runs w
  | aliases pre cert => exact fun w _ => cert.runs pre w
  | append cert => exact fun w _ => ExactProjectedSwap.certReplay cert w
  | lexical a b left right safe prefixRun live =>
    exact fun w _ => LexicalExchange.runs (LexicalExchange.ofWrite a left)
      (LexicalExchange.ofWrite b right) safe prefixRun live w
  | capture walk => exact walkRuns walk

theorem Replay.runs {ps ready a b} (checked : Replay ps ready a b) :
    ExactProjectedSwap.RunsFor (HostPromise.Worlds ps) ready a b := by
  cases checked with
  | raw trace => exact ExactProjectedSwap.TraceFor.runs (trace.map Step.runs)
  | projected saved =>
    obtain ⟨_, _, left, right, middle⟩ := saved
    intro w hw d n
    rw [rowsRun left hw n, rowsRun right hw n]
    exact ExactProjectedSwap.TraceFor.runs (middle.map Step.runs) w hw d n

end EsmSplit.Approaches.Operations.StableRead

end
