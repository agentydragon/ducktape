module

public import Operations.ReturnArgument
public import Operations.SourceStartupOrigin

@[expose] public section

namespace EsmSplit.Approaches.Operations.FreshSource

open CoreJS CoreJS.LinkedBehavior ModuleFiles SourceAllocation LiveClosureSource
open SourceStartupOrigin (S returns?)

variable {p : CallableReceiver.Plan} {tree : Readback} {c : SourceReplayWorld.Certified p tree}
    {program : Program} {k : Nat}

abbrev invoke (c : SourceReplayWorld.Certified p tree) : Nat → Call World.probe :=
  ReturnArgument.call (some c.view)

def expression (name : Name) (f : Func) := Expr.call (.var name) [.func f]

def wrapper (name : DisplayName) (x : Name) (key : Option InputSliceCheck.Key) : Func :=
  .mk name .normal false [x] [.ret (.binary .add (.var x) (.str ""))] key

/-- Start at a const initializer in this installation's linked schedule.
The caller allocates the argument; the callee supplies its own closed scope. -/
structure Entry (c : SourceReplayWorld.Certified p tree) (program : Program) (k : Nat) where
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
  reached : units (invoke c) (k + 7) pre linked.ready = .ok () before
  fn : Addr
  callee : readVar caller name { before with region := key.1 + 1 } =
    .ok (.obj fn) { before with region := key.1 + 1 }
  addr : Addr
  allocated : S
  argument : evalExpr (k + 4) caller (.func f) { before with region := key.1 + 1 } =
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

def Entry.start (e : Entry c program k) : S := { e.before with region := e.key.1 + 1 }

theorem Entry.fresh (e : Entry c program k) :
    e.start.objAt e.addr = none ∧ Live e.state e.addr e.caller e.f := by
  obtain ⟨unused, o, found, plain, code⟩ := SourceAllocation.allocated e.normal e.anonymous e.argument
  exact ⟨unused, o, e.kept.trans found, plain, code⟩

theorem Entry.conversion (e : Entry c program k) :
    rhs (invoke c) (k + 6) e.caller (expression e.name e.f) e.start =
      applyBinary (RecursiveSource.call (some c.view) (k + 1)) .add (.obj e.addr) (.str "") e.state := by
  obtain ⟨o, found, plain, code⟩ := e.code
  have args : evalArgs (k + 5) e.caller [.func e.f] e.start = .ok [.obj e.addr] e.allocated := by
    rw [evalArgs]
    change (evalExpr (k + 4) e.caller (.func e.f) >>= fun v => do
      let vs ← pure [v]
      return vs ++ (← evalArgs (k + 4) e.caller [])) e.start = _
    rw [M.bind_apply, Entry.start, e.argument]
    simp only [evalArgs, pure]
    rfl
  have get : evalExpr (k + 5) e.caller (.var e.name) e.start = .ok (.obj e.fn) e.start := by
    rw [evalExpr]
    exact e.callee
  simp only [rhs, expression, callSite, directExprCall, M.bind_apply, get, args]
  exact ReturnArgument.wrapper c.view found plain code e.entered e.bound k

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
def entry? (cert : SourceReplayWorld.Certified p tree) (program : Program)
    (installed : program = p.initial.installed ∨ program = cert.candidate)
    (k unit : Nat) : Option (Entry cert program k) := do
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
            match prefixRun : units (invoke cert) (k + 7) (xs.take i) ready with
            | .ok () before =>
              let start := { before with region := key.1 + 1 }
              let .ok (.obj fn) _ := readVar caller name start | none
              let ⟨callee⟩ ← returns? (readVar caller name) start (.obj fn) start
              match arg : evalExpr (k + 4) caller (.func f) start with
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

abbrev lookup (e : Entry c program k) (key : PropertyKey) : M World.probe Val :=
  getOrdinaryFromWith (fun x => x) (RecursiveSource.call (some c.view) (k + 1))
    e.addr (.obj e.addr) key

/-- The fresh receiver takes the effect-free ordinary path. Check each
lookup rather than assuming the prototype chain has not been changed. -/
structure Ordinary (e : Entry c program k) (text : String) : Prop where
  row : c.view.input.entries.lookup e.key = some text
  hook : lookup e (.symbol (.wellKnown .toPrimitive)) e.state = .ok .undef e.state
  value : lookup e (.str "valueOf") e.state =
    .ok (.host (IntrinsicName.prototypeMethod "Object.prototype" "valueOf")) e.state
  string : lookup e (.str "toString") e.state = .ok (.obj functionToString) e.state
  method : ∃ m, e.state.objAt functionToString = some m ∧ m.proxy = none ∧
    m.code = some (.host IntrinsicName.functionPrototypeToString)

