module

public import Operations.Graph.Trace
public import Operations.Ordered.Execution

@[expose] public section

namespace EsmSplit.Approaches.Operations.OrderedMachine

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink

variable {w : World}

/-- The graph supplies both checked starts, order and the export permutation.
Use the saved scope proof after checking the decode of the staged files.
Both machines use the final display. -/
theorem stagedEvidence {ps entry input} {state next : GraphState} {ops : List Operation}
    {existing : List String} {levels : Array (Option Level)} {refused : List LogRefusal}
    (initialized : GraphState.init ps entry input = .ok state)
    (runLog : applyKeepGoing (leveled (·.layout.strength) (·.apply · existing)) (state, #[]) ops =
      ((next, levels), refused))
    (inOrder : (next.layout.proof matches .ordered _) = true)
    {actual : Except String Program} (decoded : actual = .ok next.checked.program)
    (l : CheckedLink state.installed w next.startupDisplay)
    (r : CheckedLink next.layout.installed w next.startupDisplay)
    (ev : Evidence next.installed next.layout.installed) :
    reinstall actual next.templates = .ok next.layout.installed ∧
    l.ready = r.ready ∧ executableUnits l = executableUnits r ∧
    Evidence state.installed next.layout.installed ∧
    ∀ m ∈ state.before.modules, ∀ cells, EntryExports.resolve m.name l.linked = .ok cells →
      ∃ published, EntryExports.resolve m.name r.linked = .ok published ∧ cells.Perm published := by
  obtain ⟨installed, before, after, ready, units, exports⟩ :=
    GraphState.applyKeepGoing_checkedLayout initialized runLog inOrder w next.startupDisplay
  rw [unique before l, unique after r] at ready units exports
  have base := GraphState.applyKeepGoing_baseline runLog
  exact ⟨by rw [decoded]; exact installed, ready, units,
    Eq.mp (congrArg (fun p => Evidence p next.layout.installed) base) ev, exports⟩

/-- Specialize the certified layout to the caller's startup bound. -/
theorem staged {ps entry input} {state next : GraphState} {ops : List Operation}
    {existing : List String} {levels : Array (Option Level)} {refused : List LogRefusal}
    (initialized : GraphState.init ps entry input = .ok state)
    (runLog : applyKeepGoing (leveled (·.layout.strength) (·.apply · existing)) (state, #[]) ops =
      ((next, levels), refused))
    (inOrder : (next.layout.proof matches .ordered _) = true)
    {actual : Except String Program} (decoded : actual = .ok next.checked.program)
    (l : CheckedLink state.installed w next.startupDisplay)
    (r : CheckedLink next.layout.installed w next.startupDisplay)
    (ev : Evidence next.installed next.layout.installed) (n : Nat) :
    reinstall actual next.templates = .ok next.layout.installed ∧
    l.ready = r.ready ∧ executableUnits l = executableUnits r ∧
    Machine.runProgram w next.startupDisplay (n+8) state.installed =
      Machine.runProgram w next.startupDisplay (n+8) next.layout.installed ∧
    ∀ m ∈ state.before.modules, ∀ cells, EntryExports.resolve m.name l.linked = .ok cells →
      ∃ published, EntryExports.resolve m.name r.linked = .ok published ∧ cells.Perm published := by
  obtain ⟨installed, ready, units, ev, exports⟩ :=
    stagedEvidence initialized runLog inOrder decoded l r ev
  exact ⟨installed, ready, units, ev.run l r (n+8) (by omega), exports⟩

/-- A normal machine result, a live read at the requested export and
settlement of the promise identified before draining. A stopped machine
has no observation, even if both sides stopped alike. -/
def observed (cells : EntryExports.Bindings) (live result promise : Addr)
    (value answer : Val) : Res w Unit → Bool
  | .ok () final =>
    cells.lookup "live" == some live && cells.lookup "result" == some result &&
    (final.cellAt live).bind Binding.value == some value &&
    (final.cellAt result).bind Binding.value == some (.obj promise) &&
    (final.objAt promise).bind Obj.promise == some (.fulfilled answer)
  | _ => false

private theorem read_at {s : State w} {a : Addr} {v : Val}
    (h : (s.cellAt a).bind Binding.value = some v) : readCell a s = .ok v s := by
  cases cell : s.cellAt a with
  | none => simp [cell] at h
  | some b =>
    obtain ⟨value, flag⟩ := b
    simp [cell] at h
    subst value
    simp only [readCell, M.bind_apply, getState, cell]
    rfl

theorem observed_success {cells : EntryExports.Bindings} {live result promise : Addr}
    {value answer : Val} {out : Res w Unit}
    (ok : observed cells live result promise value answer out = true) :
    cells.lookup "live" = some live ∧ cells.lookup "result" = some result ∧
    ∃ final, out = .ok () final ∧ readCell live final = .ok value final ∧
      readCell result final = .ok (.obj promise) final ∧
      (final.objAt promise).bind Obj.promise = some (.fulfilled answer) := by
  cases out with
  | ok resultValue final =>
    cases resultValue
    simp only [observed, Bool.and_eq_true, beq_iff_eq] at ok
    obtain ⟨⟨⟨⟨named, exported⟩, read⟩, identity⟩, settled⟩ := ok
    exact ⟨named, exported, final, rfl, read_at read, read_at identity, settled⟩
  | _ => simp [observed] at ok

end EsmSplit.Approaches.Operations.OrderedMachine

end
