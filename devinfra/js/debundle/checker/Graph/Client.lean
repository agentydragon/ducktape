module

public import Checker.Graph.Trace

@[expose] public section

/-! A finite client of the public entry after successful startup. Operands
cannot name internal modules or supply arbitrary heap addresses. -/

namespace Debundle.Checker

open CoreJS CoreJS.LinkedBehavior

namespace EntryClient

inductive Operand where
  | num (n : Float)
  | live (name : Name)
  /-- Zero-based index of an earlier action. -/
  | saved (index : Nat)

inductive Action where
  | read (value : Operand)
  | call (callee : Operand) (args : List Operand)
  | tryCall (callee : Operand) (args : List Operand)
  | queueRead (name : Name)
  | checkpoint (budget : Nat)

inductive Observation where
  | value (v : Val)
  | caught (v : Val)
  /-- The slot starts as undefined; the callback writes it when dispatched. -/
  | queued (slot : Addr)
  | drained

variable {w : World}

def address (entry : Name → Option Addr) (name : Name) : M w Addr :=
  match entry name with
  | some a => pure a
  | none => unknown s!"client: missing public export {name}"

def load (entry : Name → Option Addr) (log : Array Observation) : Operand → M w Val
  | .num n => pure (.num n)
  | .live name => do readCell (← address entry name)
  | .saved i =>
    match log[i]? with
    | some (.value v) | some (.caught v) => pure v
    | some (.queued slot) => readCell slot
    | _ => unknown "client: no saved result"

/-- Capture the binding now, but read it in a real FIFO microtask. -/
def queueRead (source : Addr) : M w Observation := do
  let slot ← newCell ⟨some .undef, true⟩
  let env : Env := { vars := [("source", source), ("result", slot)], this := .undef }
  let callback ← makeFunc env (.mk (.fixed "") .arrow false []
    [.expr (.assign (.var "result") (.var "source"))])
  enqueueJob (.microtask callback)
  return .queued slot

def run (entry : Name → Option Addr) (fuel : Nat) (actions : List Action) : M w (Array Observation) := do
  let mut log := #[]
  for action in actions do
    let get := load (w := w) entry log
    let invoke (callee : Operand) (args : List Operand) : M w Val := do
      Machine.call fuel (← get callee) .undef (← args.mapM get)
    let result ← match action with
      | .read value => do pure (.value (← get value))
      | .call callee args => do pure (.value (← invoke callee args))
      | .tryCall callee args => do
        match ← attempt (invoke callee args) with
        | .ok v => pure (.value v)
        | .error v => pure (.caught v)
      | .queueRead name => do queueRead (← address entry name)
      | .checkpoint budget => do
        Machine.drainJobs fuel budget
        pure .drained
    log := log.push result
  return log

/-- The same exact startup state, followed by the client's complete machine
result (including state on normal return or throw). Startup fuel may differ. -/
def Observes (w : World) (d : Display) (program : Program) (s : State w)
    (fuel : Nat) (actions : List Action) (result : Res w (Array Observation)) : Prop :=
  Machine.Suspending.Ends w d program (.ok () s) ∧
    run (entryCell w program) fuel actions s = result

end EntryClient

theorem GraphState.Published.client {state : GraphState} {placementOnly actual output}
    (published : state.Published placementOnly actual)
    (installed : reinstall actual state.templates = .ok output)
    {w : World} (hw : HostPromise.Worlds state.promises w)
    (d : Display) (s : State w) (fuel : Nat) (actions : List EntryClient.Action)
    (result : Res w (Array EntryClient.Observation)) :
    EntryClient.Observes w d state.installed s fuel actions result ↔
      EntryClient.Observes w d output s fuel actions result := by
  have same := published.same output installed
  unfold EntryClient.Observes
  rw [same.runs hw d (.ok () s), same.exported.entryCell_eq w]

/-- Certified publication supplies a common starting state for every client,
at the display and in the admitted world of the checked startup witness. -/
theorem GraphState.Published.clientsAfterStartup {state : GraphState} {actual output}
    (published : state.Published false actual)
    (installed : reinstall actual state.templates = .ok output) :
    ∃ (w : World) (s : State w), HostPromise.Worlds state.promises w ∧
      Machine.Suspending.Ends w state.startupDisplay state.installed (.ok () s) ∧
      Machine.Suspending.Ends w state.startupDisplay output (.ok () s) ∧
      ∀ fuel actions, EntryClient.run (entryCell w state.installed) fuel actions s =
        EntryClient.run (entryCell w output) fuel actions s := by
  obtain ⟨w, bound, startup⟩ := published.startup rfl output installed
  obtain ⟨s, before, after⟩ := startup.normal
  refine ⟨w, s, startup.admitted, ⟨bound, before, nofun⟩, after, ?_⟩
  rw [(published.same output installed).exported.entryCell_eq w]
  exact fun _ _ => rfl

end Debundle.Checker

end