/-- Once lookup has selected the standard conversion path, only the
intrinsic call depends on the dispatcher. -/
private theorem converted {e : Entry c program k} {text : String} (call : Call World.probe)
    (hook : getOrdinaryFromWith (fun x => x) call e.addr (.obj e.addr)
      (.symbol (.wellKnown .toPrimitive)) e.state = .ok .undef e.state)
    (value : getOrdinaryFromWith (fun x => x) call e.addr (.obj e.addr) (.str "valueOf") e.state =
      .ok (.host (IntrinsicName.prototypeMethod "Object.prototype" "valueOf")) e.state)
    (string : getOrdinaryFromWith (fun x => x) call e.addr (.obj e.addr) (.str "toString") e.state =
      .ok (.obj functionToString) e.state)
    (h : Ordinary e text)
    (intrinsic : call (.obj functionToString) (.obj e.addr) [] e.state =
      dispatch c.view (k + 1) (.obj functionToString) (.obj e.addr) [] e.state) :
    applyBinary call .add (.obj e.addr) (.str "") e.state = .ok (.str text) e.state := by
  obtain ⟨row, _, _, _, m, found, plain, code⟩ := h
  obtain ⟨o, live, regular, body⟩ := e.fresh.2
  have read := dispatch_lookup c.view e.shown found plain code live regular body e.normal e.site k []
  rw [row] at read
  have get : getNonProxyObj functionToString e.state = .ok m e.state := by
    simp [getNonProxyObj, found, plain]
  simp only [getOrdinaryFromWith, M.bind_apply] at hook value string
  simp only [applyBinary, objectAddition, beq_self_eq_true, Bool.true_or, Bool.and_true, ↓reduceIte,
    defaultPrimitive, ordinaryPrimitiveStep, getOrdinaryFromWith, M.bind_apply, hook, value, string,
    get, code, Option.isSome_some, intrinsic, read]
  change Res.ok (Val.str (.text (text ++ ""))) e.state = _
  rw [String.append_empty]

theorem Ordinary.result {e : Entry c program k} {text} (h : Ordinary e text) :
    rhs (invoke c) (k + 6) e.caller (expression e.name e.f) e.start = .ok (.str text) e.state := by
  rw [e.conversion]
  exact converted (RecursiveSource.call (some c.view) (k + 1)) h.hook h.value h.string h
    (congrFun (RecursiveSource.intrinsic c.view k e.addr []) e.state)

def observe? (e : Entry c program k) : Option { text // Ordinary e text } := do
  let ⟨hook⟩ ← returns? (lookup e (.symbol (.wellKnown .toPrimitive))) e.state .undef e.state
  let ⟨value⟩ ← returns? (lookup e (.str "valueOf")) e.state
    (.host (IntrinsicName.prototypeMethod "Object.prototype" "valueOf")) e.state
  let ⟨string⟩ ← returns? (lookup e (.str "toString")) e.state (.obj functionToString) e.state
  match found : e.state.objAt functionToString, row : c.view.input.entries.lookup e.key with
  | some m, some text =>
    if plain : m.proxy = none then
      let ⟨code⟩ ← SyntaxMatch.optionEq StateMatch.codeMatch m.code
        (some (.host IntrinsicName.functionPrototypeToString))
      return ⟨text, row, hook, value, string, m, found, plain, code⟩
    else none
  | _, _ => none

/-- The resolved descriptor, including inherited properties, determines
the read without invoking any getter. Equal observed values alone do not. -/
def Stable (a : Addr) (s : S) (key : PropertyKey) : Prop :=
  ∀ left right : Call World.probe,
    getOrdinaryFromWith (fun x => x) left a (.obj a) key s =
    getOrdinaryFromWith (fun x => x) right a (.obj a) key s

def stable? (a : Addr) (s : S) (key : PropertyKey) : Option (PLift (Stable a s key)) :=
  match found : lookupProp a key s with
  | .ok none _ | .ok (some (.data ..)) _ | .ok (some (.accessor .undef ..)) _ =>
    some ⟨by
      intro left right
      simp only [getOrdinaryFromWith, M.bind_apply, found]⟩
  | _ => none

structure Independent (e : Entry c program k) (text : String) : Prop where
  ordinary : Ordinary e text
  hookStable : Stable e.addr e.state (.symbol (.wellKnown .toPrimitive))
  valueStable : Stable e.addr e.state (.str "valueOf")
  stringStable : Stable e.addr e.state (.str "toString")

def independent? {e : Entry c program k} {text} (h : Ordinary e text) :
    Option (PLift (Independent e text)) := do
  let ⟨hook⟩ ← stable? e.addr e.state (.symbol (.wellKnown .toPrimitive))
  let ⟨value⟩ ← stable? e.addr e.state (.str "valueOf")
  let ⟨string⟩ ← stable? e.addr e.state (.str "toString")
  return ⟨h, hook, value, string⟩

def Entry.machineConversion (e : Entry c program k) : Res World.probe Val :=
  applyBinary (dispatch c.view (k + 1)) .add (.obj e.addr) (.str "") e.state

/-- Machine-backed conversion agrees with the returned expression at the
actual entry state, including the resulting store. -/
theorem Independent.result {e : Entry c program k} {text} (h : Independent e text) :
    e.machineConversion =
      rhs (invoke c) (k + 6) e.caller (expression e.name e.f) e.start := by
  rw [h.ordinary.result]
  let old := RecursiveSource.call (W := World.probe) (some c.view) (k + 1)
  let call := dispatch c.view (k + 1)
  exact converted call ((h.hookStable call old).trans h.ordinary.hook)
    ((h.valueStable call old).trans h.ordinary.value)
    ((h.stringStable call old).trans h.ordinary.string) h.ordinary rfl

end EsmSplit.Approaches.Operations.FreshSource

end
