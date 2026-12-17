module

public import Operations.ImplicitSource
public import Operations.SourceLinkOrigin
public import Operations.SourceReadFrame
public import Operations.SourceCallFrame

@[expose] public section

namespace EsmSplit.Approaches.Operations.SourceStartupOrigin

open CoreJS ModuleFiles SourceAllocation SourceLinkOrigin LiveClosureSource

variable {p : CallableReceiver.Plan} {tree : Readback} {c : SourceReplayWorld.Certified p tree}
    {origin : Origin c} {program : Program}

abbrev invoke (c : SourceReplayWorld.Certified p tree) : Nat → Call World.probe :=
  RecursiveSource.call (some c.view)

abbrev S := State World.probe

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

def position? (c : SourceReplayWorld.Certified p tree) (n : Nat) (xs : List LinkedUnit)
    (s : S) (unit : Nat) : Option (Position c n xs s) := do
  let i := xs.findIdx (·.id == unit)
  match cut : xs.drop i with
  | [] => none
  | (id, stmt, env) :: rest =>
    guard (id == unit)
    match ran : units (invoke c) n (xs.take i) s with
    | .ok () before =>
      return ⟨xs.take i, id, stmt, env, rest, before, by rw [← cut, List.take_append_drop], ran⟩
    | _ => none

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
def display (name : Name) : Expr := .callMethod (.var name) (.str "toString") []

/-- Verify an individual computation, retaining the exact successful state. -/
def returns? (m : M World.probe Val) (s : S) (v : Val) (t : S) :
    Option (PLift (m s = .ok v t)) := do
  match ran : m s with
  | .ok a u =>
    let ⟨value⟩ ← SyntaxMatch.scalarEq a v
    let ⟨same⟩ ← StateMatch.probe u t
    return ⟨by rw [value, same] at ran; exact ran⟩
  | _ => none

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
  source : read.stmt = .decl .const result (display readerName)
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

/-- Read the very same closure for its value and its verified source.
The first call preserves the entire state consumed by the second. -/
def Startup.readBoth (r : Startup h k) : M World.probe (Val × Val) := do
  let value ← Machine.call (k + 7) (.obj r.allocation.addr) .undef []
  let text ← LiveClosureSource.dispatch c.view (k + 4) (.obj functionToString)
    (.obj r.allocation.addr) []
  return (value, text)

