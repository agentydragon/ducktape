module

public import Operations.Callable.Origin
public import Operations.Callable.Source
public import Operations.Graph.Trace
public import EsmSplit.CoreJS.Machine.Machine
public import NativeJs.Input

public section

namespace EsmSplit.Approaches.Operations.CallableReceiver

open CoreJS ModuleFiles

/-- Rebuild the source modules from the same raw input used for slice checking.
The caller cannot attach arbitrary lowered declarations to the files. -/
def parse (sources : List (String × String)) : Except String GraphInput :=
  sources.foldlM (init := {}) fun input (name, text) => do
    let parsed ← NativeJs.resolveSource text
    input.push (← GraphModule.fromAST name parsed.program (some parsed.writtenImports.toList))

structure Plan where
  sources : List (String × String)
  entry : String
  ops : List Operation
  input : GraphInput
  initial : GraphState
  final : GraphState
  parsed : parse sources = .ok input
  initialized : GraphState.init [] entry input = .ok initial
  moved : applyAll (·.apply · []) initial ops = .ok final

def prepare (sources : List (String × String)) (entry : String) (ops : List Operation) : Except String Plan :=
  match hp : parse sources with
  | .error why => .error why
  | .ok input =>
    match hi : GraphState.init [] entry input with
    | .error why => .error why
    | .ok initial =>
      match hm : applyAll (·.apply · []) initial ops with
      | .error why => .error why.refusal.reason
      | .ok final => .ok ⟨sources, entry, ops, input, initial, final, hp, hi, hm⟩

/-- Keep the link that actually ran, including the cells for public aliases.
A suspended continuation can reassign a live export, so look up receivers
in the state after the job drain. -/
structure Run (p : Program) (display : Display) (fuel : Nat) where
  modules : List (CoreJS.Module × Env)
  ready : State World.probe
  evaluated : State World.probe
  state : State World.probe
  linked : link p (initialState World.probe p.regions display) = .ok modules ready
  ran : Machine.runUnits fuel (unitsOf modules) ready = .ok () evaluated
  drained : Machine.drainJobs fuel fuel evaluated = .ok () state

variable {p : Program} {d : Display} {n : Nat}

theorem Run.normal (r : Run p d n) : Machine.runProgram World.probe d n p = .ok () r.state := by
  simp only [Machine.runProgram, M.bind_apply, r.linked, r.ran, r.drained]

def run? (p : Program) (d : Display) (n : Nat) : Option (Run p d n) :=
  match hl : link p (initialState World.probe p.regions d) with
  | .ok modules ready =>
    match hr : Machine.runUnits n (unitsOf modules) ready with
    | .ok () evaluated =>
      match hd : Machine.drainJobs n n evaluated with
      | .ok () state => some ⟨modules, ready, evaluated, state, hl, hr, hd⟩
      | _ => none
    | _ => none
  | _ => none

/-- Read only the entry's live export. In particular a copied alias can
have a different cell while denoting the very same object. -/
def Run.exportCell? (r : Run p d n) (name : String) : Option Addr := do
  let (m, env) ← r.modules.find? fun (m, _) => m.name == p.entry
  let localName ← m.exports.lookup name
  env.vars.lookup localName

def Run.receiver? (r : Run p d n) (name : String) : Option (Addr × Addr) := do
  let cell ← r.exportCell? name
  let .obj a ← (← r.state.cellAt cell).value | none
  return (cell, a)

def Run.address? (r : Run p d n) (name : String) : Option Addr :=
  (r.receiver? name).map Prod.snd

