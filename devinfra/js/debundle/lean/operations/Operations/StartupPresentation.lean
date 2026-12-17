module

public import Operations.PresentedCall
public import Operations.SourceEvidenceReplay

public section

namespace EsmSplit.Approaches.Operations.StartupPresentation

open CoreJS ModuleFiles CallableReceiver

variable {W : World} {p : Plan} {tree : Readback} {key : SourcePresentation.Key}

open LiveClosureSource

/-- Recursive evaluation is confined to the startup comparison. At an
intrinsic call the machine and recursive adapters have identical outcomes. -/
def dispatch (v : Option (Evidence p tree key)) : Nat → Call W :=
  dispatchWith (RecursiveSource.call (p := p) (tree := tree) none) v

theorem dispatch_machine (v : Evidence p tree key) (n : Nat) :
    dispatch (W := W) (some v) (n + 1) (.obj functionToString) =
      dispatchWith Machine.call (some v) (n + 1) (.obj functionToString) :=
  dispatch_intrinsic v _ n

/-- Intercept the returned call one helper below a const initializer.
Use the same closure entry and fuel accounting as recursive source replay. -/
def invoke (v : Option (Evidence p tree key)) : Nat → Call W
  | 0 => callFn 0
  | n + 1 => RecursiveSource.helper callSite n (dispatch v (n - 3))

/-- Physical files can veto the input presentation. Two valid readbacks
of the same plan and site induce exactly the same call semantics. -/
theorem invoke_unique {other : Readback} (v : Evidence p tree key) (u : Evidence p other key) :
    invoke (W := W) (some v) = invoke (some u) := by
  have same : dispatch (W := W) (some v) = dispatch (some u) := by
    unfold dispatch
    rw [show RecursiveSource.call (W := W) (p := p) (tree := tree) none = callFn from
          funext RecursiveSource.call_stock,
        show RecursiveSource.call (W := W) (p := p) (tree := other) none = callFn from
          funext RecursiveSource.call_stock]
    exact dispatch_unique v u callFn
  funext n
  cases n <;> simp only [invoke, same]

theorem run_stock (W : World) (d : Display) (n : Nat) (program : Program) :
    run (invoke (p := p) (tree := tree) (key := key) none) d n program =
      runProgram W d n program := by
  have disabled (m : Nat) :
      dispatch (W := W) (p := p) (tree := tree) (key := key) none m = callFn m := by
    funext callee this args s
    simp only [dispatch, dispatchWith, RecursiveSource.call_stock]
  have same : invoke (W := W) (p := p) (tree := tree) (key := key) none = callFn := by
    funext m
    cases m with
    | zero => rfl
    | succ n =>
      rw [invoke, disabled]
      exact RecursiveSource.helper_stock n
  rw [same]
  exact LiveClosureSource.run_stock _ d n program

structure Checked (p : Plan) (tree : Readback) (key : SourcePresentation.Key) (fuel : Nat) where
  evidence : Evidence p tree key
  state : State World.probe
  original : run (invoke (some evidence)) p.final.startupDisplay fuel p.initial.installed = .ok () state
  staged : run (invoke (some evidence)) p.final.startupDisplay fuel p.final.layout.installed = .ok () state

def check (p : Plan) (tree : Readback) (key : SourcePresentation.Key) (fuel : Nat) :
    Except String (Checked p tree key fuel) := do
  let v ← prepare p tree key
  let ⟨program, _, same⟩ ← v.realized.output
  let execute := run (invoke (W := World.probe) (some v)) p.final.startupDisplay fuel
  let ⟨state, left, right⟩ ← SourceEvidenceReplay.agree (execute p.initial.installed) (execute program)
  return ⟨v, state, left, by rw [← same]; exact right⟩

/-- Finite probe equality, conditional on this physical readback. It is
neither arbitrary-world preservation nor a claim that every run reads. -/
theorem Checked.normal {fuel} (c : Checked p tree key fuel) :
    reinstall (GraphRealization.decode p.input p.final tree) p.final.templates =
      .ok p.final.layout.installed ∧
    SourcePresentation.expected? p .final key = some c.evidence.text ∧
    ∀ program ∈ [p.initial.installed, p.final.layout.installed],
      run (invoke (some c.evidence)) p.final.startupDisplay fuel program = .ok () c.state := by
  refine ⟨c.evidence.realized.installed, c.evidence.derived, ?_⟩
  intro program mem
  simp only [List.mem_cons, List.not_mem_nil, or_false] at mem
  rcases mem with rfl | rfl
  · exact c.original
  · exact c.staged

end EsmSplit.Approaches.Operations.StartupPresentation

end
