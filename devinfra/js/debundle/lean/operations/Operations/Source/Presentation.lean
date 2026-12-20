module

public import Operations.Callable.Receiver
public import EsmSplit.CoreJS.Equivalence.StateMatch
public import EsmSplit.ESTree.OutputCheck

@[expose] public section

namespace EsmSplit.Approaches.Operations.SourcePresentation

open CoreJS ModuleFiles CallableReceiver

inductive Mode where
  | unchanged
  | final

abbrev Key := Nat × Nat

/-- Input-only prediction. The original parser supplies UTF-16 identifier
spans; only the final accepted binding map selects replacement spellings.
Use the original node too, so no emitted literal can authorize an edit. -/
def expected? (plan : Plan) (mode : Mode) (key : Key) : Option String := do
  let unit ← (plan.initial.locateUnitSource (.ofNat key.1)).toOption
  guard (plan.final.locateUnit (.ofNat key.1) == some (unit.module, unit.ordinal))
  let [(_, raw)] := plan.sources.filter (·.1 == unit.module) | none
  let [part] := plan.final.parts.toList.filter (·.file.name == unit.module) | none
  guard (part.file.source == raw)
  let original := CallableSource.Location.mk raw unit.node
  let pristine ← CallableSource.raw? original key.1 key.2
  match mode with
  | .unchanged => return pristine
  | .final =>
    let spans ← CallableSource.ranges? key.1 unit.node.item
    let span ← spans[key.2 - 1]?
    let input ← (ESTree.OutputCheck.original raw part.renames).toOption
    (input.renderSlice span (ESTree.Node.ofModuleItem unit.node.item)).toOption

variable {plan : Plan} {tree : Readback} {fuel : Nat} {mode : Mode} {name : String}

structure View (r : Replay plan tree fuel) (mode : Mode) (name : String) where
  cell : Addr
  addr : Addr
  key : Key
  text : String
  original : r.original.receiver? name = some (cell, addr)
  staged : r.staged.receiver? name = some (cell, addr)
  before : keyAt? r.original.state addr = some key
  after : keyAt? r.staged.state addr = some key
  derived : expected? plan mode key = some text
  physical : ∃ src dst, CallableSource.locations? plan.input plan.initial plan.final tree key.1 =
    some (src, dst) ∧ CallableSource.raw? dst key.1 key.2 = some text

variable {r : Replay plan tree fuel}

/-- The caller chooses the public export, never a source coordinate or text. -/
def check? (r : Replay plan tree fuel) (mode : Mode) (name : String) : Option (View r mode name) := do
  match source : r.original.receiver? name with
  | none => none
  | some (cell, addr) =>
    if staged : r.staged.receiver? name = some (cell, addr) then
      match before : keyAt? r.original.state addr with
      | none => none
      | some key =>
        if after : keyAt? r.staged.state addr = some key then
          match derived : expected? plan mode key with
          | none => none
          | some text =>
            match located : CallableSource.locations? plan.input plan.initial plan.final tree key.1 with
            | none => none
            | some (src, dst) =>
              if exactText : CallableSource.raw? dst key.1 key.2 = some text then
                return ⟨cell, addr, key, text, source, staged, before, after, derived, src, dst, located, exactText⟩
              else none
        else none
    else none

theorem View.installed (v : View r mode name) :
    reinstall (GraphRealization.decode plan.input plan.final tree) plan.final.templates = .ok plan.final.layout.installed ∧
    Machine.runProgram World.probe plan.final.startupDisplay fuel plan.final.layout.installed = .ok () r.staged.state ∧
    r.original.exportCell? name = some v.cell ∧ r.staged.exportCell? name = some v.cell ∧
    (∀ s ∈ [r.original.state, r.staged.state], ∃ b o f env fields,
      s.cellAt v.cell = some b ∧ b.value = some (.obj v.addr) ∧
      s.objAt v.addr = some o ∧ o.proxy = none ∧
      o.code = some (.closure f env fields) ∧ f.kind = .normal ∧ f.sourceSite = some v.key) ∧
    expected? plan mode v.key = some v.text ∧
    ∃ src dst, CallableSource.locations? plan.input plan.initial plan.final tree v.key.1 =
      some (src, dst) ∧ CallableSource.raw? dst v.key.1 v.key.2 = some v.text := by
  obtain ⟨left, b, hb, vb⟩ := Run.live v.original
  obtain ⟨right, c, hc, vc⟩ := Run.live v.staged
  refine ⟨r.physical.installed, r.normal.2, left, right, ?_, v.derived, v.physical⟩
  intro s hs
  simp only [List.mem_cons, List.not_mem_nil, or_false] at hs
  rcases hs with rfl | rfl
  · obtain ⟨o, f, env, fields, h⟩ := keyAt_closure v.before
    exact ⟨b, o, f, env, fields, hb, vb, h⟩
  · obtain ⟨o, f, env, fields, h⟩ := keyAt_closure v.after
    exact ⟨c, o, f, env, fields, hc, vc, h⟩

