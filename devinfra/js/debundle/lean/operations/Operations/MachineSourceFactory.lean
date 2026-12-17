module

public import Operations.MachineCallBoundary
public import Operations.SourceLinkOrigin

@[expose] public section

namespace EsmSplit.Approaches.Operations.MachineSourceFactory

open CoreJS ModuleFiles SourceAllocation SourceLinkOrigin

variable {p : CallableReceiver.Plan} {tree : Readback} {c : SourceReplayWorld.Certified p tree}
    {origin : Origin c} {program : Program}

/-- A linked factory declaration and the initialized state it produces.
The prefix, the caller's binding and the factory's hoist all belong to
the same installation. -/
structure Creation (h : Hoist origin program) (n : Nat) where
  pre : List LinkedUnit
  id : Nat
  env : Env
  name : Name
  factory : Name
  arg : Float
  rest : List LinkedUnit
  before : State World.probe
  schedule : unitsOf h.linked.linked =
    pre ++ (id, .decl .const name (.call (.var factory) [.num arg]), env) :: rest
  reached : Machine.runUnits (n + 17) pre h.linked.ready = .ok () before
  resolved : Resolved h { before with region := id + 1 } env factory
  allocation : Allocation origin { before with region := id + 1 } h.fn (.num arg)
  saved : State World.probe
  initialized : initVar env name (.obj allocation.addr) allocation.state = .ok () saved

/-- The caller selects the unit. Recover the callee, argument and
destination from the linked syntax before executing the prefix. -/
def creation? (h : Hoist origin program) (n unit : Nat) : Option (Creation h n) := do
  let xs := unitsOf h.linked.linked
  let i := xs.findIdx (·.id == unit)
  match cut : xs.drop i with
  | (id, .decl .const name (.call (.var factory) [.num arg]), env) :: rest =>
    guard (id == unit)
    match reached : Machine.runUnits (n + 17) (xs.take i) h.linked.ready with
    | .ok () before =>
      let start := { before with region := id + 1 }
      let ⟨resolved⟩ ← resolve? h start env factory
      let a ← allocate? origin start h.fn (.num arg)
      match initialized : initVar env name (.obj a.addr) a.state with
      | .ok () saved =>
        return ⟨xs.take i, id, env, name, factory, arg, rest, before,
          by rw [← cut, List.take_append_drop], reached, resolved, a, saved, initialized⟩
      | _ => none
    | _ => none
  | _ => none

variable {h : Hoist origin program} {n : Nat}

/-- Nine transitions reach the outer call with its const frame.
The dispatch step gives the factory the remaining seven plus n ticks. -/
def Creation.segment (r : Creation h n) :
    MachineCallBoundary.Segment (n + 15) (unitsOf h.linked.linked) h.linked.ready := by
  refine ⟨r.pre, r.id, r.env, r.name, .var r.factory, [.num r.arg], r.rest, r.before,
    ⟨r.env, r.name, .obj h.fn, [.num r.arg], { r.before with region := r.id + 1 }, n + 4⟩,
    r.schedule, r.reached, ?_⟩
  let dest := Machine.Frame.declStmt r.env .const r.name
  refine .next rfl rfl (.next rfl rfl ?_)
  refine .next rfl (MachineSites.read_ok r.resolved.callee [.callCallee r.env [.num r.arg], dest]) ?_
  refine .next rfl rfl (.next rfl rfl (.next rfl rfl ?_))
  exact .next rfl rfl (.next rfl rfl (.next rfl rfl .here))

/-- Stop the linked schedule at any point after the declaration, including
just before a later call whose dispatcher will change. -/
def Creation.prefix (r : Creation h n) (later : List LinkedUnit) : List LinkedUnit :=
  r.pre ++ (r.id, .decl .const r.name (.call (.var r.factory) [.num r.arg]), r.env) :: later

theorem Creation.through (r : Creation h n) (later : List LinkedUnit) :
    Machine.runUnits (n + 17) (r.prefix later) h.linked.ready =
      Machine.runUnits (n + 17) later {r.saved with region := 0} := by
  let cut : MachineCallBoundary.Segment (n + 15) (r.prefix later) h.linked.ready :=
    ⟨r.pre, r.id, r.env, r.name, .var r.factory, [.num r.arg], later, r.before,
      r.segment.request, rfl, r.reached, r.segment.hit⟩
  refine cut.run.trans ?_
  have reply : cut.request.dispatch cut.request.state =
      .ok (.obj r.allocation.addr) r.allocation.state := r.allocation.machine n
  rw [MachineCallBoundary.Segment.resume, M.bind_apply, reply]
  change (initVar r.env r.name (.obj r.allocation.addr) >>= fun _ =>
    modifyState (fun t => {t with region := 0}) >>= fun _ => Machine.runUnits (n + 17) later)
    r.allocation.state = _
  rw [M.bind_apply, r.initialized]
  rfl

/-- Resume after binding the actual returned object. The argument cell
and the reader's prototype remain in the complete saved state. No
assumption about completion of later units is needed. -/
theorem Creation.resume (r : Creation h n) :
    r.allocation.closed = captured h.scope origin.d.factory ∧
    Machine.runUnits (n + 17) (unitsOf h.linked.linked) h.linked.ready =
      Machine.runUnits (n + 17) r.rest {r.saved with region := 0} := by
  refine ⟨r.resolved.scope r.allocation, ?_⟩
  rw [r.schedule]
  exact r.through r.rest

end EsmSplit.Approaches.Operations.MachineSourceFactory

end
