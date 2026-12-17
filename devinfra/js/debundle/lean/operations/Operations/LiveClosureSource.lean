module

public import Operations.InputSlices
public import EsmSplit.CoreJS.EvalFuel
public import EsmSplit.CoreJS.InvocationFrame
public import EsmSplit.CoreJS.Split
public import EsmSplit.CoreJS.SuspendingFuel

public section

namespace EsmSplit.Approaches.Operations.LiveClosureSource

open CoreJS ModuleFiles

variable {plan : CallableReceiver.Plan} {tree : Readback}

/-- The only view usable by the dispatcher carries the entire bounded
input projection and its physical verification, including final display. -/
structure View (plan : CallableReceiver.Plan) (tree : Readback) where
  input : InputSlices plan plan.final.startupDisplay
  gate : CallablePromotion.ForView InputSlices.required plan tree input.entries

def check (p : CallableReceiver.Plan) (tree : Readback) : Except String (View p tree) := do
  let some input := InputSlices.derive? p | throw "no authenticated input slices"
  let ⟨gate⟩ ← InputSlices.checkRequired p tree input.entries
  return ⟨input, gate⟩

theorem View.coverage (v : View plan tree) :
    v.input.entries ≠ [] ∧ v.input.entries = InputSliceCheck.projection plan ∧
    CallablePromotion.Bounded v.input.entries ∧
    ∀ e ∈ InputSliceCheck.projection plan, CallablePromotion.Valid plan tree v.gate.physical e := by
  obtain ⟨nonempty, whole, valid⟩ := InputSlices.coverage v.gate
  exact ⟨nonempty, whole, v.gate.bounded, valid⟩

private def authentic (o : Obj) : Bool :=
  match o.code with
  | some (.host name) => name == IntrinsicName.functionPrototypeToString
  | _ => false

private def site? (o : Obj) : Option (Nat × Nat) := do
  let some (.closure f _ _) := o.code | none
  if f.kind = .normal then f.sourceSite else none

private def current {W : World} : M W Display := fun s => .ok s.display s

