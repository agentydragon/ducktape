module

public import Operations.Source.Installation
public import EsmSplit.CoreJS.Footprint.Frame
public import EsmSplit.CoreJS.RetainedCallback
public import EsmSplit.CoreJS.Equivalence.StateMatch
import EsmSplit.CoreJS.Machine.MachineCall

@[expose] public section

namespace EsmSplit.Approaches.Operations.SourceAllocation

open CoreJS ModuleFiles LiveClosureSource

variable {W : World} {p : CallableReceiver.Plan} {tree : Readback}

def captured (env : Env) (f : Func) : Env :=
  { env.capture f.closes with home := none }

/-- Exact closure code and scope at this address, including its lexical site. -/
def Live (s : State W) (a : Addr) (env : Env) (f : Func) : Prop :=
  ∃ o, s.objAt a = some o ∧ o.proxy = none ∧ o.code = some (.closure f (captured env f) [])

/-- Follow the two allocations and prototype setup of an ordinary expression
without a lexical self binding. The second allocation cannot replace the first. -/
theorem allocated {s t : State W} {a : Addr} {env : Env} {f : Func}
    (normal : f.kind = .normal) (anonymous : f.self = false)
    (ran : makeFunc env f f.display s = .ok (.obj a) t) :
    s.objAt a = none ∧ Live t a env f := by
  simp only [makeFunc, selfScope, anonymous, Bool.false_eq_true, ↓reduceIte,
    pure_bind, normal, beq_self_eq_true, FuncKind.hasOwnPrototype, initSelf] at ran
  obtain ⟨addr, u, first, rest⟩ := bind_ok ran
  obtain ⟨_, v, setup, result⟩ := bind_ok rest
  cases result
  obtain ⟨proto, w, second, update⟩ := bind_ok setup
  have current : a.region = w.region :=
    (alloc_region first).trans ((alloc_ok first).2.region.symm.trans (alloc_ok second).2.region.symm)
  simp only [initializeObj, current, ↓reduceIte] at update
  have kept := (alloc_ok second).2.objs _ _ (alloc_objAt first)
  exact ⟨(alloc_ok first).1, _, modifyObj_self kept update, rfl, rfl⟩

variable {s : State W} {a : Addr} {env : Env} {f : Func}

/-- A different code, site or environment cannot also describe this object. -/
theorem Live.unique (live : Live s a env f) {o g scope fields}
    (atAddr : s.objAt a = some o) (code : o.code = some (.closure g scope fields)) :
    g = f ∧ scope = captured env f ∧ fields = [] := by
  obtain ⟨_, found, _, expected⟩ := live
  rw [atAddr] at found
  cases found
  rw [code] at expected
  cases expected
  exact ⟨rfl, rfl, rfl⟩

def reader (display : DisplayName) (x : Name) (key : InputSliceCheck.Key) : Func :=
  .mk display .normal false [] [.ret (.var x)] (some key)

open CoreJS.Machine in
/-- The machine enters the stored closure before reading its binding.
The equation retains the whole result, including throws and entry effects. -/
theorem Live.machine {display x key} (live : Live s a env (reader display x key)) (n : Nat) :
    Machine.call (n + 7) (.obj a) .undef [] s =
      (enterFunction (reader display x key) (captured env (reader display x key)) .undef [] >>=
        fun inner => readVar inner x) s := by
  obtain ⟨o, found, plain, code⟩ := live
  let f := reader display x key
  let closed := captured env f
  rw [Machine.call_local found plain code rfl rfl (n + 6) .undef []]
  have body (inner : Env) :
      ((Machine.run (W := W) (n + 6) (.stmts inner f.body, []) >>= Ret.flow?) >>=
        Flow.functionResult) = readVar inner x := by
    funext t
    exact RetainedCallback.returning (readVar inner x) inner n t
  change ((enterFunction f closed .undef [] >>= fun inner =>
    (Machine.run (n + 6) (.stmts inner f.body, []) >>= Ret.flow?) >>= Flow.functionResult) s) = _
  simp only [body] <;> rfl

/-- The zero-argument reader returns its actual captured binding and
preserves the whole state, hence also the allocation evidence. -/
theorem Live.call {display x key cell v} (live : Live s a env (reader display x key))
    (empty : enterFunction (reader display x key) (captured env (reader display x key)) .undef [] .undef s =
      .ok { captured env (reader display x key) with this := .undef } s)
    (binding : (captured env (reader display x key)).vars.lookup x = some cell)
    (value : s.cellAt cell = some ⟨some v, true⟩) (n : Nat) :
    Machine.call (n + 7) (.obj a) .undef [] s = .ok v s := by
  rw [live.machine, M.bind_apply, empty]
  change readVar (captured env (reader display x key)) x s = _
  simp only [readVar, binding, M.bind_apply, getState, value]
  rfl

