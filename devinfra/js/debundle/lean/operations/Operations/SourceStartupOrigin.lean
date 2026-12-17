module

public import Operations.RecursiveAllocation
public import Operations.SourceLinkOrigin
public import Operations.SourceReadFrame
public import Operations.SourceCallFrame
public import Operations.SourceMethod

@[expose] public section

namespace EsmSplit.Approaches.Operations.SourceStartupOrigin

open CoreJS ModuleFiles SourceAllocation SourceLinkOrigin LiveClosureSource

variable {p : CallableReceiver.Plan} {tree : Readback} {c : SourceReplayWorld.Certified p tree}
    {origin : Origin c} {program : Program}

abbrev invoke (c : SourceReplayWorld.Certified p tree) : Nat → Call World.probe :=
  RecursiveSource.call (some c.view)

/-- A position in the actual linked schedule, with the state reached before it. -/
structure Position (c : SourceReplayWorld.Certified p tree) (n : Nat)
    (xs : List LinkedUnit) (s : S) where
  pre : List LinkedUnit
  id : Nat
  stmt : CoreJS.Stmt
  env : Env
  rest : List LinkedUnit
  before : S
  schedule : xs = pre ++ (id, stmt, env) :: rest
  reached : units (invoke c) n pre s = .ok () before

def reached? (c : SourceReplayWorld.Certified p tree) (n : Nat) (s : S) (pre : List LinkedUnit) :
    Option {t // units (invoke c) n pre s = .ok () t} :=
  match units (invoke c) n pre s with
  | .ok () t => some ⟨t, rfl⟩
  | _ => none

/-- The prefix checker supplies the reached state and any facts needed at that position. -/
def positionWith? {P : Nat → Env → S → Prop} (c : SourceReplayWorld.Certified p tree)
    (n : Nat) (xs : List LinkedUnit) (s : S) (unit : Nat)
    (check : ∀ id env pre, Option {t // units (invoke c) n pre s = .ok () t ∧ P id env t}) :
    Option {r : Position c n xs s // P r.id r.env r.before} := do
  let i := xs.findIdx (·.id == unit)
  match cut : xs.drop i with
  | [] => none
  | (id, stmt, env) :: rest =>
    guard (id == unit)
    let ⟨before, ran, ok⟩ ← check id env (xs.take i)
    return ⟨⟨xs.take i, id, stmt, env, rest, before, by rw [← cut, List.take_append_drop], ran⟩, ok⟩

def position? (c : SourceReplayWorld.Certified p tree) (n : Nat) (xs : List LinkedUnit)
    (s : S) (unit : Nat) : Option (Position c n xs s) := do
  let ⟨pos, _⟩ ← positionWith? (P := fun _ _ _ => True) c n xs s unit fun _ _ pre => do
    let ⟨t, ran⟩ ← reached? c n s pre
    return ⟨t, ran, trivial⟩
  return pos

variable {n : Nat} {xs : List LinkedUnit} {s : S}

def Position.inside (u : Position c n xs s) : S := { u.before with region := u.id + 1 }

theorem Position.resume (u : Position c n xs s) {after : S}
    (stepOk : inRegion u.id (step (invoke c) n u.env u.stmt) u.before = .ok .normal after) :
    units (invoke c) n xs s = units (invoke c) n u.rest after := by
  refine (congrArg (fun us => units (invoke c) n us s) u.schedule).trans ?_
  have append (as bs : List LinkedUnit) : units (invoke c) n (as ++ bs) =
      (units (invoke c) n as >>= fun _ => units (invoke c) n bs) := by
    induction as with
    | nil => simp [units]
    | cons a _ ih =>
      obtain ⟨_, _, _⟩ := a
      simp only [List.cons_append, units, ih, bind_assoc]
  rw [append, M.bind_apply, u.reached]
  simp only [units, M.bind_apply, stepOk]

def init (name : Name) (arg : Float) : Expr := .call (.var name) [.num arg]

structure Startup (h : Hoist origin program) (k : Nat) where
  make : Position c (k + 6) (unitsOf h.linked.linked) h.linked.ready
  factory : Name
  readerName : Name
  arg : Float
  creation : make.stmt = .decl .const readerName (init factory arg)
  resolved : Resolved h make.inside make.env factory
  allocation : Allocation origin make.inside h.fn (.num arg)
  saved : S
  initialized : initVar make.env readerName (.obj allocation.addr) allocation.state = .ok () saved
  read : Position c (k + 6) make.rest { saved with region := 0 }
  result : Name
  source : read.stmt = .decl .const result (SourceMethod.expression readerName)
  receiver : readVar read.env readerName read.inside = .ok (.obj allocation.addr) read.inside
  method : getProp (callFn (k + 4)) (.obj allocation.addr) (.str "toString") read.inside =
    .ok (.obj functionToString) read.inside
  live : Live read.inside allocation.addr allocation.env origin.d.child
  machineCapture : Machine.call (k + 7) (.obj allocation.addr) .undef [] read.inside =
    .ok (.num arg) read.inside
  presented : LiveClosureSource.dispatch c.view (k + 4) (.obj functionToString) (.obj allocation.addr) [] read.inside =
    .ok (.str origin.text) read.inside

  stored : ∃ after, initVar read.env result (.str origin.text) read.inside = .ok () after

variable {h : Hoist origin program} {k : Nat}

theorem Startup.machineRead (r : Startup h k) :
    r.allocation.readBoth k r.read.inside = .ok (.num r.arg, .str origin.text) r.read.inside :=
  r.allocation.readBoth_ok r.machineCapture r.presented

theorem Startup.capture (r : Startup h k) :
    callFn (k + 7) (.obj r.allocation.addr) .undef [] r.read.inside =
      .ok (.num r.arg) r.read.inside :=
  (r.live.transfer k (k + 3)).symm.trans r.machineCapture

theorem Startup.intrinsic (r : Startup h k) :
    invoke c (k + 4) (.obj functionToString) (.obj r.allocation.addr) [] r.read.inside =
      .ok (.str origin.text) r.read.inside := by
  unfold invoke
  rw [RecursiveSource.intrinsic]
  exact r.presented

/-- Factory entry already witnesses the returned closure and its store.
At every supported budget the recursive call reaches that same expression. -/
theorem Startup.dispatched (r : Startup h k) :
    invoke c (k + 4) (.obj h.fn) .undef [.num r.arg] r.make.inside =
      .ok (.obj r.allocation.addr) r.allocation.state :=
  r.allocation.dispatched (some c.view) k

theorem Startup.created (r : Startup h k) :
    inRegion r.make.id (step (invoke c) (k + 6) r.make.env r.make.stmt) r.make.before =
      .ok .normal { r.saved with region := 0 } := by
  have callee := r.resolved.callee
  have ran := r.dispatched
  unfold Position.inside at callee ran
  rw [r.creation]
  have args : evalArgs (W := World.probe) (k + 4) r.make.env [.num r.arg] = pure [.num r.arg] := rfl
  simp only [inRegion, modifyState, step, rhs, init, callSite, directExprCall, evalExpr,
    args, pure_bind, M.bind_apply, callee, ran, r.initialized]
  try rfl

theorem Startup.sourceValue (r : Startup h k) :
    rhs (invoke c) (k + 5) r.read.env (SourceMethod.expression r.readerName) r.read.inside =
      .ok (.str origin.text) r.read.inside := by
  simp only [rhs, SourceMethod.expression, callSite, evalExpr, evalArgs, pure_bind, M.bind_apply, r.receiver,
    r.method, r.intrinsic]

/-- Anchor the whole trace at link and resume execution after storing the
verified text. No successful suffix or final-state comparison is required. -/
theorem Startup.resume (r : Startup h k) :
    r.allocation.closed = captured h.scope origin.d.factory ∧
    ∃ after, initVar r.read.env r.result (.str origin.text) r.read.inside = .ok () after ∧
      run (invoke c) p.final.startupDisplay (k + 6) program =
        units (invoke c) (k + 6) r.read.rest { after with region := 0 } := by
  obtain ⟨after, stored⟩ := r.stored
  refine ⟨r.resolved.scope r.allocation, after, stored, ?_⟩
  simp only [run, M.bind_apply, h.linked.equation]
  rw [r.make.resume r.created]
  apply r.read.resume
  have value := r.sourceValue
  unfold Position.inside at value stored
  rw [r.source]
  simp only [inRegion, modifyState, step, M.bind_apply, value, stored]
  rfl

open SourceReadFrame

inductive Path where
  | independentDecls
  | checkedCalls
  | revalidate

/-- Return the endpoint and carry the initializer's reader evidence to it. Checked
calls certify each unit at the state reached by the preceding unit in this same pass. -/
def carried? (path : Path) {start : S} {fn : Addr} {arg : Val} (a : Allocation origin start fn arg)
    (env : Env) (name : Name) (saved : S)
    (initialized : initVar env name (.obj a.addr) a.state = .ok () saved)
    (id : Nat) (dest : Env) (pre : List LinkedUnit) :
    Option {t // units (invoke c) (k + 6) pre { saved with region := 0 } = .ok () t ∧
      AtRead a { t with region := id + 1 } dest name k} := do
  let ⟨rows, carry⟩ ← protectedRows? a env name saved initialized dest k
  let s := { saved with region := 0 }
  let ⟨t, reached, kept⟩ ← (show Option {t // units (invoke c) (k + 6) pre s = .ok () t ∧ Kept rows s t} from
    match path with
    | .independentDecls => do
      if ok : pre.all (independent rows) then
        let ⟨t, ran⟩ ← reached? c (k + 6) s pre
        return ⟨t, ran, preserves (invoke c) ok ran⟩
      else none
    | .checkedCalls => match k with
      | 0 => none
      | n + 1 => SourceCallFrame.prefix? c.view rows n s pre
    | .revalidate => none)
  return ⟨t, reached, carry _ ⟨kept.cell, kept.obj, kept.display⟩⟩

/-- Only the two unit IDs are requests. Recover both statements and all
intermediate states from the installation's real linked schedule. -/
def startup? (h : Hoist origin program) (k makeId readId : Nat)
    (path : Path := .revalidate) : Option (Startup h k) := do
  let make ← position? c (k + 6) (unitsOf h.linked.linked) h.linked.ready makeId
  let .decl .const name (.call (.var factory) [.num arg]) := make.stmt | none
  let ⟨creation⟩ ← SyntaxMatch.stmtEq make.stmt (.decl .const name (init factory arg))
  let ⟨resolved⟩ ← resolve? h make.inside make.env factory
  let a ← allocate? origin make.inside h.fn (.num arg)
  match initialized : initVar make.env name (.obj a.addr) a.state with
  | .ok () saved =>
    let checked ← positionWith?
        (P := fun id env t => AtRead a { t with region := id + 1 } env name k)
        c (k + 6) make.rest { saved with region := 0 } readId fun id dest pre => do
      match path with
      | .independentDecls | .checkedCalls => carried? path a make.env name saved initialized id dest pre
      | .revalidate =>
        let ⟨t, reached⟩ ← reached? c (k + 6) { saved with region := 0 } pre
        let inside := { t with region := id + 1 }
        let ⟨receiver⟩ ← SourceMethod.returns? (readVar dest name) inside (.obj a.addr) inside
        let ⟨live, capture, intrinsic⟩ ← a.observe? inside a.addr k
        return ⟨t, reached, receiver, live, capture, intrinsic⟩
    let read := checked.val
    let ⟨receiver, live, capture, intrinsic⟩ := checked.property
    let .decl .const result _ := read.stmt | none
    let ⟨source⟩ ← SyntaxMatch.stmtEq read.stmt (.decl .const result (SourceMethod.expression name))
    let ⟨method⟩ ← SourceMethod.checked? (callFn (k + 4)) a.addr read.inside
    match stored : initVar read.env result (.str origin.text) read.inside with
    | .ok () after =>
      return ⟨make, factory, name, arg, creation, resolved, a, saved, initialized, read,
        result, source, receiver, method, live, capture, intrinsic, after, stored⟩
    | _ => none
  | _ => none

end EsmSplit.Approaches.Operations.SourceStartupOrigin

end