/-- [Function.prototype.toString](https://tc39.es/ecma262/#sec-function.prototype.tostring)
for a verified ordinary closure only. This read is after evaluation of the
receiver, method and arguments. No conversion to a host handle occurs. -/
def read {W : World} (view : View plan tree) (addr : Addr) : M W Val := do
  if (← current) != plan.final.startupDisplay then unknown "stale callable display"
  else if authentic (← getNonProxyObj functionToString) then
    let receiver ← getNonProxyObj addr
    let some text := (site? receiver).bind (fun key => view.input.entries.lookup key) |
      unknown "unverified ordinary callable source"
    return .str text
  else unknown "unverified Function.prototype.toString"

/-- Opt in only at an actual call of the intrinsic object. An override
uses the ordinary machine call even under the same property key. -/
@[expose] def dispatchWith {W : World} (view : View plan tree) (fuel : Nat) : Call W :=
  fun callee this args =>
    match fuel, callee, this with
    | _ + 1, .obj a, .obj addr =>
      if a = functionToString then read view addr else Machine.call fuel callee this args
    | _, _, _ => Machine.call fuel callee this args

abbrev dispatch (view : View plan tree) (fuel : Nat) : Call World.probe :=
  dispatchWith view fuel

variable (view : View plan tree)

/-- Every successful intrinsic answer came from the current method and receiver,
and returns both the exact authenticated text and the unmodified dispatch state. -/
theorem dispatch_exact {n addr args s v t}
    (ok : dispatch view (n + 1) (.obj functionToString) (.obj addr) args s = .ok v t) :
    t = s ∧ ∃ method receiver f closed fields, ∃ (k : Nat × Nat)
      (e : CallableSource.Evidence plan.input plan.initial plan.final tree k.1 k.2),
      s.objAt functionToString = some method ∧ method.proxy = none ∧
      method.code = some (.host IntrinsicName.functionPrototypeToString) ∧
      s.objAt addr = some receiver ∧ receiver.proxy = none ∧
      receiver.code = some (.closure f closed fields) ∧ f.kind = .normal ∧
      f.sourceSite = some k ∧ view.input.entries.lookup k = some e.text ∧ v = .str e.text := by
  simp only [dispatch, dispatchWith, ↓reduceIte, read] at ok
  obtain ⟨d, s₀, hd, afterDisplay⟩ := bind_ok ok
  cases hd
  clear ok
  split at afterDisplay
  · contradiction
  obtain ⟨method, s₁, hm, afterMethod⟩ := bind_ok afterDisplay
  clear afterDisplay
  obtain ⟨found, plain, same⟩ := getNonProxyObj_ok hm
  subst s₁
  have auth : method.code = some (.host IntrinsicName.functionPrototypeToString) := by
    cases h : method.code with
    | none => simp [authentic, h, unknown] at afterMethod
    | some code =>
      cases code <;> try simp [authentic, h, unknown] at afterMethod
      case host name =>
        by_cases he : name = IntrinsicName.functionPrototypeToString
        · rw [he]
        · simp [he, unknown] at afterMethod
  simp only [authentic, auth, beq_self_eq_true, ↓reduceIte] at afterMethod
  obtain ⟨receiver, s₂, hr, result⟩ := bind_ok afterMethod
  clear afterMethod
  obtain ⟨atAddr, ordinary, same⟩ := getNonProxyObj_ok hr
  subst s₂
  cases key : site? receiver with
  | none => simp [key, unknown] at result
  | some k =>
    cases row : view.input.entries.lookup k with
    | none => simp [key, row, unknown] at result
    | some text =>
      obtain ⟨src, dst, located, before, after⟩ :=
        view.gate.toChecked.exact (unit := k.1) (part := k.2) (lookup_mem row)
      let e : CallableSource.Evidence plan.input plan.initial plan.final tree k.1 k.2 :=
        ⟨view.gate.physical.toChecked, src, dst, located, text, before, after⟩
      simp [key, row, pure] at result
      cases h : receiver.code with
      | none => simp [site?, h] at key
      | some code =>
        cases code <;> simp [site?, h] at key
        case closure f closed fields =>
          exact ⟨result.2.symm, method, receiver, f, closed, fields, k, e, found, plain, auth, atAddr,
            ordinary, h, key.1, key.2, row, result.1.symm⟩

theorem read_frame {W : World} {G r R cells A addr} (away : Away r R A)
    (hc : SafeVal A (.obj functionToString)) (ht : SafeVal A (.obj addr)) :
    ReachFrame G r R cells A (SafeVal A) (read view addr : M W Val) := by
  unfold read
  have display : ReachFrame G r R cells A (fun _ => True) (current (W := W)) :=
    ⟨fun _ _ _ _ _ => rfl, fun s _ _ => Preserves.refl r R s, fun _ hs _ => ⟨trivial, hs⟩⟩
  apply display.bind
  intro d _
  split
  · exact reachFrame_unknown _ _ _ _ _ _
  apply (reachFrame_getNonProxyObj away (safeVal_obj.mp hc)).bind
  intro method _
  split
  case isFalse => exact reachFrame_unknown _ _ _ _ _ _
  apply (reachFrame_getNonProxyObj away (safeVal_obj.mp ht)).bind
  intro receiver _
  split
  · exact reachFrame_pure _ _ _ _ _ (fun _ h => by cases h)
  · exact reachFrame_unknown _ _ _ _ _ _

theorem dispatch_frame {G r R cells A n} (away : Away r R A)
    (base : CallFramed G r R cells A (Machine.call n : Call World.probe)) :
    CallFramed G r R cells A (dispatch view n) := by
  intro callee this args hc ht ha
  have original := base callee this args hc ht ha
  cases n <;> cases callee <;> cases this <;> try exact original
  rename_i n a addr
  simp only [dispatch, dispatchWith]
  split
  · subst a
    exact read_frame view away hc ht
  · exact original

theorem dispatch_le {n m : Nat} (le : n ≤ m) :
    Call.le (dispatch view n) (dispatch view m) := by
  intro callee this args
  have original := (Machine.Suspending.mono (W := World.probe) n m le).call callee this args
  cases n with
  | zero => exact M.le_outOfFuel _
  | succ n =>
    cases m with
    | zero => omega
    | succ m =>
      cases callee <;> cases this <;> try exact original
      simp only [dispatch, dispatchWith]
      split <;> first | exact M.le_refl _ | exact original

/-- Pin the live call to the final display. The key comes from the ordinary
closure at the current receiver, never from an external source request. -/
theorem View.installed_exact {p : CallableReceiver.Plan} (j : View p tree) {n addr args fuel v t} {program : Program}
    (r : CallableReceiver.Run program p.final.startupDisplay fuel)
    (side : program = p.initial.installed ∨ program = p.final.layout.installed)
    (shown : r.state.display = p.final.startupDisplay)
    (ok : LiveClosureSource.dispatch j (n + 1) (.obj functionToString) (.obj addr) args r.state = .ok v t) :
    Machine.runProgram World.probe p.final.startupDisplay fuel program = .ok () t ∧
    (program = p.initial.installed ∨
      reinstall (GraphRealization.decode p.input p.final tree) p.final.templates =
        .ok program) ∧
    t = r.state ∧ t.display = p.final.startupDisplay ∧
    ∃ method receiver f closed fields k text,
      r.state.objAt functionToString = some method ∧ method.proxy = none ∧
      method.code = some (.host IntrinsicName.functionPrototypeToString) ∧
      r.state.objAt addr = some receiver ∧ receiver.proxy = none ∧
      receiver.code = some (.closure f closed fields) ∧ f.kind = .normal ∧
      f.sourceSite = some k ∧ (k, text) ∈ j.input.entries ∧ v = .str text ∧
      (∃ unit raw, p.initial.locateUnitSource (.ofNat k.1) = .ok unit ∧
        p.final.locateUnit (.ofNat k.1) = some (unit.module, unit.ordinal) ∧
        (unit.module, raw) ∈ p.sources ∧ CallableSource.raw? ⟨raw, unit.node⟩ k.1 k.2 = some text) ∧
      (∃ src dst, CallableSource.locations? p.input p.initial p.final tree k.1 = some (src, dst) ∧
        CallableSource.raw? src k.1 k.2 = some text ∧ CallableSource.raw? dst k.1 k.2 = some text) := by
  obtain ⟨same, method, receiver, f, closed, fields, k, e, hm, mp, mc, hr, rp, rc, kind, site, row, result⟩ :=
    LiveClosureSource.dispatch_exact j ok
  have member : (k, e.text) ∈ j.input.entries := lookup_mem row
  refine ⟨by rw [same]; exact r.normal, ?_, same, by rw [same, shown], method, receiver, f, closed, fields, k, e.text, hm, mp, mc, hr, rp, rc,
    kind, site, member, result, j.input.exact member, j.gate.toChecked.exact member⟩
  rcases side with initial | final
  · exact Or.inl initial
  · exact Or.inr (final.symm ▸ j.gate.toChecked.installed)

/-- At the actual call boundary the ordinary receiver selects exactly one
lookup. A missing row is an uncatchable stop, even if the function runs. -/
theorem dispatch_lookup {s : State World.probe} {method addr receiver f closed fields key}
    (shown : s.display = plan.final.startupDisplay)
    (found : s.objAt functionToString = some method) (plain : method.proxy = none)
    (code : method.code = some (.host IntrinsicName.functionPrototypeToString))
    (live : s.objAt addr = some receiver) (ordinary : receiver.proxy = none)
    (closure : receiver.code = some (.closure f closed fields))
    (kind : f.kind = .normal) (site : f.sourceSite = some key) (n : Nat) (args : List Val) :
    dispatch view (n + 1) (.obj functionToString) (.obj addr) args s =
      match view.input.entries.lookup key with
      | some text => .ok (.str text) s
      | none => .unknown (.model "unverified ordinary callable source") s := by
  cases row : view.input.entries.lookup key <;>
    simp [dispatch, dispatchWith, read, current, shown, getNonProxyObj, M.bind_apply, found, plain, authentic, code,
      live, ordinary, site?, closure, kind, site, row, pure, unknown]

/-- A call at the root of an expression. Reuse ordinary subexpression
evaluation, getter dispatch, and argument order even in recursive use. -/
@[expose] def callSite {W : World} (call : Call W) (n : Nat) (env : Env) : Expr → M W Val
  | .call f args => directExprCall call (evalExpr n env f) (evalArgs n env args)
  | .callMethod o k args => do
    let base ← evalExpr n env o
    let key ← evalExpr n env k
    let callee ← getProp (callFn n) base key
    call callee base (← evalArgs n env args)
  | e => evalExpr (n + 1) env e

theorem callSite_stock {W : World} (n : Nat) (env : Env) (e : Expr) :
    callSite (W := W) (callFn n) n env e = evalExpr (n + 1) env e := by
  cases e <;> rfl

/-- Extend only the final call in a top-level const initializer. -/
@[expose] def rhs {W : World} (call : Nat → Call W) : Nat → Env → Expr → M W Val
  | n + 1, env, e => callSite (call n) n env e
  | 0, env, e => evalExpr 0 env e

@[expose] def step {W : World} (call : Nat → Call W) : Nat → Env → CoreJS.Stmt → M W Flow
  | n + 1, env, .decl .const name e => do
    initVar env name (← rhs call n env e)
    pure .normal
  | n, env, stmt => execStmt n env stmt

@[expose] def units {W : World} (call : Nat → Call W) (fuel : Nat) : List LinkedUnit → M W Unit
  | [] => pure ()
  | (id, stmt, env) :: rest => do
    let _ ← inRegion id (step call fuel env stmt)
    units call fuel rest

@[expose] def run {W : World} (call : Nat → Call W) (display : Display) (n : Nat) (p : Program) :
    Res W Unit :=
  (do units call n (unitsOf (← link p))) (initialState W p.regions display)

/-- Substituting the stock dispatcher recovers the ordinary evaluator at
every fuel, including throws, model stops and resource exhaustion. -/
theorem run_stock (W : World) (display : Display) (n : Nat) (p : Program) :
    run callFn display n p = runProgram W display n p := by
  have hr : rhs (W := W) callFn = evalExpr := by
    funext fuel env e
    cases fuel <;> cases e <;> rfl
  have hs : step (W := W) callFn = execStmt := by
    funext fuel env stmt
    cases fuel <;> cases stmt <;> try rfl
    case decl k x e =>
      cases k <;> simp only [step, hr, execStmt]
  have hu : units (W := W) callFn n = runUnits n := by
    funext us
    induction us with
    | nil => rfl
    | cons u us ih =>
      obtain ⟨id, stmt, env⟩ := u
      simp only [units, runUnits, runUnit, hs, ih]
  simp only [run, hu, runProgram]

/-- The opt-in runner is paired: both programs get the same authenticated
view and final presentation. The second must come from physical readback. -/
def replay (n : Nat) (invoke : View plan tree → Nat → Call World.probe := dispatch) : Except String (Res World.probe Unit × Res World.probe Unit) := do
  let candidate ← reinstall (GraphRealization.decode plan.input plan.final tree) plan.final.templates
  let start := run (invoke view) plan.final.startupDisplay n
  return (start plan.initial.installed, start candidate)

theorem replay_installed (n : Nat) (invoke : View plan tree → Nat → Call World.probe := dispatch) :
    replay view n invoke =
      .ok (run (invoke view) plan.final.startupDisplay n plan.initial.installed,
           run (invoke view) plan.final.startupDisplay n plan.final.layout.installed) := by
  unfold replay
  rw [view.gate.physical.installed]
  rfl

end EsmSplit.Approaches.Operations.LiveClosureSource

end
