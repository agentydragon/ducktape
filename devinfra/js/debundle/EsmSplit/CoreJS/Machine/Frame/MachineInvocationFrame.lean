module

import EsmSplit.CoreJS.Machine.Frame.MachineContinuationFrame
public import EsmSplit.CoreJS.Machine.Frame.MachineConversationFrame
public import EsmSplit.CoreJS.Machine.Frame.MachineActivationFrame
public import EsmSplit.CoreJS.Machine.Frame.MachineRunFrame
import EsmSplit.CoreJS.Machine.Frame.MachineFrameRules

@[expose] public section

namespace CoreJS.Machine

variable {W : World} {G : Nat → Prop} {r : Nat} {R : Addr → Prop}
  {cells : List (Option Addr)} {A : HeapNode → Prop}

/-- Values consumed by either a local body or a constructor. Both use
flow; constructors also use argument lists and async calls use pauses. -/
def InvocationResultSafe (A : HeapNode → Prop) (out : Ret) : Prop :=
  ConstructorResultSafe A out ∧ ActivationInputSafe A out

/-- Entry points into run needed by the other three members of the
machine recursion. A resumed activation may have a nonempty stack. -/
structure InvocationRuns (W : World) (G : Nat → Prop) (r : Nat) (R : Addr → Prop)
    (cells : List (Option Addr)) (A : HeapNode → Prop) (n : Nat) : Prop where
  fields : ∀ env a fs, Env.Safe A env → A (.obj a) →
    ReachFrame G r R cells A (fun _ => True) (run (W := W) n (.fields env a fs, []))
  body : ∀ env ss, Env.Safe A env →
    ReachFrame G r R cells A (InvocationResultSafe A) (run (W := W) n (.stmts env ss, []))
  arguments : ∀ env es, Env.Safe A env →
    ReachFrame G r R cells A (ConstructorResultSafe A) (run (W := W) n (.args env es, []))
  fulfill : ∀ stack v, SavedRoots A stack → SafeVal A v →
    ReachFrame G r R cells A (ActivationInputSafe A) (run (W := W) n (.ret (.val v), stack))
  reject : ∀ stack v, SavedRoots A stack → SafeVal A v →
    ReachFrame G r R cells A (ActivationInputSafe A) (run (W := W) n (.raise v, stack))

structure InvocationsFramed (W : World) (G : Nat → Prop) (r : Nat) (R : Addr → Prop)
    (A : HeapNode → Prop) (n : Nat) : Prop extends ReentryFramed W G r R A n where
  calls : ∀ inner, (∀ a, some a ∈ inner → A (.cell a)) →
    CallFramed G r R inner A (call (W := W) n)

theorem invocations_zero : InvocationsFramed W G r R A 0 := by
  refine ⟨reentry_zero, ?_⟩
  intro inner roots callee this args hc ht ha
  exact reachFrame_fuel

/-- Calls, construction and world requests each run at the smaller fuel
when reached through another invocation. Only run frames are external. -/
theorem invocations_succ (n : Nat) (prev : InvocationsFramed W G r R A n)
    (away : Away r R A) (objects : ∀ a : Addr, Runs G r a.region → A (.obj a))
    (cell : ∀ a : Addr, Runs G r a.region → A (.cell a))
    (intrinsic : ∀ i, A (.obj ⟨0, i⟩))
    (execute : ∀ inner, (∀ a, some a ∈ inner → A (.cell a)) →
      InvocationRuns W G r R inner A n) :
    InvocationsFramed W G r R A (n + 1) := by
  have instanceRoot (k : FuncKind) : A (.obj k.instanceProto) := by
    cases k <;> exact intrinsic _
  have functionRoot (f : Func) : A (.obj f.intrinsicProto) := by
    unfold Func.intrinsicProto
    cases f.kind <;> exact intrinsic _
  have errors (inner) : NativeErrorsFramed W G r R inner A := nativeErrorsFramed objects intrinsic
  constructor
  · refine reentry_succ n prev.toReentryFramed away (intrinsic _) (intrinsic _) ?_
      (intrinsic _) intrinsic (intrinsic _) objects cell instanceRoot functionRoot errors prev.calls
      (fun inner roots => (execute inner roots).fields) ?_
      (fun inner roots => (execute inner roots).arguments)
    · intro k; cases k <;> exact intrinsic _
    · intro inner roots env ss he
      exact weakenFrame ((execute inner roots).body env ss he) fun _ ok => ok.1
  · intro inner roots
    have smaller := prev.calls inner roots
    have exec := execute inner roots
    apply call_frame n _ (errors inner) (intrinsic _) (intrinsic _) intrinsic prev.conversation
    refine ⟨away, objects, cell, instanceRoot, functionRoot, intrinsic _, intrinsic _, intrinsic _,
      smaller, ?_, ?_, exec.fulfill, exec.reject⟩
    · exact AsyncPrefix.resolveObject_reachFrame away (errors inner) smaller
        (reachFrame_prim away (call n) smaller objects (intrinsic _) (intrinsic _) (intrinsic _) intrinsic)
    · intro env ss he
      exact weakenFrame (exec.body env ss he) fun _ ok => ok.2