/-- Select a single lowered declaration by unit, before inspecting a receiver. -/
def declaration (program : Program) (unit : Nat) : Option Func := do
  let body : List (Nat × CoreJS.Stmt) := program.modules.flatMap (·.body)
  let [(_, CoreJS.Stmt.funDecl f)] := body.filter (·.1 == unit) | none
  return f

structure Shape where
  outer : DisplayName
  inner : DisplayName
  param : Name
  site : Option InputSliceCheck.Key
  key : InputSliceCheck.Key

def Shape.child (d : Shape) := reader d.inner d.param d.key
def Shape.factory (d : Shape) : Func :=
  .mk d.outer .normal false [d.param] [.ret (.func d.child)] d.site

variable {c : SourceReplayWorld.Certified p tree}

structure Origin (c : SourceReplayWorld.Certified p tree) where
  d : Shape
  text : String
  input : declaration p.initial.installed d.key.1 = some d.factory
  installed : declaration c.candidate d.key.1 = some d.factory
  row : c.view.input.entries.lookup d.key = some text

def origin? (cert : SourceReplayWorld.Certified p tree) (unit : Nat) : Option (Origin cert) := do
  let some (.mk outer .normal false [x]
      [.ret (.func (.mk inner .normal false [] [.ret (.var _)] (some key)))] site) :=
    declaration p.initial.installed unit | none
  let d : Shape := ⟨outer, inner, x, site, key⟩
  guard (key.1 == unit)
  let ⟨before⟩ ← SyntaxMatch.optionEq SyntaxMatch.funcEq
    (declaration p.initial.installed d.key.1) (some d.factory)
  let ⟨after⟩ ← SyntaxMatch.optionEq SyntaxMatch.funcEq
    (declaration cert.candidate d.key.1) (some d.factory)
  match h : cert.view.input.entries.lookup d.key with
  | none => none
  | some text => return ⟨d, text, before, after, h⟩

/-- Actual entry and expression evaluation, with a witness for the complete factory call. -/
structure Allocation (origin : Origin c) (start : State W) (fn : Addr) (arg : Val) where
  addr : Addr
  closed : Env
  env : Env
  entered : State W
  state : State W
  factoryCode : ∃ o, start.objAt fn = some o ∧ o.proxy = none ∧
    o.code = some (.closure origin.d.factory closed [])
  entry : enterFunction origin.d.factory closed .undef [arg] .undef start = .ok env entered
  expression : makeFunc env origin.d.child origin.d.child.display entered = .ok (.obj addr) state

def allocate? (origin : Origin c) (start : State W) (fn : Addr) (arg : Val) :
    Option (Allocation origin start fn arg) := do
  match found : start.objAt fn with
  | none => none
  | some obj =>
    if plain : obj.proxy = none then
      let some (.closure _ closed _) := obj.code | none
      let ⟨code⟩ ← SyntaxMatch.optionEq StateMatch.codeMatch obj.code
        (some (.closure origin.d.factory closed []))
      match entry : enterFunction origin.d.factory closed .undef [arg] .undef start with
      | .ok localEnv entered =>
        match run : makeFunc localEnv origin.d.child origin.d.child.display entered with
        | .ok (.obj a) state =>
          return ⟨a, closed, localEnv, entered, state, ⟨obj, found, plain, code⟩, entry, run⟩
        | _ => none
      | _ => none
    else none

variable {origin : Origin c} {start : State W} {fn : Addr} {arg : Val}

open CoreJS.Machine in
/-- Machine dispatch enters the actual factory closure. Its return
allocates the witnessed child and its prototype in the caller's region. -/
theorem Allocation.machine (r : Allocation origin start fn arg) (n : Nat) :
    Machine.call (n + 7) (.obj fn) .undef [arg] start = .ok (.obj r.addr) r.state := by
  obtain ⟨o, found, plain, code⟩ := r.factoryCode
  rw [Machine.call_local found plain code rfl rfl (n + 6) .undef [arg]]
  change ((enterFunction origin.d.factory r.closed .undef [arg] >>= fun inner =>
    (Machine.run (n + 6) (.stmts inner origin.d.factory.body, []) >>= Ret.flow?) >>=
      Flow.functionResult) start) = _
  rw [M.bind_apply, r.entry]
  exact (RetainedCallback.returning (makeFunc r.env origin.d.child) r.env n r.entered).trans r.expression

