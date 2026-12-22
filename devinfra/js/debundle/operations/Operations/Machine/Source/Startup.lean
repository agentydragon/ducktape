module

public import Operations.Machine.Source.Calls
public import Operations.Machine.Source.Factory
public import Operations.Machine.Source.Method
public import Operations.Machine.Source.Prefix
public import Operations.Machine.Source.Read

@[expose] public section

namespace EsmSplit.Approaches.Operations.MachineSourceStartup

open CoreJS ModuleFiles SourceAllocation SourceLinkOrigin SourceStartupOrigin MachineSourceFactory

variable {p : CallableReceiver.Plan} {tree : Readback} {c : SourceReplayWorld.Certified p tree}
    {origin : Origin c} {program : Program}

/-- A reader created and used in the same linked schedule. The intervening
units run after the factory declaration has restored the root region. -/
structure Startup (h : Hoist origin program) (n : Nat)
    (execute : List LinkedUnit → M World.probe Unit := Machine.runUnits (n + 17)) where
  make : Creation h n execute
  pre : List LinkedUnit
  id : Nat
  env : Env
  result : Name
  rest : List LinkedUnit
  before : S
  schedule : make.rest = pre ++ (id, .decl .const result (SourceMethod.expression make.name), env) :: rest
  reached : execute pre {make.saved with region := 0} = .ok () before
  reader : AtRead make.allocation {before with region := id + 1} env make.name (n + 5)
  method : getProp (Machine.call (n + 11)) (.obj make.allocation.addr) (.str "toString")
    {before with region := id + 1} = .ok (.obj functionToString) {before with region := id + 1}
  after : S
  stored : initVar env result (.str origin.text) {before with region := id + 1} = .ok () after

open SourceReadFrame

inductive Path where
  | stock
  | independentDecls
  | checkedCalls
  | revalidate

/-- A returned source read must use the entered closure's actual receiver.
A getter is not an ordinary read, even if it would return the intrinsic. -/
def returnedMethod? (s : S) (u : LinkedUnit) : Option Unit := do
  let .decl .const x (.call (.var f) [.var arg]) := u.stmt | none
  let some dest := u.env.vars.lookup x | none
  guard (dest.region == u.id + 1)
  let start := {s with region := u.id + 1}
  let .ok (.obj fn) _ := readVar u.env f start | none
  let .ok v _ := readVar u.env arg start | none
  let some o := start.objAt fn | none
  guard o.proxy.isNone
  let some (.closure (.mk tag .normal false params [.ret e] site) closed []) := o.code | none
  let .callMethod (.var name) _ [] := e | none
  guard (SyntaxMatch.exprEq e (SourceMethod.expression name)).isSome
  let .ok inner entered := enterFunction (.mk tag .normal false params [.ret e] site)
    closed .undef [v] .undef start | none
  let .ok (.obj receiver) _ := readVar inner name entered | none
  guard (SourceMethod.intrinsic? entered receiver).isSome

/-- Certify each declaration at its reached state. Check that the authenticated
step changed only its own row, before proceeding to the next declaration. -/
def authenticatedPrefix? (view : LiveClosureSource.View p tree) (calls : Bool) (rows : List Nat)
    (n : Nat) (s : S) : (xs : List LinkedUnit) →
    Option {t // MachineSourceCalls.units .method (LiveClosureSource.dispatch view) (n + 17) xs s =
      .ok () t ∧ Kept rows s t}
  | [] => some ⟨s, rfl, fun _ _ => rfl, fun _ _ => rfl, rfl⟩
  | u :: us => do
    let r := u.id + 1
    if away : r ∉ rows then
      unless (MachineRegion.local? World.probe (n + 9) u.id u).isSome do
        guard calls
        unless (SourceCallFrame.machineStep? rows (n + 2) s u).isSome do
          returnedMethod? s u
      let run := ReturnArgument.advance .method (LiveClosureSource.dispatch view) (n + 17)
      match ran : inRegion u.id (run (.stmt u.env u.stmt, []) >>= Machine.Ret.flow?) s with
      | .ok flow mid =>
        let some heap := mid.heap[r]? | none
        let some cells := mid.cells[r]? | none
        let ⟨same⟩ ← StateMatch.probe mid (s.put r heap cells)
        have kept : Kept rows s mid := by
          rw [same]
          have outside (a : Addr) (h : a.region ∈ rows) : a.region ≠ r := fun e => away (e ▸ h)
          exact ⟨fun a h => (s.cellAt_put r heap cells a).trans (ite_eq_right (outside a h)),
            fun a h => (s.objAt_put r heap cells a).trans (ite_eq_right (outside a h)), rfl⟩
        let ⟨t, rest, later⟩ ← authenticatedPrefix? view calls rows n mid us
        return ⟨t, by
          change (inRegion u.id (run (.stmt u.env u.stmt, []) >>= Machine.Ret.flow?) >>=
            fun _ => MachineSourceCalls.units .method (LiveClosureSource.dispatch view) (n + 17) us) s = _
          rw [M.bind_apply, ran]
          exact rest, kept.trans later⟩
      | _ => none
    else none