theorem Run.live {r : Run p d n} {name cell addr}
    (h : r.receiver? name = some (cell, addr)) :
    r.exportCell? name = some cell ∧
    ∃ b, r.state.cellAt cell = some b ∧ b.value = some (.obj addr) := by
  cases hc : r.exportCell? name with
  | none => simp [receiver?, hc] at h
  | some c =>
    cases hb : r.state.cellAt c with
    | none => simp [receiver?, hc, hb] at h
    | some b =>
      cases hv : b.value with
      | none => simp [receiver?, hc, hb, hv] at h
      | some v =>
        cases v <;> simp [receiver?, hc, hb, hv] at h
        case obj a =>
          obtain ⟨rfl, rfl⟩ := h
          exact ⟨rfl, b, hb, hv⟩

def keyAt? {W : World} (s : State W) (a : Addr) : Option (Nat × Nat) := do
  let o ← s.objAt a
  let none := o.proxy | none
  CallableOrigin.site? o

theorem keyAt_closure {W : World} {s : State W} {a k} (found : keyAt? s a = some k) :
    ∃ o f env fields, s.objAt a = some o ∧ o.proxy = none ∧
      o.code = some (.closure f env fields) ∧ f.kind = .normal ∧ f.sourceSite = some k := by
  cases ho : s.objAt a with
  | none => simp [keyAt?, ho] at found
  | some o =>
    cases hp : o.proxy with
    | some _ => simp [keyAt?, ho, hp] at found
    | none =>
      have site : CallableOrigin.site? o = some k := by simpa [keyAt?, ho, hp] using found
      obtain ⟨f, env, fields, code, kind, origin⟩ := CallableOrigin.site_closure site
      exact ⟨o, f, env, fields, rfl, hp, code, kind, origin⟩

/-- Observing a receiver in a replay and resolving it during a call agree
when the live method is still the intrinsic. Neither check consults text. -/
theorem lookup_iff {W : World} {s t : State W} {a k} :
    CallableOrigin.lookup a s = .ok k t ↔
      t = s ∧ (∃ method, s.objAt functionToString = some method ∧ method.proxy = none ∧
        method.code = some (.host IntrinsicName.functionPrototypeToString)) ∧ keyAt? s a = some k := by
  constructor
  · intro ok
    obtain ⟨same, method, o, f, env, fields, found, plain, auth, live, ordinary, code, kind, site⟩ :=
      CallableOrigin.lookup_ok ok
    exact ⟨same, ⟨method, found, plain, auth⟩, by
      simp [keyAt?, live, ordinary, CallableOrigin.site?, code, kind, site]⟩
  · rintro ⟨rfl, ⟨method, found, plain, auth⟩, receiver⟩
    obtain ⟨o, f, env, fields, live, ordinary, code, kind, site⟩ := keyAt_closure receiver
    exact CallableOrigin.lookup_of_closure found plain auth live ordinary code kind site

/-- Evaluate the actual reinstallation, retaining its equality to the checked
layout. Probe executions are diagnostics, never startup certificates. -/
structure Replay (plan : Plan) (tree : Readback) (fuel : Nat) where
  physical : GraphRealization.Realized plan.input plan.initial plan.final plan.ops tree
  program : Program
  decoded : reinstall (GraphRealization.decode plan.input plan.final tree) plan.final.templates = .ok program
  original : Run plan.initial.installed [] fuel
  staged : Run program plan.final.startupDisplay fuel

def replay? (plan : Plan) (tree : Readback) (fuel : Nat) : Option (Replay plan tree fuel) := do
  let ⟨checked⟩ ← (GraphRealization.check plan.input plan.initial plan.final tree).toOption
  let physical := checked.strict plan.initialized plan.moved
  let ⟨program, hd, _⟩ ← physical.output.toOption
  return ⟨physical, program, hd,
    ← run? plan.initial.installed [] fuel, ← run? program plan.final.startupDisplay fuel⟩

variable {plan : Plan} {tree : Readback} {r : Replay plan tree n}

theorem Replay.normal (x : Replay plan tree n) :
    Machine.runProgram World.probe [] n plan.initial.installed = .ok () x.original.state ∧
    Machine.runProgram World.probe plan.final.startupDisplay n plan.final.layout.installed = .ok () x.staged.state := by
  have same := Except.ok.inj (x.physical.installed.symm.trans x.decoded)
  exact ⟨x.original.normal, by rw [same]; exact x.staged.normal⟩

