module

public import Operations.RecursiveSource
public import EsmSplit.CoreJS.StateMatch

public section

namespace EsmSplit.Approaches.Operations.SourceEvidenceReplay

open CoreJS ModuleFiles

/-- Fail closed even for identical model stops. Compare the entire probe
state, including private rows, captures, handed handles and presentation. -/
def agree (original staged : Res World.probe Unit) :
    Except String { s // original = .ok () s ∧ staged = .ok () s } := do
  match ho : original, hs : staged with
  | .ok () a, .ok () b =>
    let some ⟨same⟩ := StateMatch.probe a b | throw "startup states differ"
    return ⟨a, ho, by rw [hs, same]⟩
  | _, _ => throw "startup did not finish normally"

/-- Re-entry uses the same complete projection and authenticated readback. -/
def invoke {p : CallableReceiver.Plan} {tree : Readback} (view : LiveClosureSource.View p tree) :
    Nat → Call World.probe := RecursiveSource.call (some view)

/-- One finite diagnostic, conditional on the checked physical tree. This
does not extend Preserves: arbitrary nested expressions, the full recursive frame,
and the schedule proof for arbitrary worlds remain separate obligations. -/
structure Checked (p : CallableReceiver.Plan) (tree : Readback) (fuel : Nat) where
  view : LiveClosureSource.View p tree
  state : State World.probe
  executed : LiveClosureSource.replay view fuel invoke = .ok (.ok () state, .ok () state)

def check (p : CallableReceiver.Plan) (tree : Readback) (fuel : Nat) :
    Except String (Checked p tree fuel) := do
  let view ← LiveClosureSource.check p tree
  match ran : LiveClosureSource.replay view fuel invoke with
  | .error reason => throw reason
  | .ok (a, b) =>
    let ⟨state, ha, hb⟩ ← agree a b
    return ⟨view, state, by rw [ran, ha, hb]⟩

variable {p : CallableReceiver.Plan} {tree : Readback} {fuel : Nat}

/-- The same dispatcher, final spellings and bound executed both actual
installations before the staging callback could return success. -/
theorem Checked.normal (c : Checked p tree fuel) :
    InputSlices.required p p.final.startupDisplay = some c.view.input.entries ∧
    (GraphRealization.decode p.input p.final tree >>= (LinkedInput.installTemplates · p.final.templates)) =
      .ok p.final.layout.installed ∧
    ∀ program ∈ [p.initial.installed, p.final.layout.installed],
      LiveClosureSource.run (invoke c.view) p.final.startupDisplay fuel program =
        .ok () c.state := by
  have both := Except.ok.inj ((LiveClosureSource.replay_installed c.view fuel invoke).symm.trans c.executed)
  refine ⟨c.view.gate.whole, c.view.gate.toChecked.installed, ?_⟩
  intro program mem
  simp only [List.mem_cons, List.not_mem_nil, or_false] at mem
  rcases mem with rfl | rfl
  · exact congrArg Prod.fst both
  · exact congrArg Prod.snd both

/-- Pointwise at dispatch, without assuming a completed stock run. Even
unanswered keys agree with the whole independently derived input view. -/
theorem Checked.dispatch (c : Checked p tree fuel) {s : State World.probe}
    {method addr receiver f closed fields key}
    (shown : s.display = p.final.startupDisplay)
    (found : s.objAt functionToString = some method) (plain : method.proxy = none)
    (code : method.code = some (.host IntrinsicName.functionPrototypeToString))
    (live : s.objAt addr = some receiver) (ordinary : receiver.proxy = none)
    (closure : receiver.code = some (.closure f closed fields))
    (kind : f.kind = .normal) (site : f.sourceSite = some key) (n : Nat) (args : List Val) :
    invoke c.view (n + 1) (.obj functionToString) (.obj addr) args s =
      match (InputSliceCheck.projection p).lookup key with
      | some text => .ok (.str text) s
      | none => .unknown (.model "unverified ordinary callable source") s := by
  unfold invoke
  rw [RecursiveSource.intrinsic, LiveClosureSource.dispatch_lookup _ shown found plain code live ordinary closure kind site,
      c.view.coverage.2.1]
  cases (InputSliceCheck.projection p).lookup key <;> rfl

end EsmSplit.Approaches.Operations.SourceEvidenceReplay

end
