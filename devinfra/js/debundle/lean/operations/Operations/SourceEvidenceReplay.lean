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
does not extend Preserves: arbitrary nested expressions and the
schedule proof for arbitrary worlds remain separate obligations. -/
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

/-- A private row can be replaced before or after this call. Check the stored
graph as well as all three call inputs; a visible capture can expose a hidden
binding even when the callee address itself is outside the row. -/
def isolated {W : World} (s : State W) (r : Nat) (callee this : Val) (args : List Val) : Bool :=
  let allowed := fun node : HeapNode => node.addr.region != r
  r != 0 && s.region != r && accessOk s [] allowed &&
    callee.nodes.all allowed && this.nodes.all allowed && args.all fun v => v.nodes.all allowed

theorem isolated_frame {W : World} {s : State W} {r callee this args}
    (view : LiveClosureSource.View p tree) (n : Nat) (ok : isolated s r callee this args) :
    FramesAt r (fun _ => False) (RecursiveSource.call (some view) n callee this args) s := by
  simp only [isolated, Bool.and_eq_true, bne_iff_ne, List.all_eq_true] at ok
  obtain ⟨⟨⟨⟨⟨root, region⟩, graph⟩, hc⟩, ht⟩, ha⟩ := ok
  have access := accessOk_sound graph
  simp only [bne_iff_ne] at access
  have away : Away r (fun _ => False) (fun node => node.addr.region ≠ r) :=
    ⟨fun _ h => h, fun _ _ h => h⟩
  have frame := RecursiveSource.call_frame (W := W) (cells := []) (G := fun _ => True)
    away (fun _ h => ⟨h.1, h.1⟩) (fun _ => Ne.symm root) (some view) n callee this args hc ht ha
  exact frame.framesAt s access ⟨region, trivial⟩

/-- Advance an already evaluated write across a successful recursive call.
All checks are on the incoming graph and call inputs. An abrupt call does
not license a speculative write. -/
def canAdvance {W : World} (s : State W) (a : Addr) (callee this : Val) (args : List Val) : Bool :=
  writableAt s a && isolated s a.region callee this args

private theorem write_ready {W : World} {s : State W} {a : Addr} (ready : Writable s a) (v : Val) :
    writeCell a v s = .ok () (s.assign a v) := by
  obtain ⟨old, found⟩ := ready
  simp only [writeCell, M.bind_apply, getState, found]
  rfl

theorem advance_write {W : World} (view : LiveClosureSource.View p tree) (n : Nat)
    (a : Addr) (v callee this : Val) (args : List Val) :
    CommuteOn (fun s : State W => canAdvance s a callee this args)
      (RecursiveSource.call (some view) n callee this args) (writeCell a v) := by
  intro s ok t final result unit ran wrote
  simp only [canAdvance, Bool.and_eq_true] at ok
  obtain ⟨ready, outside⟩ := ok
  have frame := isolated_frame view n outside
  have keep := frame.preserves
  rw [ran] at keep
  change Preserves a.region (fun _ => False) s t at keep
  have before := writable_of_writableAt ready
  have after : Writable t a := by
    simpa only [Writable, State.cellAt, ← keep.cells] using before
  rw [write_ready after] at wrote
  cases wrote
  refine ⟨s.assign a v, write_ready before v, ?_⟩
  have replace := frame.replace (s.heap[a.region]?.getD #[])
    ((s.cells[a.region]?.getD #[]).modify a.index fun b => { b with value := some v })
  rw [ran] at replace
  have put (u : State W) (h : Preserves a.region (fun _ => False) s u) :
      u.put a.region (s.heap[a.region]?.getD #[])
        ((s.cells[a.region]?.getD #[]).modify a.index fun b => { b with value := some v }) =
        u.assign a v := by
    simp only [State.put, State.assign, ← h.heap, ← h.cells, set!_same rfl]
    rw [modify_eq_set! _ _ _ #[]]
  simpa only [Res.put, put s (Preserves.refl _ _ _), put t keep] using replace

/-- Run once and certify the complete reply under any replacement of the private row. -/
def Checked.privateCall? (c : Checked p tree fuel) (s : State World.probe)
    (r : Nat) (callee this : Val) (args : List Val) :
    Option { result : Res World.probe Val //
      invoke c.view fuel callee this args s = result ∧
      result.Preserves r (fun _ => False) s ∧
      ∀ H C, invoke c.view fuel callee this args (s.put r H C) = result.put r H C } :=
  if ok : isolated s r callee this args then
    let frame := isolated_frame c.view fuel ok
    some ⟨invoke c.view fuel callee this args s, rfl, frame.preserves, frame.replace⟩
  else none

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
