module

public import Operations.GraphTrace
public import Operations.HostIsolation
public import Operations.RegistrationFrame
public import EsmSplit.CoreJS.CellFootprint
public import EsmSplit.CoreJS.InteractionLaws
public import EsmSplit.CoreJS.OpenCall
public import EsmSplit.CoreJS.PrivateCall

@[expose] public section

/-! One open request after an ordinary, possibly effectful prefix. The two
linked programs exchange a private boolean initializer and a terminal
direct call. The prefix runs in the supplied world; only the last call
admits arbitrary primitive replies and updates to the host's own state. -/

namespace EsmSplit.Approaches.Operations.HostExchange

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink CoreJS.Interaction

variable {p q : Program} {w : World} {d : Display} {n : Nat}

theorem literal {env : Env} {x : Name} {cell : Addr}
    (link : env.vars.lookup x = some cell) (id n : Nat) (b : Bool) (s : State w) :
    DirectCallSchedule.run callFn (n+4) [(id, .decl .const x (.bool b), env)] s =
      .ok () { s.assign cell (.bool b) with region := 0 } := by
  rw [DirectCallSchedule.run_callFn]
  have val : evalExpr (W := w) (n+3) env (.bool b) = pure (.bool b) := rfl
  simp only [runUnits, runUnit, CoreJS.inRegion, execStmt, val, pure_bind, initVar, link]
  rfl

/-- Both continuations come from the installed programs. The target still
has to run the initializer after a normal reply. -/
structure Window (p q : Program) (w : World) (d : Display) (n : Nat) where
  site : TerminalCall
  operation : String
  host : site.callee = .host operation
  pivot : LinkedUnit
  cell : Addr
  flag : Bool
  distinct : cell ≠ site.result
  state : State w
  pending : state.cellAt cell = some ⟨none, false⟩
  write : ∀ s : State w, DirectCallSchedule.run callFn (n+4) [pivot] s =
    .ok () { s.assign cell (.bool flag) with region := 0 }
  early : Reaches p d callFn (n+2) site.id (site.withRest callFn n [])
    (state.assign cell (.bool flag))
  late : Reaches q d callFn (n+2) site.id (site.withRest callFn n [pivot]) state
  entries : List (Name × Addr)
  publicCells : exports w p = some entries
  sameExports : SameExports p q

theorem hit {before : CheckedLink p w d} {pre rest : List LinkedUnit}
    {call : LinkedUnit} {s : State w} {site : TerminalCall}
    (root : before.ready.region = 0) (shape : executableUnits before = pre ++ call :: rest)
    (ran : DirectCallSchedule.run callFn (n+4) pre before.ready = .ok () s)
    (resolved : directInitializer? s call = some site) :
    Reaches p d callFn (n+2) site.id (site.withRest callFn n rest)
      { s with region := site.id + 1 } := by
  obtain ⟨env, x, f, arg, form, cut⟩ := suspend_checked ran resolved rest
  exact ⟨before, pre, env, x, .var f, [.var arg], rest, root, by subst call; exact shape, cut⟩

/-- Compare the entire captured schedules, including the prefix, then
execute their common prefix once. Resolve the callee and its argument
independently, before and after the write. -/
def locate (p q : Program) (w : World) (d : Display) (n count : Nat) :
    Except String (Window p q w d n) := do
  let ⟨a, b, same, root, pre, id, x, env, flag, cell, link, call, before, after,
    entries, exported, sameExports⟩ ← checkSwap p q w d count
  let pivot : LinkedUnit := (id, .decl .const x (.bool flag), env)
  match ran : DirectCallSchedule.run callFn (n+4) pre a.ready with
  | .ok () s =>
    let early := { s.assign cell (.bool flag) with region := 0 }
    match lateSite : directInitializer? s call, earlySite : directInitializer? early call with
    | some site, some other =>
      let .isTrue eq := (inferInstance : Decidable (site.id = other.id ∧ site.callee = other.callee ∧
        site.argument = other.argument ∧ site.result = other.result)) | throw "different request"
      have identical : other = site := by
        symm
        cases site; cases other
        rw [TerminalCall.mk.injEq]; exact eq
      match host : site.callee with
      | .host op =>
        let .isTrue distinct := (inferInstance : Decidable (cell ≠ site.result)) | throw "same cell"
        let some ⟨pending⟩ := SyntaxMatch.scalarEq (s.cellAt cell) (some ⟨none, false⟩)
          | throw "already initialized"
        have wrote : DirectCallSchedule.run callFn (n+4) (pre ++ [pivot]) a.ready = .ok () early := by
          rw [run_append, M.bind_apply, ran]
          exact literal link id n flag s
        return ⟨site, op, host, pivot, cell, flag, distinct, { s with region := site.id + 1 }, pending,
          literal link id n flag, hit root before wrote (earlySite.trans (congrArg some identical)),
          hit (same ▸ root) after (same ▸ ran) lateSite, entries, exported, sameExports⟩
      | _ => throw "not a host call"
    | _, _ => throw "unresolved direct call"
  | _ => throw "incomplete prefix"

