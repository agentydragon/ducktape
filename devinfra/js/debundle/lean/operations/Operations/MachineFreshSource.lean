module

public import Operations.MachineCallBoundary
public import Operations.SourceAllocation
public import Operations.SourceMethod
import EsmSplit.CoreJS.MachineCall
import EsmSplit.CoreJS.MachineExpression

@[expose] public section

namespace EsmSplit.Approaches.Operations.FreshSource

open CoreJS CoreJS.LinkedBehavior ModuleFiles SourceAllocation LiveClosureSource
open SourceMethod (returns?)

abbrev S := State World.probe
abbrev Prefix := List LinkedUnit → M World.probe Unit

variable {p : CallableReceiver.Plan} {tree : Readback} {c : SourceReplayWorld.Certified p tree}
    {program : Program} {runPrefix : Prefix}

def expression (name : Name) (f : Func) := Expr.call (.var name) [.func f]

def wrapper (name : DisplayName) (x : Name) (key : Option InputSliceCheck.Key) : Func :=
  .mk name .normal false [x] [.ret (.binary .add (.var x) (.str ""))] key

/-- Start at a const initializer in this installation's linked schedule.
The caller allocates the argument. The callee supplies its own closed scope. -/
structure Entry (c : SourceReplayWorld.Certified p tree) (program : Program) (runPrefix : Prefix) where
  installed : program = p.initial.installed ∨ program = c.candidate
  linked : CheckedLink program World.probe p.final.startupDisplay
  pre : List LinkedUnit
  rest : List LinkedUnit
  result : Name
  name : Name
  caller : Env
  f : Func
  key : InputSliceCheck.Key
  normal : f.kind = .normal
  anonymous : f.self = false
  site : f.sourceSite = some key
  schedule : unitsOf linked.linked =
    pre ++ (key.1, .decl .const result (expression name f), caller) :: rest
  before : S
  reached : runPrefix pre linked.ready = .ok () before
  fn : Addr
  callee : readVar caller name { before with region := key.1 + 1 } =
    .ok (.obj fn) { before with region := key.1 + 1 }
  addr : Addr
  allocated : S
  argument : makeFunc caller f f.display { before with region := key.1 + 1 } =
    .ok (.obj addr) allocated
  display : DisplayName
  x : Name
  outer : Option InputSliceCheck.Key
  closed : Env
  code : ∃ o, allocated.objAt fn = some o ∧ o.proxy = none ∧
    o.code = some (.closure (wrapper display x outer) closed [])
  env : Env
  state : S
  entered : enterFunction (wrapper display x outer) closed .undef [.obj addr] .undef allocated = .ok env state
  shown : state.display = p.final.startupDisplay
  bound : readVar env x state = .ok (.obj addr) state
  kept : state.objAt addr = allocated.objAt addr

def Entry.start (e : Entry c program runPrefix) : S := { e.before with region := e.key.1 + 1 }

theorem Entry.fresh (e : Entry c program runPrefix) :
    e.start.objAt e.addr = none ∧ Live e.state e.addr e.caller e.f := by
  obtain ⟨unused, o, found, plain, code⟩ := SourceAllocation.allocated e.normal e.anonymous e.argument
  exact ⟨unused, o, e.kept.trans found, plain, code⟩

/-- Revalidate the live receiver after parameter setup. -/
def binding? (plan : CallableReceiver.Plan) (allocated : S) (addr : Addr)
    (env : Env) (x : Name) (state : S) :
    Option (PLift (state.display = plan.final.startupDisplay ∧ readVar env x state = .ok (.obj addr) state ∧
      state.objAt addr = allocated.objAt addr)) := do
  let ⟨shown⟩ ← SyntaxMatch.scalarEq state.display plan.final.startupDisplay
  let ⟨bound⟩ ← returns? (readVar env x) state (.obj addr) state
  let ⟨kept⟩ ← SyntaxMatch.optionEq StateMatch.objMatch (state.objAt addr) (allocated.objAt addr)
  return ⟨shown, bound, kept⟩

