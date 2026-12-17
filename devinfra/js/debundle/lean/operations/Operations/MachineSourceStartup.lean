module

public import Operations.MachineSourceFactory
public import Operations.MachineSourceMethod
public import Operations.MachineSourcePrefix
public import Operations.MachineSourceRead

@[expose] public section

namespace EsmSplit.Approaches.Operations.MachineSourceStartup

open CoreJS ModuleFiles SourceAllocation SourceLinkOrigin SourceStartupOrigin MachineSourceFactory

variable {p : CallableReceiver.Plan} {tree : Readback} {c : SourceReplayWorld.Certified p tree}
    {origin : Origin c} {program : Program}

/-- A reader created and used in the same linked schedule. The intervening
units run after the factory declaration has restored the root region. -/
structure Startup (h : Hoist origin program) (n : Nat) where
  make : Creation h n
  pre : List LinkedUnit
  id : Nat
  env : Env
  result : Name
  rest : List LinkedUnit
  before : S
  schedule : make.rest = pre ++ (id, .decl .const result (SourceMethod.expression make.name), env) :: rest
  reached : Machine.runUnits (n + 17) pre {make.saved with region := 0} = .ok () before
  reader : AtRead make.allocation {before with region := id + 1} env make.name (n + 5)
  method : getProp (Machine.call (n + 11)) (.obj make.allocation.addr) (.str "toString")
    {before with region := id + 1} = .ok (.obj functionToString) {before with region := id + 1}
  after : S
  stored : initVar env result (.str origin.text) {before with region := id + 1} = .ok () after

/-- Select both declarations by unit ID. The read must refer to the saved
binding. A failed preservation check never falls back to inspecting the
reader at the end of the prefix. -/
def startup? (h : Hoist origin program) (n makeId readId : Nat) : Option (Startup h n) := do
  let make ← creation? h n makeId
  let i := make.rest.findIdx (·.id == readId)
  match cut : make.rest.drop i with
  | (id, .decl .const result rhs, env) :: rest =>
    guard (id == readId)
    let ⟨expr⟩ ← SyntaxMatch.exprEq rhs (SourceMethod.expression make.name)
    let ⟨rows, carry⟩ ← protectedRows? make.allocation make.env make.name make.saved make.initialized env (n + 5)
    let ⟨before, reached, kept⟩ ← SourceCallFrame.machinePrefix? rows (n + 2)
      {make.saved with region := 0} (make.rest.take i)
    let inside := {before with region := id + 1}
    let ⟨method⟩ ← SourceMethod.intrinsic? inside make.allocation.addr
    match stored : initVar env result (.str origin.text) inside with
    | .ok () after =>
      return ⟨make, make.rest.take i, id, env, result, rest, before,
        by rw [expr] at cut; rw [← cut, List.take_append_drop],
        reached, carry inside ⟨kept.cell, kept.obj, kept.display⟩, method _, after, stored⟩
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