structure Certificate (p q : Program) (w : World) (d : Display) (n : Nat)
    extends Window p q w d n where
  safe : Isolation state cell entries site.callee site.argument

def check (p q : Program) (w : World) (d : Display) (n count : Nat) :
    Except String (Certificate p q w d n) := do
  let a ← locate p q w d n count
  let ⟨safe⟩ ← checkIsolation a.state a.cell a.entries a.site.callee a.site.argument
  return ⟨a, safe⟩

abbrev Answer (w : World) := w.σ × Except Primitive Primitive

def respond (r : Answer w) : M w Val := fun s =>
  match r.2 with
  | .ok v => .ok v.val (update s r.1)
  | .error e => .throw e.val (update s r.1)

namespace Certificate

variable (c : Certificate p q w d n)

def left (r : Answer w) : Res w Unit :=
  (c.site.withRest callFn n []).invoke (fun _ _ _ => respond r)
    (c.state.assign c.cell (.bool c.flag))

def right (r : Answer w) : Res w Unit :=
  (c.site.withRest callFn n [c.pivot]).invoke (fun _ _ _ => respond r) c.state

theorem returns (next : w.σ) (v : Primitive) :
    ∃ t, c.left (next, .ok v) = .ok () t ∧ c.right (next, .ok v) = .ok () t := by
  let s := update c.state next
  refine ⟨{ (s.assign c.site.result v.val).assign c.cell (.bool c.flag) with region := 0 }, ?_, ?_⟩
  · change Res.ok () { (s.assign c.cell (.bool c.flag)).assign c.site.result v.val with region := 0 } = _
    rw [State.assign_comm _ _ _ _ _ c.distinct]
  · exact c.write { s.assign c.site.result v.val with region := 0 }

theorem matched (r : Answer w) :
    RegistrationFrame.Matched c.cell (.bool c.flag) (c.left r) (c.right r) := by
  obtain ⟨next, e | v⟩ := r
  · exact Or.inr ⟨(fun _ h => by cases h), rfl⟩
  · obtain ⟨_, l, r⟩ := c.returns next v
    exact Or.inl (l.trans r.symm)

end Certificate

abbrev Event := Val × Val × List Val

def contract (w : World) : Contract Event (Answer w) Unit where
  admits := fun _ _ => True
  resultRoots := fun _ => []

namespace Certificate

variable (c : Certificate p q w d n)

def step (s : State w) (finish : Answer w → Res w Unit) :
    Option (Answer w) → Step w (Option (Answer w)) Event (Answer w) Unit
  | none => .ask (c.site.callee, .undef, [c.site.argument])
      [c.site.callee, .undef, c.site.argument] s (fun r => some (some r))
  | some r => .finish (finish r)

abbrev source := c.step (c.state.assign c.cell (.bool c.flag)) c.left
abbrev target := c.step c.state c.right

theorem equivalent : Equivalent (contract w) c.source c.target none none := by
  apply Equivalent.ask (e := (c.site.callee, .undef, [c.site.argument]))
    (roots := [c.site.callee, .undef, c.site.argument])
    (s := c.state.assign c.cell (.bool c.flag)) (t := c.state) (f := fun r => some (some r)) (g := fun r => some (some r))
    rfl rfl
  · exact (c.safe.frame c.flag c.state.world.state).visible fun v _ => outsideVal _ v
  · exact ⟨(c.state.world.state, .ok .undef), trivial⟩
  · rintro ⟨next, e | v⟩ _
    · refine ⟨_, _, rfl, rfl, Equivalent.of_layer ?_⟩
      have user : e.val.engineError = false := by cases e <;> rfl
      exact .raised user ((c.safe.frame c.flag next).visible fun v _ => outsideVal _ v)
    · refine ⟨_, _, rfl, rfl, Equivalent.of_layer ?_⟩
      obtain ⟨t, l, r⟩ := c.returns next v
      simp only [source, target, step, l, r]
      exact .ok (.refl _ _)

