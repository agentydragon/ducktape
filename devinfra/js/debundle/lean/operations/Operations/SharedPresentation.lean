module

public import Operations.DisplayMove
public import Operations.SourceReplayWorld
public import Operations.StartupPresentation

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
  links : HoistedFunctionLink.OrderedLinks p.initial.installed p.final.layout.installed

open DisplayMove (inspectValue verify)

def check (p : Plan) (tree : Readback) (unit : Nat) : Except String (Checked p tree unit) := do
  let v ← StartupPresentation.prepare p tree (unit, 1)
  let ⟨some name, declared⟩ := inspectValue (declaration? v.input) | throw "expected a function declaration"
  let ⟨printed⟩ ← verify (declaration? v.output = some (p.final.startupDisplay.render ⟨unit, name⟩))
    "physical name differs from the accepted display"
  if tag : (p.final.layout.proof matches .ordered _) = true then
    return ⟨v, name, declared, printed, GraphState.applyAll_orderedLinks p.moved (by
      cases h : p.final.layout.proof <;> simp [h] at tag ⊢)⟩
  else throw "shared presentation requires ordered links"

variable {p : Plan} {tree : Readback} {unit : Nat} {W : World}

@[expose] def Checked.start (c : Checked p tree unit) (w : World) (fuel : Nat) : Program → Res w Unit :=
  LiveClosureSource.run (StartupPresentation.invoke (some c.source)) p.final.startupDisplay fuel

/-- Also usable by clients of selector readback. Keep the reinstallation
inside the conclusion so the caller cannot substitute a planned program. -/
theorem orderedReadback {input initial final ops}
    (physical : GraphRealization.Realized input initial final ops tree)
    (links : HoistedFunctionLink.OrderedLinks initial.installed final.layout.installed) :
    ∃ candidate, (GraphRealization.decode input final tree >>=
      (LinkedInput.installTemplates · final.templates)) = .ok candidate ∧
      SameExports initial.installed candidate ∧
      ∀ (w : World) (call : Nat → Call w) (fuel : Nat),
        let start := LiveClosureSource.run call final.startupDisplay fuel
        start initial.installed = start candidate :=
  ⟨_, physical.installed, links.sameExports, fun _ _ _ => SourceReplayWorld.ordered _ links _ _⟩

/-- The shared spelling can change control flow relative to the old text.
Even independently verified readbacks of this plan give the same result,
including stops. Constructing the certificate requires neither execution. -/
theorem Checked.preserves (c : Checked p tree unit) :
    ∃ candidate, (GraphRealization.decode p.input p.final tree >>=
      (LinkedInput.installTemplates · p.final.templates)) = .ok candidate ∧
      SameExports p.initial.installed candidate ∧
      ∀ {other : Readback} (reference : Checked p other unit) w fuel,
        reference.start w fuel p.initial.installed = c.start w fuel candidate := by
  obtain ⟨candidate, decoded, same, ordered⟩ := orderedReadback c.source.realized c.links
  refine ⟨candidate, decoded, same, ?_⟩
  intro other reference w fuel
  unfold start
  rw [StartupPresentation.invoke_unique (W := w) reference.source c.source]
  exact ordered w _ fuel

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
structure Client (c : Checked p tree unit) (w : World) (fuel : Nat) (name : String) where
  state : State w
  ending : Completion
  reached : c.start w fuel p.initial.installed = finish state ending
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

def inspect (c : Checked p tree unit) (w : World) (fuel : Nat) (name : String) :
    Except String (Client c w fuel name) := do
  let ⟨(s, ending), reached⟩ ← completed (c.start w fuel p.initial.installed)
  let ⟨idle⟩ ← verify (s.jobs.isEmpty = true) "pending jobs at synchronous exit"
  let ⟨some cells, resolved⟩ := inspectValue (exports w p.initial.installed) | throw "missing exports"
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
  return ⟨s, ending, reached, idle, cell, ⟨cells, resolved, lookup_mem found⟩, addr, ⟨mutable, live⟩,
    ⟨obj, present, plain, by rw [field, same]⟩, site, method, shown⟩

/-- Like reading `fn.name` and applying the intrinsic to the same value.
An own toString override does not participate in this explicit call. -/
@[expose] def Checked.reflect (c : Checked p tree unit) (n : Nat) (cell : Addr) : M W (Val × Val) := do
  let fn ← readCell cell
  let name ← getProp (callFn n) fn (.str "name")
  let text ← StartupPresentation.dispatch (some c.source) (n + 1) (.obj functionToString) fn []
  return (name, text)

/-- The physically decoded program has the same ending and live export.
The two reads on that cell recover the physical declaration's identifier
and exact UTF-16 slice, with the latter independently predicted from input. -/
theorem Client.reflection {c : Checked p tree unit} {fuel name} (r : Client c W fuel name) :
    ∃ candidate src dst label text,
      (GraphRealization.decode p.input p.final tree >>= (LinkedInput.installTemplates · p.final.templates)) =
        .ok candidate ∧
      CallableSource.locations? p.input p.initial p.final tree unit = some (src, dst) ∧
      declaration? src = some c.original ∧ declaration? dst = some label ∧
      label = p.final.startupDisplay.render ⟨unit, c.original⟩ ∧
      SourcePresentation.expected? p .final (unit, 1) = some text ∧
      CallableSource.raw? dst unit 1 = some text ∧
      ∀ program ∈ [p.initial.installed, candidate],
        c.start W fuel program = finish r.state r.ending ∧
        (∃ cells, exports W program = some cells ∧ (name, r.cell) ∈ cells) ∧
        ∀ n, c.reflect n r.cell r.state = .ok (.str label, .str text) r.state := by
  obtain ⟨candidate, decoded, same, runs⟩ := c.preserves
  obtain ⟨a, b, source, target, perm⟩ := same W
  obtain ⟨cells, resolved, member⟩ := r.exported
  cases source.symm.trans resolved
  refine ⟨candidate, _, _, _, _, decoded, c.source.located, c.declared, c.printed, rfl,
    c.source.derived, c.source.raw, ?_⟩
  intro program mem
  have both : c.start W fuel program = finish r.state r.ending ∧
      ∃ cells, exports W program = some cells ∧ (name, r.cell) ∈ cells := by
    simp only [List.mem_cons, List.not_mem_nil, or_false] at mem
    rcases mem with rfl | rfl
    · exact ⟨r.reached, r.exported⟩
    · exact ⟨(runs c W fuel).symm.trans r.reached, b, target, perm.mem_iff.mp member⟩
  refine ⟨both.1, both.2, fun n => ?_⟩
  obtain ⟨mutable, binding⟩ := r.live
  obtain ⟨o, present, plain, field⟩ := r.descriptor
  have read : readCell r.cell r.state = .ok (.obj r.addr) r.state := by
    simp only [readCell, M.bind_apply, getState, binding]; rfl
  simp only [Checked.reflect, M.bind_apply, read, DisplayWriter.readName present plain field n,
    StartupPresentation.dispatch_at c.source r.shown r.method r.site n [], r.shown]
  rfl

end EsmSplit.Approaches.Operations.SharedPresentation

end