/-- A run proof may itself use the call, constructor and conversation
frames at its own bound. The successor invocation consumes one more step. -/
theorem invocations_of_runs (fuel : Nat) (away : Away r R A)
    (objects : ∀ a : Addr, Runs G r a.region → A (.obj a))
    (cell : ∀ a : Addr, Runs G r a.region → A (.cell a))
    (intrinsic : ∀ i, A (.obj ⟨0, i⟩))
    (execute : ∀ k < fuel, InvocationsFramed W G r R A k →
      ∀ inner, (∀ a, some a ∈ inner → A (.cell a)) → InvocationRuns W G r R inner A k) :
    InvocationsFramed W G r R A fuel := by
  induction fuel with
  | zero => exact invocations_zero
  | succ n ih =>
    have prev := ih (fun k hk => execute k (by omega))
    exact invocations_succ n prev away objects cell intrinsic (execute n (by omega) prev)

/-- The generic result invariant includes every projection used by
invocations. No assurance of the expected result kind is needed here. -/
theorem ResultSafe.invocation {out : Ret} (safe : ResultSafe A out) :
    InvocationResultSafe A out := by
  cases out <;> constructor <;> first | exact safe | trivial

theorem invocationRuns_of_run {n : Nat}
    (execute : ∀ c, ConfigSafe A c →
      ReachFrame G r R cells A (ResultSafe A) (run (W := W) n c)) :
    InvocationRuns W G r R cells A n := by
  constructor
  · intro env a fs he ha
    exact weakenFrame (execute (.fields env a fs, []) ⟨⟨he, ha⟩, savedRoots_nil⟩) fun _ _ => trivial
  · intro env ss he
    exact weakenFrame (execute (.stmts env ss, []) ⟨he, savedRoots_nil⟩) fun _ ok => ok.invocation
  · intro env es he
    exact weakenFrame (execute (.args env es, []) ⟨he, savedRoots_nil⟩) fun _ ok => ok.invocation.1
  · intro stack v roots hv
    exact weakenFrame (execute (.ret (.val v), stack) ⟨hv, roots⟩) fun _ ok => ok.invocation.2
  · intro stack v roots hv
    exact weakenFrame (execute (.raise v, stack) ⟨hv, roots⟩) fun _ ok => ok.invocation.2

/-- All four mutually recursive entry points at the same fuel bound. -/
structure MachineFramed (W : World) (G : Nat → Prop) (r : Nat) (R : Addr → Prop)
    (A : HeapNode → Prop) (n : Nat) : Prop extends InvocationsFramed W G r R A n where
  execute : ∀ inner, (∀ a, some a ∈ inner → A (.cell a)) → ∀ c, ConfigSafe A c →
    ReachFrame G r R inner A (ResultSafe A) (run (W := W) n c)

/-- Reduce the mutual induction to a single nonterminal step. A step at
k may use all four frames at k, including when it reenters with different
captures. The resulting frame for run is at k + 1. -/
theorem machineFrames_of_steps (fuel : Nat) (away : Away r R A)
    (objects : ∀ a : Addr, Runs G r a.region → A (.obj a))
    (cell : ∀ a : Addr, Runs G r a.region → A (.cell a))
    (intrinsic : ∀ i, A (.obj ⟨0, i⟩))
    (steps : ∀ k < fuel, MachineFramed W G r R A k →
      ∀ inner, (∀ a, some a ∈ inner → A (.cell a)) →
        ∀ c : Config, ConfigSafe A c → c.stop? (W := W) = none →
          ReachFrame G r R inner A (ConfigSafe A) (step (hooks W k) c)) :
    MachineFramed W G r R A fuel := by
  induction fuel with
  | zero =>
    refine ⟨invocations_zero, ?_⟩
    intro inner roots c safe
    exact reachFrame_fuel
  | succ n ih =>
    have prev := ih (fun k hk => steps k (by omega))
    refine ⟨invocations_succ n prev.toInvocationsFramed away objects cell intrinsic
      (fun inner roots => invocationRuns_of_run (prev.execute inner roots)), ?_⟩
    intro inner roots c safe
    rw [run]
    cases stopped : c.stop? (W := W) with
    | some m => exact stop_frame away (nativeErrorsFramed objects intrinsic) safe stopped
    | none =>
      apply (steps n (by omega) prev inner roots c safe stopped).bind
      exact prev.execute inner roots

end CoreJS.Machine

end
