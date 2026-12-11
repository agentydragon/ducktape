module

public import Operations.PhysicalContext
public import EsmSplit.CoreJS.Microtask
public import EsmSplit.CoreJS.LoopProgress

public section

namespace EsmSplit.Approaches.Operations.PhysicalContext

open CoreJS CoreJS.HoistedFunctionLink CoreJS.LinkedBehavior

/-- JS returns or throws, handing object identities to its client through the
ordinary host handle table. Effects before a throw remain in the returned state. -/
def invoke {w : World} (fuel : Nat) (f receiver : WVal) (args : List WVal) : M w (Except WVal WVal) := do
  let result ← attempt (do callFn fuel (← fromW f) (← fromW receiver) (← args.mapM fromW))
  match result with
  | .ok value => return .ok (← toW value)
  | .error reason => return .error (← toW reason)

inductive Event where
  | call (fn receiver : WVal) (args : List WVal) (outcome : Except WVal WVal)
  | microtask (delivery : Microtask.Delivery)

/-- Each event must actually finish in the stated successor state. A host can
use every earlier reply and its private state when deciding its next action. -/
def Delivered {w : World} (take : Microtask.Take w) (s : State w) (e : Event) (t : State w) : Prop :=
  match e with
  | .call f receiver args outcome => ∃ fuel, invoke fuel f receiver args s = .ok outcome t
  | .microtask e => Microtask.Step take s e t

inductive History {w : World} (take : Microtask.Take w) : State w → List (Event × State w) → Prop where
  | nil s : History take s []
  | next {s e t rest} : Delivered take s e t → History take t rest → History take s ((e, t) :: rest)

/-- Every prefix here is part of this one infinite execution. -/
def Forever {w : World} (take : Microtask.Take w) (s : State w) (events : Nat → Event)
    (states : Nat → State w) : Prop :=
  states 0 = s ∧ ∀ i, Delivered take (states i) (events i) (states (i + 1))

def Terminal {w : World} (program : CoreJS.Program) (d : Display) (outcome : Except Val Unit)
    (final : State w) : Prop :=
  ∃ fuel, runProgram w d fuel program = match outcome with
    | .ok () => .ok () final
    | .error e => .throw e final

structure Execution (source candidate : CoreJS.Program) : Prop where
  terminal : ∀ {w : World} (d : Display) outcome (s : State w),
    Terminal source d outcome s ↔ Terminal candidate d outcome s
  finite : ∀ {w : World} (d : Display) (take : Microtask.Take w) trace,
    (∃ s, Terminal source d (.ok ()) s ∧ History take s trace) ↔
    (∃ s, Terminal candidate d (.ok ()) s ∧ History take s trace)
  infinite : ∀ {w : World} (d : Display) (take : Microtask.Take w) events states,
    (∃ s, Terminal source d (.ok ()) s ∧ Forever take s events states) ↔
    (∃ s, Terminal candidate d (.ok ()) s ∧ Forever take s events states)
  looping : ∀ {w : World} {d : Display} (a : CheckedLink source w d) (b : CheckedLink candidate w d) states,
    LoopProgress.OnSchedule (executableSchedule a.linked) a.ready states ↔
    LoopProgress.OnSchedule (executableSchedule b.linked) b.ready states

theorem Execution.ofOrdered {source candidate : CoreJS.Program} (links : OrderedLinks source candidate) :
    Execution source candidate := by
  have runs (w : World) (d : Display) (fuel : Nat) :
      runProgram w d fuel source = runProgram w d fuel candidate := by
    simpa only [DirectCallSchedule.run_callFn, runProgram] using links.directCalls w d callFn fuel
  have terminal {w : World} (d : Display) (outcome : Except Val Unit) (s : State w) :
      Terminal source d outcome s ↔ Terminal candidate d outcome s := by
    unfold Terminal
    exact exists_congr fun fuel => by rw [runs]
  exact {
    terminal := terminal
    finite := fun d _ _ => exists_congr fun s => and_congr_left fun _ => terminal d (.ok ()) s
    infinite := fun d _ _ _ => exists_congr fun s => and_congr_left fun _ => terminal d (.ok ()) s
    looping := LoopProgress.linked links }

/-- The source programs here are the installed results of the physical checker
on the supplied bytes and the reparsed staged bytes. -/
theorem Published.execution {original emitted decode install decodeNames sourceRaw candidateRaw order input placement}
    (cert : Published original emitted decode install decodeNames sourceRaw candidateRaw order input placement) :
    ∃ source candidate, install sourceRaw = .ok source ∧ install candidateRaw = .ok candidate ∧
      Execution source candidate := by
  obtain ⟨_, _, source, candidate, _, _, _, _, _, _, hs, ht, _, _, _, same⟩ := cert.realized
  exact ⟨source, candidate, hs, ht, Execution.ofOrdered same.ordered⟩

end EsmSplit.Approaches.Operations.PhysicalContext

end