/-- Recover the argument directly from this linked statement. The full
closure object must survive entry and the parameter must read it back. -/
def entryWith? (cert : SourceReplayWorld.Certified p tree) (program : Program)
    (installed : program = p.initial.installed ∨ program = cert.candidate)
    (runPrefix : Prefix) (unit : Nat) : Option (Entry cert program runPrefix) := do
  match linked : link program (initialState World.probe program.regions p.final.startupDisplay) with
  | .ok modules ready =>
    let xs := unitsOf modules
    let i := xs.findIdx (·.id == unit)
    match cut : xs.drop i with
    | (id, .decl .const result (.call (.var name) [.func f]), caller) :: rest =>
      if normal : f.kind = .normal then
        if anonymous : f.self = false then
          match site : f.sourceSite with
          | some key =>
            guard (id == unit)
            let ⟨same⟩ ← SyntaxMatch.scalarEq id key.1
            match prefixRun : runPrefix (xs.take i) ready with
            | .ok () before =>
              let start := { before with region := key.1 + 1 }
              let .ok (.obj fn) _ := readVar caller name start | none
              let ⟨callee⟩ ← returns? (readVar caller name) start (.obj fn) start
              match arg : makeFunc caller f f.display start with
              | .ok (.obj addr) allocated =>
                match found : allocated.objAt fn with
                | some o =>
                  if plain : o.proxy = none then
                    let some (.closure (.mk display _ _ [x] _ outer) closed _) := o.code | none
                    let w := wrapper display x outer
                    let ⟨code⟩ ← SyntaxMatch.optionEq StateMatch.codeMatch o.code (some (.closure w closed []))
                    match entered : enterFunction w closed .undef [.obj addr] .undef allocated with
                    | .ok env state =>
                      let ⟨shown, bound, kept⟩ ← binding? p allocated addr env x state
                      return ⟨installed, ⟨modules, ready, linked⟩, xs.take i, rest, result, name, caller,
                        f, key, normal, anonymous, site, by
                          rw [same] at cut
                          exact (List.take_append_drop i xs).symm.trans (by rw [cut]; rfl),
                        before, prefixRun, fn, callee, addr, allocated, arg, display, x, outer,
                        closed, ⟨o, found, plain, code⟩, env, state, entered, shown, bound, kept⟩
                    | _ => none
                  else none
                | none => none
              | _ => none
            | _ => none
          | none => none
        else none
      else none
    | _ => none
  | _ => none

/-- The machine spends ten ticks reaching the wrapper dispatch, including
the allocation of the single argument. The body gets ten more at the
smallest bound used here. -/
def machineEntry? (cert : SourceReplayWorld.Certified p tree) (program : Program)
    (installed : program = p.initial.installed ∨ program = cert.candidate) (n unit : Nat) :
    Option (Entry cert program (Machine.runUnits (n + 21))) :=
  entryWith? cert program installed (Machine.runUnits (n + 21)) unit

/-- Recover the actual outer call, including the declaration frame and
the heap in which the argument has just been allocated. -/
def Entry.segment {n : Nat} (e : Entry c program (Machine.runUnits (n + 21))) :
    MachineCallBoundary.Segment (n + 19) (unitsOf e.linked.linked) e.linked.ready := by
  refine ⟨e.pre, e.key.1, e.caller, e.result, .var e.name, [.func e.f], e.rest, e.before,
    ⟨e.caller, e.result, .obj e.fn, [.obj e.addr], e.allocated, n + 8⟩, e.schedule, e.reached, ?_⟩
  let dest := Machine.Frame.declStmt e.caller .const e.result
  refine .next rfl rfl (.next rfl rfl ?_)
  refine .next rfl (MachineSites.read_ok e.callee [.callCallee e.caller [.func e.f], dest]) ?_
  refine .next rfl rfl (.next rfl rfl ?_)
  refine .next rfl (MachineSites.read_ok e.argument
    [.argHead e.caller false [], .callArgs (.obj e.fn) .undef, dest]) ?_
  exact .next rfl rfl (.next rfl rfl (.next rfl rfl .here))

open CoreJS.Machine in
/-- Entry, the return statement and its operands consume eight ticks
through the binary step. Stock dispatch still uses the stock intrinsic. -/
theorem Entry.stockCall (e : Entry c program runPrefix) (n : Nat) :
    Machine.call (n + 11) (.obj e.fn) .undef [.obj e.addr] e.allocated =
      applyBinary (Machine.call (n + 3)) .add (.obj e.addr) (.str "") e.state := by
  obtain ⟨o, found, plain, code⟩ := e.code
  rw [Machine.call_local found plain code rfl rfl (n + 10) .undef [.obj e.addr]]
  let f := wrapper e.display e.x e.outer
  change (enterFunction f e.closed .undef [.obj e.addr] >>= fun env =>
    (Machine.run (n + 10) (.stmts env f.body, []) >>= Ret.flow?) >>= Flow.functionResult) e.allocated = _
  rw [M.bind_apply, e.entered]
  let frames := [Machine.Frame.retStmt, .stmtsRest e.env []]
  change ((Machine.run (n + 8) (.expr e.env (.binary .add (.var e.x) (.str "")), frames) >>=
    Ret.flow?) >>= Flow.functionResult) e.state = _
  have right : Evaluates e.state e.env (.str "") 1 (.str "") e.state := fun _ _ => rfl
  rw [M.bind_apply, M.bind_apply, (Evaluates.named e.bound).operands right .add frames (n + 4)]
  exact RetainedCallback.returning (applyBinary (Machine.call (n + 3)) .add (.obj e.addr) (.str "")) e.env n e.state

/-- Install only the requested dispatcher at conversion. Binding the
result and running the remaining units use the actual machine suffix. -/
def Entry.resume {n : Nat} (e : Entry c program (Machine.runUnits (n + 21))) (call : Call World.probe) :=
  e.segment.resume fun _ => applyBinary call .add (.obj e.addr) (.str "") e.state

