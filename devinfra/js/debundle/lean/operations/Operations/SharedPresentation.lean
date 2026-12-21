module

public import Operations.Display.Move
public import Operations.Machine.Checkpoint
public import Operations.Ordered.Placement
public import Operations.PresentedCall

public section

namespace EsmSplit.Approaches.Operations.SharedPresentation

open CoreJS CoreJS.LinkedBehavior ModuleFiles CallableReceiver

/-- Select the outer declaration only. Nested functions have their own source sites. -/
@[expose] def declaration? (loc : CallableSource.Location) : Option String := do
  match loc.node.item with
  | .statement (.declaration (.function_ f)) | .exportNamed { declaration := some (.function_ f), .. } =>
    return (← f.id).name
  | _ => none

/-- The binding key comes from the input declaration. Its rendered name
must also be the identifier in the physical, still renamed file. -/
structure Checked (p : Plan) (tree : Readback) (unit : Nat) where
  source : StartupPresentation.Evidence p tree (unit, 1)
  original : String
  declared : declaration? source.input = some original
  printed : declaration? source.output = some (p.final.startupDisplay.render ⟨unit, original⟩)
  placement : OrderedPlacement p.final.installed p.final.layout.installed
  ordered : p.final.layout.proof = .ordered placement

open DisplayMove (inspectValue verify)

def check (p : Plan) (tree : Readback) (unit : Nat) : Except String (Checked p tree unit) := do
  let v ← StartupPresentation.prepare p tree (unit, 1)
  let ⟨some name, declared⟩ := inspectValue (declaration? v.input) | throw "expected a function declaration"
  let ⟨printed⟩ ← verify (declaration? v.output = some (p.final.startupDisplay.render ⟨unit, name⟩))
    "physical name differs from the accepted display"
  match ordered : p.final.layout.proof with
  | .ordered saved => return ⟨v, name, declared, printed, saved, ordered⟩
  | .initial _ | .certified _ | .behavioral .. => throw "shared presentation requires ordered links"

variable {p : Plan} {tree : Readback} {unit : Nat} {W : World}

theorem Checked.links (c : Checked p tree unit) :
    HoistedFunctionLink.OrderedLinks p.initial.installed p.final.layout.installed := by
  rw [← (GraphState.applyAll_context p.moved).1]
  exact c.placement.links

/-- Syntax can still agree after a comment changes. Such a file cannot
supply this certificate, even if no execution would read the comment. -/
theorem stale {src dst}
    (located : CallableSource.locations? p.input p.initial p.final tree unit = some (src, dst))
    (mismatch : CallableSource.raw? dst unit 1 ≠ SourcePresentation.expected? p .final (unit, 1)) :
    ¬ Nonempty (Checked p tree unit) := by
  rintro ⟨c⟩
  have output := congrArg Prod.snd (Option.some.inj (located.symm.trans c.source.located))
  apply mismatch
  change dst = c.source.output at output
  rw [output, c.source.raw, c.source.derived]

