module

public import Operations.MachineFreshSource
public import Operations.ReturnArgument

@[expose] public section

namespace EsmSplit.Approaches.Operations.FreshSource

open CoreJS ModuleFiles LiveClosureSource

variable {p : CallableReceiver.Plan} {tree : Readback} {c : SourceReplayWorld.Certified p tree}
    {program : Program} {runPrefix : Prefix}

abbrev invoke (c : SourceReplayWorld.Certified p tree) : Nat → Call World.probe :=
  ReturnArgument.call (some c.view)

/-- The comparison runner uses its own prefix and recursive call budget. -/
def entry? (cert : SourceReplayWorld.Certified p tree) (program : Program)
    (installed : program = p.initial.installed ∨ program = cert.candidate) (k unit : Nat) :
    Option (Entry cert program (units (invoke cert) (k + 7))) :=
  entryWith? cert program installed (units (invoke cert) (k + 7)) unit

theorem Entry.conversion (e : Entry c program runPrefix) (k : Nat) :
    rhs (invoke c) (k + 6) e.caller (expression e.name e.f) e.start =
      applyBinary (RecursiveSource.call (some c.view) (k + 1)) .add (.obj e.addr) (.str "") e.state := by
  obtain ⟨o, found, plain, code⟩ := e.code
  have args : evalArgs (k + 5) e.caller [.func e.f] e.start = .ok [.obj e.addr] e.allocated := by
    rw [evalArgs]
    change (makeFunc e.caller e.f >>= fun v => do
      let vs ← pure [v]
      return vs ++ (← evalArgs (k + 4) e.caller [])) e.start = _
    rw [M.bind_apply, Entry.start, e.argument]
    simp only [evalArgs, pure]
    rfl
  have get : evalExpr (k + 5) e.caller (.var e.name) e.start = .ok (.obj e.fn) e.start := by
    rw [evalExpr]
    exact e.callee
  simp only [rhs, expression, callSite, directExprCall, M.bind_apply, get, args]
  exact ReturnArgument.wrapper c.view found plain code e.entered e.bound k

theorem Ordinary.result {e : Entry c program runPrefix} {text} {k : Nat}
    (h : Ordinary e (RecursiveSource.call (some c.view) (k + 1)) text) :
    rhs (invoke c) (k + 6) e.caller (expression e.name e.f) e.start = .ok (.str text) e.state :=
  (e.conversion k).trans (h.converted k (RecursiveSource.intrinsic c.view k e.addr []))

/-- Machine-backed conversion agrees with the returned expression at the
actual entry state, including the resulting store. -/
theorem Independent.result {e : Entry c program runPrefix} {text} (h : Independent e text) (k : Nat) :
    e.machineConversion k =
      rhs (invoke c) (k + 6) e.caller (expression e.name e.f) e.start := by
  rw [e.conversion k]
  exact ImplicitSource.conversion_eq c.view k h.standard

end EsmSplit.Approaches.Operations.FreshSource

end