theorem Startup.machineRead (r : Startup h k) :
    r.readBoth r.read.inside = .ok (.num r.arg, .str origin.text) r.read.inside := by
  simp only [Startup.readBoth, M.bind_apply, r.machineCapture, r.presented]
  rfl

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
      .ok (.obj r.allocation.addr) r.allocation.state := by
  obtain ⟨o, found, plain, code⟩ := r.allocation.factoryCode
  have entered := r.allocation.entry
  unfold Shape.factory at entered
  unfold invoke RecursiveSource.call
  rw [RecursiveSource.call_return callSite c.view found plain code [.num r.arg] k,
    M.bind_apply, entered]
  exact r.allocation.expression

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
    rhs (invoke c) (k + 5) r.read.env (display r.readerName) r.read.inside =
      .ok (.str origin.text) r.read.inside := by
  simp only [rhs, display, callSite, evalExpr, evalArgs, pure_bind, M.bind_apply, r.receiver,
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

/-- The same obligations at the intrinsic boundary, discharged either by a
prefix proof or by revalidating the live receiver for harder schedules. -/
def AtRead {start : S} {fn : Addr} {arg : Val} (a : Allocation origin start fn arg)
    (s : S) (env : Env) (name : Name) (k : Nat) : Prop :=
  readVar env name s = .ok (.obj a.addr) s ∧
  Live s a.addr a.env origin.d.child ∧
  callFn (k + 7) (.obj a.addr) .undef [] s = .ok arg s ∧
  invoke c (k + 4) (.obj functionToString) (.obj a.addr) [] s = .ok (.str origin.text) s

/-- Reached call checks and syntax-only declaration checks both produce
the same preservation certificate. Neither falls back to revalidation. -/
def kept? (path : Path) (rows : List Nat) (read : Position c (k + 6) xs s) :
    Option (PLift (Kept rows s read.before)) := do
  match path with
  | .independentDecls =>
    if ok : read.pre.all (independent rows) then
      return ⟨preserves (invoke c) ok read.reached⟩
    else none
  | .checkedCalls =>
    match hk : k with
    | 0 => none
    | n + 1 =>
      let ⟨bound⟩ ← SourceCallFrame.prefix? c.view rows n s read.pre
      return ⟨by subst k; exact bound () read.before read.reached⟩
  | .revalidate => none

/-- Establish the reader facts at the initializer. The intervening operations
must certify confinement. No lookup of the receiver object, binding
value or captured parameter is performed on the endpoint state. -/
def carried? (path : Path) {start : S} {fn : Addr} {arg : Val} (a : Allocation origin start fn arg)
    (env : Env) (name : Name) (saved : S)
    (initialized : initVar env name (.obj a.addr) a.state = .ok () saved)
    (read : Position c (k + 6) xs { saved with region := 0 }) :
    Option (PLift (AtRead a read.inside read.env name k)) := do
  let some binding := env.vars.lookup name | none
  let ⟨dest⟩ ← SyntaxMatch.scalarEq (read.env.vars.lookup name) (some binding)
  let ⟨slot⟩ ← SyntaxMatch.scalarEq (env.vars.lookup name) (some binding)
  let ⟨bound⟩ ← SyntaxMatch.scalarEq (saved.cellAt binding) (some ⟨some (.obj a.addr), false⟩)
  let closed := captured a.env origin.d.child
  let some param := closed.vars.lookup origin.d.param | none
  let ⟨cap⟩ ← SyntaxMatch.scalarEq (closed.vars.lookup origin.d.param) (some param)
  let ⟨value⟩ ← SyntaxMatch.scalarEq (saved.cellAt param) (some ⟨some arg, true⟩)
  let ⟨args⟩ ← SyntaxMatch.scalarEq ((freeStmts origin.d.child.body).contains "arguments") false
  let ⟨target⟩ ← SyntaxMatch.scalarEq ((freeStmts origin.d.child.body).contains newTargetName) false
  let ⟨shown⟩ ← SyntaxMatch.scalarEq saved.display p.final.startupDisplay
  let some method := saved.objAt functionToString | none
  let ⟨found⟩ ← SyntaxMatch.optionEq StateMatch.objMatch (saved.objAt functionToString) (some method)
  let ⟨plain⟩ ← SyntaxMatch.scalarEq method.proxy none
  let ⟨code⟩ ← SyntaxMatch.optionEq StateMatch.codeMatch method.code
    (some (.host IntrinsicName.functionPrototypeToString))
  let ⟨frame⟩ ← kept? path (footprint binding a.addr param) read
  return ⟨by
    have initial : ReaderAt origin.d a.env binding a.addr param arg saved := by
      refine ⟨bound, ?_, cap, value⟩
      obtain ⟨o, atAddr, ordinary, closure⟩ := a.live
      simp only [initVar, slot, setCell] at initialized
      cases initialized
      exact ⟨o, atAddr, ordinary, closure⟩
    have kept : Kept (footprint binding a.addr param) saved read.inside :=
      ⟨frame.cell, frame.obj, frame.display⟩
    have current := initial.carry kept
    refine ⟨?_, current.live, current.call args target (k + 3), ?_⟩
    · simp only [readVar, dest, M.bind_apply, getState, current.bound]
      rfl
    · obtain ⟨o, atAddr, ordinary, closure⟩ := current.live
      have methodAt := (kept.obj functionToString (by simp [footprint])).trans found
      unfold invoke
      rw [RecursiveSource.intrinsic, dispatch_lookup c.view (kept.display.trans shown)
        methodAt plain code atAddr ordinary closure (by rfl) (key := origin.d.key) (by rfl), origin.row]⟩

/-- A resolved ordinary descriptor supplies the method without running a
getter. This holds for both machine and recursive call dispatch. -/
theorem methodRead {s : S} {a : Addr} (call : Call World.probe)
    (plain : proxyLookup s a (.str "toString") = none)
    (law : ImplicitSource.Reads a s (.str "toString") (.obj functionToString)) :
    getProp call (.obj a) (.str "toString") s = .ok (.obj functionToString) s := by
  change getFrom call a (.obj a) (.str "toString") s = _
  rw [getFrom_of_noProxy call _ plain]
  exact law call

/-- Retain the effectful check for proxies and getters. Only the ordinary
path avoids comparing the complete state after a known inert read. -/
def method? (call : Call World.probe) (a : Addr) (s : S) :
    Option (PLift (getProp call (.obj a) (.str "toString") s = .ok (.obj functionToString) s)) :=
  match plain : proxyLookup s a (.str "toString"), ImplicitSource.read? a s (.str "toString") with
  | none, some ⟨.obj addr, law⟩ =>
    if h : addr = functionToString then some ⟨methodRead call plain (h ▸ law)⟩ else none
  | none, some _ => none
  | _, _ => returns? (getProp call (.obj a) (.str "toString")) s (.obj functionToString) s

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
    let read ← position? c (k + 6) make.rest { saved with region := 0 } readId
    let .decl .const result _ := read.stmt | none
    let ⟨source⟩ ← SyntaxMatch.stmtEq read.stmt (.decl .const result (display name))
    let ⟨receiver, live, capture, intrinsic⟩ ← (show Option (PLift (AtRead a read.inside read.env name k)) from
      match path with
      | .independentDecls | .checkedCalls => carried? path a make.env name saved initialized read
      | .revalidate => do
        let ⟨receiver⟩ ← returns? (readVar read.env name) read.inside (.obj a.addr) read.inside
        let ⟨live, capture, intrinsic⟩ ← a.observe? read.inside a.addr (k + 3)
        return ⟨receiver, live, capture, intrinsic⟩)
    let ⟨method⟩ ← method? (callFn (k + 4)) a.addr read.inside
    match stored : initVar read.env result (.str origin.text) read.inside with
    | .ok () after =>
      return ⟨make, factory, name, arg, creation, resolved, a, saved, initialized, read,
        result, source, receiver, method, live, (live.transfer k (k + 3)).trans capture,
        by
          unfold invoke at intrinsic
          rw [RecursiveSource.intrinsic] at intrinsic
          exact intrinsic,
        after, stored⟩
    | _ => none
  | _ => none

end EsmSplit.Approaches.Operations.SourceStartupOrigin

end
