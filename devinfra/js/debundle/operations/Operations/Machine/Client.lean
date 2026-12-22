module

public import Operations.Graph.Trace

@[expose] public section

namespace EsmSplit.Approaches.Operations.MachineClient

open CoreJS CoreJS.LinkedBehavior

variable {w : World} {p : Program} {d : Display} {α : Type}

/-- Use the resolved address on every read, including after a call has mutated it. -/
def read (lookup : Name → Option Addr) (name : Name) : M w Val :=
  match lookup name with
  | some addr => readCell addr
  | none => unknown s!"missing export {name}"

def invoke (lookup : Name → Option Addr) (name : Name) (budget : Nat) (receiver : Val)
    (args : List Val) : M w Val := do
  Machine.call budget (← read lookup name) receiver args

/-- Use the existing state monad for the whole client. The startup result is
the drained machine result; an incomplete startup never enters the client. -/
def run (link : CheckedLink p w d) (owner : Name) (startupFuel : Nat)
    (use : (Name → Option Addr) → M w α) : Res w α :=
  (Machine.runProgram w d startupFuel p).bindM fun _ =>
    match EntryExports.resolve owner link.linked with
    | .ok rows => use (fun name => rows.lookup name)
    | .error reason => unknown reason

/-- Strict readback, normal startup at this world/display/bound, and an
unambiguous original namespace suffice for any finite client computation.
Equality includes the continuation state, even on a throw or model stop. -/
theorem installed {state : GraphState} {actual output fuel}
    (files : state.CertifiedOutput actual output)
    (startup : StartupAt state.promises state.installed output state.startupDisplay w fuel)
    (source : CheckedLink state.installed w state.startupDisplay)
    (target : CheckedLink output w state.startupDisplay)
    {owner : CoreJS.Module} (member : owner ∈ state.before.modules)
    {rows} (resolved : EntryExports.resolve owner.name source.linked = .ok rows)
    (unique : (rows.map Prod.fst).Nodup) (use : (Name → Option Addr) → M w α) :
    run source owner.name fuel use = run target owner.name fuel use := by
  obtain rfl := files.target
  obtain ⟨final, left, right⟩ := startup.normal
  obtain ⟨published, found, perm⟩ :=
    state.preservesPublicExports source target owner member rows resolved
  simp only [run, left, right, Res.bindM, resolved, found]
  rw [funext (EntryExports.lookup_eq_of_perm perm unique)]

/-- Recognize only a user exception. The existing attempt catches the raw
throw with its successor state. Engine diagnostics are not user exceptions. -/
def catchUser (action : M w Val) (handler : Val → M w Val) : M w Val := do
  match ← attempt action with
  | .ok v => return v
  | .error e => if e.engineError then throwVal e else handler e

theorem caught {action : M w Val} {s t : State w} {e : Val}
    (raised : action s = .throw e t) (user : e.engineError = false) (handler : Val → M w Val) :
    catchUser action handler s = handler e t := by
  simp only [catchUser, M.bind_apply, attempt, raised, user, Bool.false_eq_true, ↓reduceIte]

end EsmSplit.Approaches.Operations.MachineClient
end