theorem Allocation.live (r : Allocation origin start fn arg) :
    Live r.state r.addr r.env origin.d.child :=
  (allocated (f := origin.d.child) rfl rfl r.expression).2

/-- Revalidate the address and object, not just membership of its key.
The state may include subsequent allocations. -/
def Allocation.check? {initial : State World.probe}
    (r : Allocation origin initial fn arg) (current : State World.probe) (receiver : Addr)
    (n : Nat) : Option (PLift (receiver = r.addr ∧ Live current receiver r.env origin.d.child ∧
      dispatch c.view (n + 1) (.obj functionToString) (.obj receiver) [] current =
        .ok (.str origin.text) current)) := do
  let ⟨addr⟩ ← SyntaxMatch.scalarEq receiver r.addr
  let ⟨same⟩ ← SyntaxMatch.optionEq StateMatch.objMatch (current.objAt receiver) (r.state.objAt r.addr)
  let ⟨shown⟩ ← SyntaxMatch.scalarEq current.display p.final.startupDisplay
  match found : current.objAt functionToString with
  | none => none
  | some method =>
    if plain : method.proxy = none then
      let ⟨code⟩ ← SyntaxMatch.optionEq StateMatch.codeMatch method.code
        (some (.host IntrinsicName.functionPrototypeToString))
      return ⟨addr, by
        obtain ⟨o, atAddr, ordinary, closure⟩ := r.live
        have atReceiver := same.trans atAddr
        refine ⟨⟨o, atReceiver, ordinary, closure⟩, ?_⟩
        rw [dispatch_lookup c.view shown found plain code atReceiver
          ordinary closure (by rfl) (key := origin.d.key) (by rfl), origin.row]⟩
    else none

/-- Check the live capture and empty reader entry. Since the value call
preserves the entire state, its output state is the source read's input. -/
def Allocation.observe? {initial : State World.probe}
    (r : Allocation origin initial fn arg) (current : State World.probe) (receiver : Addr)
    (n : Nat) : Option (PLift (
      Live current receiver r.env origin.d.child ∧
      Machine.call (n + 7) (.obj receiver) .undef [] current = .ok arg current ∧
      dispatch c.view (n + 4) (.obj functionToString) (.obj receiver) [] current =
        .ok (.str origin.text) current)) := do
  let ⟨_, live, source⟩ ← r.check? current receiver (n + 3)
  let closed := captured r.env origin.d.child
  match binding : closed.vars.lookup origin.d.param with
  | none => none
  | some cell =>
    let ⟨value⟩ ← SyntaxMatch.scalarEq (current.cellAt cell) (some ⟨some arg, true⟩)
    match entry : enterFunction origin.d.child closed .undef [] .undef current with
    | .ok inner after =>
      let ⟨scope⟩ ← SyntaxMatch.scalarEq inner { closed with this := .undef }
      let ⟨unchanged⟩ ← StateMatch.probe after current
      return ⟨by
        rw [scope, unchanged] at entry
        exact ⟨live, Live.call live entry binding value n, source⟩⟩
    | _ => none

/-- Read the captured value and then the authenticated source of this
allocation. The second call receives the first call's actual successor. -/
def Allocation.readBoth {initial : State World.probe} (r : Allocation origin initial fn arg)
    (n : Nat) : M World.probe (Val × Val) := do
  let value ← Machine.call (n + 7) (.obj r.addr) .undef []
  let text ← dispatch c.view (n + 4) (.obj functionToString) (.obj r.addr) []
  return (value, text)

theorem Allocation.readBoth_ok {initial current : State World.probe} {n : Nat}
    (r : Allocation origin initial fn arg)
    (value : Machine.call (n + 7) (.obj r.addr) .undef [] current = .ok arg current)
    (text : dispatch c.view (n + 4) (.obj functionToString) (.obj r.addr) [] current =
      .ok (.str origin.text) current) :
    r.readBoth n current = .ok (arg, .str origin.text) current := by
  simp only [Allocation.readBoth, M.bind_apply, value, text]
  rfl

/-- Even a second approved key cannot substitute for the allocated site's key. -/
theorem Allocation.no_swap (r : Allocation origin start fn arg) {o g scope fields key}
    (found : r.state.objAt r.addr = some o) (code : o.code = some (.closure g scope fields))
    (site : g.sourceSite = some key) : key = origin.d.key := by
  have eq := (r.live.unique found code).1
  subst g
  exact (Option.some.inj site).symm

end EsmSplit.Approaches.Operations.SourceAllocation

end