def authentic {W : World} (s : State W) : Bool :=
  match s.objAt functionToString with
  | some method => match method.proxy, method.code with
    | none, some (.host id) => id == IntrinsicName.functionPrototypeToString
    | _, _ => false
  | none => false

/-- The address alone does not identify the intrinsic once arguments
have run. Check the current object and exclude proxies. -/
theorem authentic_iff {W : World} {s : State W} :
    authentic s = true ↔ ∃ method, s.objAt functionToString = some method ∧ method.proxy = none ∧
      method.code = some (.host IntrinsicName.functionPrototypeToString) := by
  constructor
  · intro auth
    unfold authentic at auth
    split at auth
    · rename_i method found
      split at auth
      · rename_i id plain code
        exact ⟨method, found, plain, by rw [code, eq_of_beq auth]⟩
      · contradiction
    · contradiction
  · rintro ⟨method, found, plain, code⟩
    simp [authentic, found, plain, code]

/-- Both presentations check the same live heap. The post-startup
view also pins the receiver address and compares the full probe state. -/
abbrev Ready {W : World} (s : State W) (display : Display) (addr : Addr) (key : Key) : Prop :=
  s.display = display ∧ authentic s = true ∧ keyAt? s addr = some key

/-- A single opt-in invocation on the authenticated post-startup heap.
Ordinary calls (including overrides) and zero fuel use the startup machine. -/
def dispatch (view : View r mode name) (n : Nat) : Call World.probe := fun callee this args s =>
  if n > 0 ∧ callee = .obj functionToString then
    if this = .obj view.addr ∧ Ready s plan.final.startupDisplay view.addr view.key then
      match StateMatch.probe s r.staged.state with
      | some _ => .ok (.str view.text) s
      | none => .unknown (.model "different presentation state") s
    else .unknown (.model "unverified presentation receiver") s
  else Machine.call n callee this args s

theorem dispatch_exact (v : View r mode name) {n this args s value t}
    (ok : dispatch v (n + 1) (.obj functionToString) this args s = .ok value t) :
    t = s ∧ s = r.staged.state ∧ s.display = plan.final.startupDisplay ∧
    this = .obj v.addr ∧ keyAt? s v.addr = some v.key ∧
    (∃ method, s.objAt functionToString = some method ∧ method.proxy = none ∧
      method.code = some (.host IntrinsicName.functionPrototypeToString)) ∧
    value = .str v.text ∧ expected? plan mode v.key = some v.text ∧
    ∃ src dst, CallableSource.locations? plan.input plan.initial plan.final tree v.key.1 =
      some (src, dst) ∧ CallableSource.raw? dst v.key.1 v.key.2 = some v.text := by
  simp only [dispatch, Nat.succ_pos, and_self, ↓reduceIte] at ok
  split at ok
  · rename_i valid
    obtain ⟨receiver, shown, auth, site⟩ := valid
    cases eq : StateMatch.probe s r.staged.state with
    | none => simp [eq] at ok
    | some same =>
      simp only [eq, Res.ok.injEq] at ok
      exact ⟨ok.2.symm, same.down, shown, receiver, site, authentic_iff.mp auth, ok.1.symm, v.derived, v.physical⟩
  · contradiction

end EsmSplit.Approaches.Operations.SourcePresentation

end