/-- The abrupt branch really does leave different binding records. -/
theorem stranded (next : w.σ) (e : Primitive) :
    ∃ s t, c.left (next, .error e) = .throw e.val s ∧ c.right (next, .error e) = .throw e.val t ∧
      s.cellAt c.cell = some ⟨some (.bool c.flag), false⟩ ∧ t.cellAt c.cell = some ⟨none, false⟩ ∧
      Visible [e.val] s t := by
  refine ⟨update (c.state.assign c.cell (.bool c.flag)) next, update c.state next,
    rfl, rfl, ?_, c.pending, (c.safe.frame c.flag next).visible fun v _ => outsideVal _ v⟩
  change (c.state.assign c.cell (.bool c.flag)).cellAt c.cell = _
  rw [State.cellAt_assign_self, c.pending]
  rfl

end Certificate

/-- One concrete handler premise suffices. The evaluator's private-row
theorem transfers the reply from the pending side to the initialized
side, including the handler's update to the world. -/
theorem Certificate.realize (c : Certificate p q w d n) (r : Answer w)
    (reply : callFn (n+2) c.site.callee .undef [c.site.argument] c.state = respond r c.state) :
    runProgram w d (n+4) p = c.left r ∧ runProgram w d (n+4) q = c.right r := by
  have isolated := c.safe.isolated
  simp only [CallIsolation.isolated, Bool.and_eq_true] at isolated
  have closed : Access [] (PrivateCall.Visible c.cell.region) c.state :=
    accessOk_outsideRegion isolated.1.1.2
  have safe (next : w.σ) : Access [] (PrivateCall.Visible c.cell.region) (update c.state next) :=
    closed.world (update c.state next).world closed.handed
  have both := PrivateCall.replies (c := c.site.pending) c.safe.isolated (.bool c.flag) (n+2)
  have other : callFn (n+2) c.site.callee .undef [c.site.argument]
      (c.state.assign c.cell (.bool c.flag)) = respond r (c.state.assign c.cell (.bool c.flag)) := by
    obtain ⟨next, e | v⟩ := r
    · exact (both.2 e.val _).mpr ⟨_, reply, rfl, rfl, by cases e <;> simp [SafeVal, Primitive.val, Val.nodes],
        safe next⟩
    · exact (both.1 v.val _).mpr ⟨_, reply, rfl, rfl, by cases v <;> simp [SafeVal, Primitive.val, Val.nodes],
        safe next⟩
  rw [c.early.runProgram, c.late.runProgram]
  simp only [Certificate.left, Certificate.right, OpenCall.invoke, M.bind_apply,
    TerminalCall.withRest, reply, other, and_self]

/-- Check the proposed program *after* installation in the source's
template registry. This is an interaction proof, not an all-outcomes
layout or a normal startup certificate. -/
structure Installed (state : GraphState) (candidate : Program) (w : World) (n : Nat) where
  output : Program
  installed : LinkedInput.installTemplates candidate state.templates = .ok output
  proof : Certificate state.installed output w state.startupDisplay n

def checkInstalled (state : GraphState) (candidate : Program) (w : World) (n count : Nat) :
    Except String (Installed state candidate w n) := do
  match installed : LinkedInput.installTemplates candidate state.templates with
  | .error why => throw why
  | .ok output =>
    let proof ← check state.installed output w state.startupDisplay n count
    return ⟨output, installed, proof⟩

theorem Installed.equivalent {state : GraphState} {candidate output : Program}
    (c : Installed state candidate w n)
    (actual : LinkedInput.installTemplates candidate state.templates = .ok output) :
    ∃ proof : Certificate state.installed output w state.startupDisplay n,
      Equivalent (contract w) proof.source proof.target none none ∧
      Equivalent (contract w) proof.target proof.source none none := by
  rw [Except.ok.inj (actual.symm.trans c.installed)]
  exact ⟨c.proof, c.proof.equivalent, c.proof.equivalent.symm⟩

end EsmSplit.Approaches.Operations.HostExchange

end