abbrev execute (c : SourceReplayWorld.Certified p tree) (n : Nat) (path : Path) :
    List LinkedUnit → M World.probe Unit :=
  match path with
  | .stock => Machine.runUnits (n + 17)
  | _ => MachineSourceCalls.units .method (LiveClosureSource.dispatch c.view) (n + 17)

def readAt? (h : Hoist origin program) (n : Nat) (path : Path)
    (make : Creation h n (execute c n path)) (pre : List LinkedUnit) (id : Nat) (env : Env) :
    Option {t // execute c n path pre {make.saved with region := 0} = .ok () t ∧
      AtRead make.allocation {t with region := id + 1} env make.name (n + 5)} := do
  let s := {make.saved with region := 0}
  if path matches .revalidate then
    match reached : execute c n path pre s with
    | .ok () t =>
      let inside := {t with region := id + 1}
      let ⟨receiver⟩ ← SourceMethod.returns? (readVar env make.name) inside (.obj make.allocation.addr) inside
      let ⟨live, capture, intrinsic⟩ ← make.allocation.observe? inside make.allocation.addr (n + 5)
      return ⟨t, reached, receiver, live, capture, intrinsic⟩
    | _ => none
  else
    let ⟨rows, carry⟩ ← protectedRows? make.allocation make.env make.name make.saved make.initialized env (n + 5)
    let ⟨t, reached, kept⟩ ← (show Option {t // execute c n path pre s = .ok () t ∧ Kept rows s t} from
      match path with
      | .stock => SourceCallFrame.machinePrefix? rows (n + 2) s pre
      | .independentDecls => authenticatedPrefix? c.view false rows n s pre
      | .checkedCalls => authenticatedPrefix? c.view true rows n s pre
      | .revalidate => none)
    return ⟨t, reached, carry _ ⟨kept.cell, kept.obj, kept.display⟩⟩

/-- Select both declarations by unit ID. The read must refer to the saved
binding. A failed preservation check never falls back to inspecting the
reader at the end of the prefix. -/
def startup? (h : Hoist origin program) (n makeId readId : Nat) (path : Path := .stock) :
    Option (Startup h n (execute c n path)) := do
  let make ← creation? h n makeId (execute c n path)
  let i := make.rest.findIdx (·.id == readId)
  match cut : make.rest.drop i with
  | (id, .decl .const result rhs, env) :: rest =>
    guard (id == readId)
    let ⟨expr⟩ ← SyntaxMatch.exprEq rhs (SourceMethod.expression make.name)
    let ⟨before, reached, reader⟩ ← readAt? h n path make (make.rest.take i) id env
    let inside := {before with region := id + 1}
    -- Stock startup requires an ordinary lookup. Authenticated startup
    -- can also verify an effectful lookup that leaves the exact state intact.
    let lookup := Machine.call (W := World.probe) (n + 11)
    let ⟨method⟩ ← if path matches .stock then
        (SourceMethod.intrinsic? inside make.allocation.addr).map fun h => PLift.up (h.down lookup)
      else SourceMethod.checked? lookup make.allocation.addr inside
    match stored : initVar env result (.str origin.text) inside with
    | .ok () after =>
      return ⟨make, make.rest.take i, id, env, result, rest, before,
        by rw [expr] at cut; rw [← cut, List.take_append_drop],
        reached, reader, method, after, stored⟩
    | _ => none
  | _ => none

variable {h : Hoist origin program} {n : Nat}

/-- Run from link with just the selected method dispatch open. The getter
lookup, binding and suffix all use the ordinary machine. -/
def Startup.run (r : Startup h n) (call : Nat → Call World.probe) : Res World.probe Unit :=
  (Machine.runUnits (n + 17) (r.make.prefix r.pre) >>= fun _ =>
    MachineSourceMethod.resume call (n + 6) r.id r.env r.result r.make.name r.rest) h.linked.ready

theorem Startup.stock (r : Startup h n) :
    Machine.runUnits (n + 17) (unitsOf h.linked.linked) h.linked.ready = r.run Machine.call := by
  rw [r.make.resume.2, r.schedule, Startup.run, M.bind_apply, r.make.through, r.reached]
  exact MachineSourceMethod.run (n := n + 6) r.reached r.id r.env r.result r.make.name r.rest

/-- The exact hoist supplies the factory closure. The captured value and
authenticated text refer to the same allocated reader. The remaining units
see the text binding even if one of them later throws. -/
theorem Startup.source (r : Startup h n) :
    r.make.allocation.closed = captured h.scope origin.d.factory ∧
    r.make.allocation.readBoth (n + 5) {r.before with region := r.id + 1} =
      .ok (.num r.make.arg, .str origin.text) {r.before with region := r.id + 1} ∧
    r.run (LiveClosureSource.dispatch c.view) =
      Machine.runUnits (n + 17) r.rest {r.after with region := 0} := by
  obtain ⟨receiver, _, value, text⟩ := r.reader
  refine ⟨r.make.resume.1, r.make.allocation.readBoth_ok value text, ?_⟩
  rw [Startup.run, M.bind_apply, r.make.through, r.reached]
  exact MachineSourceMethod.source c.view (n := n + 6) (s := r.before) (id := r.id)
    receiver r.method text r.stored r.rest

end EsmSplit.Approaches.Operations.MachineSourceStartup

end