structure Match (r : Replay plan tree n) (name : String) where
  cell : Addr
  addr : Addr
  key : Nat × Nat
  sourceReceiver : r.original.receiver? name = some (cell, addr)
  stagedReceiver : r.staged.receiver? name = some (cell, addr)
  sourceKey : keyAt? r.original.state addr = some key
  stagedKey : keyAt? r.staged.state addr = some key
  evidence : CallableSource.Evidence plan.input plan.initial plan.final tree key.1 key.2
  authenticated : CallableSource.check? r.physical.toChecked key.1 key.2 = some evidence

/-- The only request parameter is an export name. Neither heap address,
lexical coordinate, nor source text can be chosen independently. -/
def lookup? (x : Replay plan tree n) (name : String) : Option (Match x name) :=
  match hs : x.original.receiver? name with
  | none => none
  | some (cell, a) =>
    if ht : x.staged.receiver? name = some (cell, a) then
      match hk : keyAt? x.original.state a with
      | none => none
      | some k =>
        if hu : keyAt? x.staged.state a = some k then
          match he : CallableSource.check? x.physical.toChecked k.1 k.2 with
          | none => none
          | some e => some ⟨cell, a, k, hs, ht, hk, hu, e, he⟩
        else none
    else none

/-- The same reachable object in both runs supplies the lexical coordinate
whose raw input and reread slices are both the authenticated string. -/
theorem Match.exact {name : String} (m : Match r name) :
    r.original.exportCell? name = some m.cell ∧ r.staged.exportCell? name = some m.cell ∧
    (∀ s ∈ [r.original.state, r.staged.state], ∃ b o f env fields,
      s.cellAt m.cell = some b ∧ b.value = some (.obj m.addr) ∧
      s.objAt m.addr = some o ∧ o.proxy = none ∧
      o.code = some (.closure f env fields) ∧ f.kind = .normal ∧ f.sourceSite = some m.key) ∧
    (∃ src dst, CallableSource.locations? plan.input plan.initial plan.final tree m.key.1 = some (src, dst) ∧
      CallableSource.raw? src m.key.1 m.key.2 = some m.evidence.text ∧
      CallableSource.raw? dst m.key.1 m.key.2 = some m.evidence.text) := by
  obtain ⟨original, b, hb, vb⟩ := Run.live m.sourceReceiver
  obtain ⟨staged, c, hc, vc⟩ := Run.live m.stagedReceiver
  refine ⟨original, staged, ?_, m.evidence.exact⟩
  intro s hs
  simp only [List.mem_cons, List.not_mem_nil, or_false] at hs
  rcases hs with rfl | rfl
  · obtain ⟨o, f, env, fields, h⟩ := keyAt_closure m.sourceKey
    exact ⟨b, o, f, env, fields, hb, vb, h⟩
  · obtain ⟨o, f, env, fields, h⟩ := keyAt_closure m.stagedKey
    exact ⟨c, o, f, env, fields, hc, vc, h⟩

theorem Match.alias {x y : String} (a : Match r x) (b : Match r y)
    (same : a.addr = b.addr) : a.key = b.key ∧ a.evidence.text = b.evidence.text := by
  have source := a.sourceKey
  rw [same, b.sourceKey] at source
  have key := (Option.some.inj source).symm
  have unique {i j : Nat × Nat} (sameKey : i = j)
      (u : CallableSource.Evidence plan.input plan.initial plan.final tree i.1 i.2)
      (v : CallableSource.Evidence plan.input plan.initial plan.final tree j.1 j.2) :
      u.text = v.text := by
    cases sameKey
    exact CallableSource.Evidence.unique u v
  exact ⟨key, unique key a.evidence b.evidence⟩

end EsmSplit.Approaches.Operations.CallableReceiver

end