/-- Opaque engine failures are model stops, never observable user throws. -/
abbrev Completion := Except { v : Val // v.engineError = false } Unit

@[expose] def finish (s : State W) : Completion → Res W Unit
  | .ok () => .ok () s
  | .error value => .throw value.val s

/-- Only the source run is inspected. The export can be an alias. Check
the live receiver and its actual descriptor after startup, even on throw. -/
structure Client (c : Checked p tree unit) (w : World) (start : Program → Res w Unit) (name : String) where
  same : start p.initial.installed = start p.final.layout.installed
  state : State w
  ending : Completion
  reached : start p.initial.installed = finish state ending
  idle : state.jobs.isEmpty = true
  cell : Addr
  exported : ∃ cells, exports w p.initial.installed = some cells ∧ (name, cell) ∈ cells
  addr : Addr
  live : ∃ mutable, state.cellAt cell = some ⟨some (.obj addr), mutable⟩
  descriptor : ∃ o, state.objAt addr = some o ∧ o.proxy = none ∧
    o.props.lookup (.str "name") = some (.named ⟨unit, c.original⟩ false false true)
  site : keyAt? state addr = some (unit, 1)
  method : SourcePresentation.authentic state = true
  shown : state.display = p.final.startupDisplay

private def completed (result : Res W Unit) :
    Except String { x : State W × Completion // result = finish x.1 x.2 } :=
  match result with
  | .ok () s => .ok ⟨(s, .ok ()), rfl⟩
  | .throw v s =>
    if actual : v.engineError = false then .ok ⟨(s, .error ⟨v, actual⟩), rfl⟩
    else .error "opaque engine error"
  | _ => .error "startup did not complete or throw"

def inspectWith (c : Checked p tree unit) (start : Program → Res W Unit)
    (sameRun : start p.initial.installed = start p.final.layout.installed) (name : String) :
    Except String (Client c W start name) := do
  let ⟨(s, ending), reached⟩ ← completed (start p.initial.installed)
  let ⟨idle⟩ ← verify (s.jobs.isEmpty = true) "pending jobs at synchronous exit"
  let ⟨some cells, resolved⟩ := inspectValue (exports W p.initial.installed) | throw "missing exports"
  let ⟨some cell, found⟩ := inspectValue (cells.lookup name) | throw "missing public name"
  let ⟨some ⟨some (.obj addr), mutable⟩, live⟩ := inspectValue (s.cellAt cell) | throw "expected a live object"
  let ⟨site⟩ ← verify (keyAt? s addr = some (unit, 1)) "wrong callable origin"
  let ⟨some obj, present⟩ := inspectValue (s.objAt addr) | throw "missing receiver"
  let ⟨plain⟩ ← verify (obj.proxy = none) "proxy receiver"
  let ⟨some (.named key false false true), field⟩ := inspectValue (obj.props.lookup (.str "name"))
    | throw "missing binding-derived name"
  let ⟨same⟩ ← verify (key = ⟨unit, c.original⟩) "wrong display key"
  let ⟨method⟩ ← verify (SourcePresentation.authentic s = true) "inauthentic intrinsic"
  let ⟨shown⟩ ← verify (s.display = p.final.startupDisplay) "stale display"
  return ⟨sameRun, s, ending, reached, idle, cell, ⟨cells, resolved, lookup_mem found⟩, addr, ⟨mutable, live⟩,
    ⟨obj, present, plain, by rw [field, same]⟩, site, method, shown⟩

/-- The physically decoded program has the same ending and live export.
The two reads on that cell recover the physical declaration's identifier
and exact UTF-16 slice, with the latter independently predicted from input. -/
theorem Client.reflection {c : Checked p tree unit} {start name} (r : Client c W start name) :
    ∃ candidate src dst label text,
      reinstall (GraphRealization.decode p.input p.final tree) p.final.templates =
        .ok candidate ∧
      CallableSource.locations? p.input p.initial p.final tree unit = some (src, dst) ∧
      declaration? src = some c.original ∧ declaration? dst = some label ∧
      label = p.final.startupDisplay.render ⟨unit, c.original⟩ ∧
      SourcePresentation.expected? p .final (unit, 1) = some text ∧
      CallableSource.raw? dst unit 1 = some text ∧
      ∀ program ∈ [p.initial.installed, candidate],
        start program = finish r.state r.ending ∧
        (∃ cells, exports W program = some cells ∧ (name, r.cell) ∈ cells) ∧
        ∀ n, c.source.reflect n r.cell r.state = .ok (.str label, .str text) r.state := by
  obtain ⟨a, b, source, target, perm⟩ := c.links.sameExports W
  obtain ⟨cells, resolved, member⟩ := r.exported
  cases source.symm.trans resolved
  refine ⟨_, _, _, _, _, c.source.realized.installed, c.source.located, c.declared, c.printed, rfl,
    c.source.derived, c.source.raw, ?_⟩
  intro program mem
  have both : start program = finish r.state r.ending ∧
      ∃ cells, exports W program = some cells ∧ (name, r.cell) ∈ cells := by
    simp only [List.mem_cons, List.not_mem_nil, or_false] at mem
    rcases mem with rfl | rfl
    · exact ⟨r.reached, r.exported⟩
    · exact ⟨r.same.symm.trans r.reached, b, target, perm.mem_iff.mp member⟩
  refine ⟨both.1, both.2, fun n => ?_⟩
  obtain ⟨mutable, binding⟩ := r.live
  obtain ⟨o, present, plain, field⟩ := r.descriptor
  exact c.source.reflect_at binding present plain field ⟨r.shown, r.method, r.site⟩ n

/-- Reuse the machine evidence saved by the accepted placement. The
one-tick case needs the first actions of the full schedules to agree.
The physical text and matching exports alone cannot prove this step. -/
def Checked.checkpoint (c : Checked p tree unit) (fuel : Nat) :
    Except String (PLift (∀ w d, beforeJobs w d fuel p.initial.installed =
      beforeJobs w d fuel p.final.layout.installed)) := do
  let original ← p.final.originalLink
  let pair : CheckedProbePair p.final.installed p.final.layout.installed :=
    ⟨original.link, ← p.final.layout.link⟩
  let some ⟨same⟩ := c.placement.before? pair fuel | throw "missing machine checkpoint"
  return ⟨by
    rw [← (GraphState.applyAll_context p.moved).1]
    exact same⟩

/-- Run stock startup once. Only the later reflection uses the verified
slice. Source-sensitive calls during startup need their own dispatcher. -/
def inspectMachine (c : Checked p tree unit) (w : World) (fuel : Nat) (name : String) :
    Except String (Client c w (Machine.runProgram w p.final.startupDisplay fuel) name) := do
  let ⟨same⟩ ← c.checkpoint fuel
  inspectWith c (Machine.runProgram w p.final.startupDisplay fuel)
    (MachineCheckpoint.transfer (same w p.final.startupDisplay)) name

end EsmSplit.Approaches.Operations.SharedPresentation

end