theorem Entry.stock {n : Nat} (e : Entry c program (Machine.runUnits (n + 21))) :
    Machine.runUnits (n + 21) (unitsOf e.linked.linked) e.linked.ready = e.resume (Machine.call (n + 3)) := by
  refine e.segment.run.trans ?_
  have reply : e.segment.request.dispatch e.segment.request.state =
      applyBinary (Machine.call (n + 3)) .add (.obj e.addr) (.str "") e.state := e.stockCall n
  simp only [Entry.resume, MachineCallBoundary.Segment.resume, M.bind_apply, reply]

abbrev lookup (e : Entry c program runPrefix) (call : Call World.probe) (key : PropertyKey) : M World.probe Val :=
  getOrdinaryFromWith (fun x => x) call e.addr (.obj e.addr) key

/-- The fresh receiver takes the effect-free ordinary path. Check each
lookup in the actual prototype chain. -/
structure Ordinary (e : Entry c program runPrefix) (call : Call World.probe) (text : String) : Prop where
  row : c.view.input.entries.lookup e.key = some text
  hook : lookup e call (.symbol (.wellKnown .toPrimitive)) e.state = .ok .undef e.state
  value : lookup e call (.str "valueOf") e.state =
    .ok (.host (IntrinsicName.prototypeMethod "Object.prototype" "valueOf")) e.state
  string : lookup e call (.str "toString") e.state = .ok (.obj functionToString) e.state
  method : ∃ m, e.state.objAt functionToString = some m ∧ m.proxy = none ∧
    m.code = some (.host IntrinsicName.functionPrototypeToString)

theorem Ordinary.converted {e : Entry c program runPrefix} {call text} (h : Ordinary e call text)
    (n : Nat) (intrinsic : call (.obj functionToString) (.obj e.addr) [] =
      dispatch c.view (n + 1) (.obj functionToString) (.obj e.addr) []) :
    applyBinary call .add (.obj e.addr) (.str "") e.state = .ok (.str text) e.state := by
  obtain ⟨row, hook, value, string, m, found, plain, code⟩ := h
  obtain ⟨o, live, regular, body⟩ := e.fresh.2
  have read := dispatch_lookup c.view e.shown found plain code live regular body e.normal e.site n []
  rw [row] at read
  have get : getNonProxyObj functionToString e.state = .ok m e.state := by
    simp [getNonProxyObj, found, plain]
  simp only [lookup, getOrdinaryFromWith, M.bind_apply] at hook value string
  simp only [applyBinary, objectAddition, beq_self_eq_true, Bool.true_or, Bool.and_true, ↓reduceIte,
    defaultPrimitive, ordinaryPrimitiveStep, getOrdinaryFromWith, M.bind_apply, hook, value, string,
    get, code, Option.isSome_some, intrinsic, read]
  change Res.ok (Val.str (.text (text ++ ""))) e.state = _
  rw [String.append_empty]

/-- The resolved descriptors certify both the evaluator reads and their
independence of the dispatcher. No second pass over the heap is needed. -/
structure Independent (e : Entry c program runPrefix) (text : String) : Prop where
  ordinary : ∀ call, Ordinary e call text
  standard : ImplicitSource.Standard e.addr e.state

def independent? (e : Entry c program runPrefix) : Option { text // Independent e text } := do
  let ⟨standard⟩ ← ImplicitSource.standard? e.addr e.state
  match found : e.state.objAt functionToString, row : c.view.input.entries.lookup e.key with
  | some m, some text =>
    if plain : m.proxy = none then
      let ⟨code⟩ ← SyntaxMatch.optionEq StateMatch.codeMatch m.code
        (some (.host IntrinsicName.functionPrototypeToString))
      return ⟨text, fun call => ⟨row, standard.hook call, standard.value call, standard.string call,
        m, found, plain, code⟩, standard⟩
    else none
  | _, _ => none

def Entry.machineConversion (e : Entry c program runPrefix) (k : Nat) : Res World.probe Val :=
  applyBinary (dispatch c.view (k + 1)) .add (.obj e.addr) (.str "") e.state

theorem Independent.machine {e : Entry c program runPrefix} {text} (h : Independent e text) (k : Nat) :
    e.machineConversion k = .ok (.str text) e.state :=
  (h.ordinary (dispatch c.view (k + 1))).converted k rfl

/-- The source-aware conversion returns the authenticated text to the
original declaration and suffix, keeping the wrapper's parameter cell. -/
theorem Independent.resumed {n : Nat} {e : Entry c program (Machine.runUnits (n + 21))}
    {text} (h : Independent e text) :
    e.resume (dispatch c.view (n + 3)) = e.segment.resume (fun _ => .ok (.str text) e.state) := by
  have actual : applyBinary (dispatch c.view (n + 3)) .add (.obj e.addr) (.str "") e.state =
      .ok (.str text) e.state := h.machine (n + 2)
  simp only [Entry.resume, MachineCallBoundary.Segment.resume, M.bind_apply, actual]

end EsmSplit.Approaches.Operations.FreshSource

end
