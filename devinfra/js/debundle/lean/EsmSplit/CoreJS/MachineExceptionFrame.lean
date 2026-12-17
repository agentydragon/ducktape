module

public import EsmSplit.CoreJS.MachineStopFrame
public import EsmSplit.CoreJS.StatementFrame

@[expose] public section

namespace CoreJS.Machine

variable {W : World} {G : Nat → Prop} {r : Nat} {R : Addr → Prop}
  {cells : List (Option Addr)} {A : HeapNode → Prop}

/-- A finalizer saves either the body's flow or its thrown value. -/
def CompletionSafe (A : HeapNode → Prop) : Except Val Flow → Prop
  | .ok flow => FlowSafe A flow
  | .error v => SafeVal A v

def completionControl : Except Val Flow → Control
  | .ok flow => .ret (.flow flow)
  | .error v => .raise v

/-- The body remains reachable while the finalizer executes or suspends. -/
theorem afterFinally_roots (body : Except Val Flow) (stack : List Frame) :
    SavedRoots A (.afterFinally body :: stack) ↔ CompletionSafe A body ∧ SavedRoots A stack := by
  have head : (∀ node ∈ CoreJS.Frame.nodes (.afterFinally body), A node) ↔ CompletionSafe A body := by
    cases body with
    | error v => exact Iff.rfl
    | ok flow =>
      cases flow <;> simp [CoreJS.Frame.nodes, Flow.nodes, FlowSafe, CompletionSafe, SafeVal]
  rw [← head]
  simp only [SavedRoots, List.flatMap_cons, List.mem_append]
  exact ⟨fun h => ⟨fun n hn => h n (.inl hn), fun n hn => h n (.inr hn)⟩,
    fun h n hn => hn.elim (h.1 n) (h.2 n)⟩

/-- Only a normal finalizer reinstates the body completion. -/
def finishFinally (body : Except Val Flow) : Except Val Flow → Except Val Flow
  | .ok .normal => body
  | other => other

theorem stepAfterFinally_frame (h : Hooks W) (stack : List Frame)
    (body result : Except Val Flow) (roots : SavedRoots A (.afterFinally body :: stack))
    (safe : CompletionSafe A result) :
    ReachFrame G r R cells A (fun c => c = (completionControl (finishFinally body result), stack) ∧
      CompletionSafe A (finishFinally body result) ∧ SavedRoots A stack)
      (step h (completionControl result, .afterFinally body :: stack)) := by
  obtain ⟨saved, tail⟩ := (afterFinally_roots body stack).mp roots
  cases result with
  | error v => exact reachFrame_pure r R cells A (Control.raise v, stack) ⟨rfl, safe, tail⟩
  | ok flow =>
    cases flow
    case normal =>
      cases body with
      | ok f => exact reachFrame_pure r R cells A (Control.ret (.flow f), stack) ⟨rfl, saved, tail⟩
      | error v => exact reachFrame_pure r R cells A (Control.raise v, stack) ⟨rfl, saved, tail⟩
    all_goals
      exact reachFrame_pure r R cells A _ ⟨rfl, safe, tail⟩

/-- Normal flow and unwinding enter the same finalizer with different
saved completions. Retain every frame below the handler. -/
theorem stepFinally_frame (h : Hooks W) (env : Env) (finalizer : Stmt)
    (body : Except Val Flow) (safe : CompletionSafe A body) (stack : List Frame)
    (roots : SavedRoots A (.finally env finalizer :: stack)) :
    ReachFrame G r R cells A (fun c => c = (.stmt env finalizer, .afterFinally body :: stack) ∧
      Env.Safe A env ∧ SavedRoots A (.afterFinally body :: stack))
      (step h (completionControl body, .finally env finalizer :: stack)) := by
  have he : Env.Safe A env := fun n hn => roots n (List.mem_append_left _ hn)
  have tail : SavedRoots A stack := fun n hn => roots n (List.mem_append_right _ hn)
  have keep := (afterFinally_roots _ _).mpr ⟨safe, tail⟩
  cases body <;>
    exact reachFrame_pure r R cells A _ ⟨rfl, he, keep⟩

/-- The optional catch parameter is the only new binding. Its initializer
is the exact thrown value, which can itself be an object. -/
theorem unwindCatch_frame (away : Away r R A) (outside : ∀ a, Runs G r a.region → A (.cell a))
    (h : Hooks W) (env : Env) (param : Option Name) (handler : Stmt) (he : Env.Safe A env)
    (v : Val) (safe : SafeVal A v) :
    ReachFrame G r R cells A (fun next => ∃ localEnv, Env.Safe A localEnv ∧
      next = (.stmt localEnv handler, [])) (unwind h v (.catch env param handler)) := by
  cases param with
  | none => exact reachFrame_pure r R cells A _ ⟨env, he, rfl⟩
  | some x =>
    have bound : ∀ p ∈ [(x, ({ value := some v, mutable := true } : Binding))], ∀ n ∈ p.2.nodes, A n := by
      intro p hp
      obtain rfl := List.mem_singleton.mp hp
      simpa [Binding.nodes, SafeVal] using safe
    apply (reachFrame_declare away outside env _ he bound).bind
    intro localEnv ok
    exact reachFrame_pure r R cells A _ ⟨localEnv, ok, rfl⟩

theorem stepCatch_frame (away : Away r R A) (outside : ∀ a, Runs G r a.region → A (.cell a))
    (h : Hooks W) (env : Env) (param : Option Name) (handler : Stmt)
    (v : Val) (safe : SafeVal A v) (stack : List Frame)
    (roots : SavedRoots A (.catch env param handler :: stack)) :
    ReachFrame G r R cells A (fun c => SavedRoots A stack ∧
      ((∃ localEnv, Env.Safe A localEnv ∧ c = (.stmt localEnv handler, stack)) ∨
        ∃ w, SafeVal A w ∧ c = (.raise w, stack)))
      (step h (.raise v, .catch env param handler :: stack)) := by
  have he : Env.Safe A env := fun n hn => roots n (List.mem_append_left _ hn)
  have tail : SavedRoots A stack := fun n hn => roots n (List.mem_append_right _ hn)
  have start : ReachFrame G r R cells A (fun c =>
      (∃ localEnv, Env.Safe A localEnv ∧ c = (.stmt localEnv handler, [])) ∨
        ∃ w, SafeVal A w ∧ c = (.raise w, []))
      (guarded (unwind h v (.catch env param handler))) := by
    unfold guarded
    apply (unwindCatch_frame away outside h env param handler he v safe).request
    intro result ok
    cases result with
    | ok c => exact reachFrame_pure r R cells A c (.inl ok)
    | error w => exact reachFrame_pure r R cells A _ (.inr ⟨w, ok, rfl⟩)
  simp only [step, map_eq_pure_bind]
  apply start.bind
  rintro _ (⟨localEnv, ok, rfl⟩ | ⟨w, ok, rfl⟩)
  · exact reachFrame_pure r R cells A _ ⟨tail, .inl ⟨localEnv, ok, rfl⟩⟩
  · exact reachFrame_pure r R cells A _ ⟨tail, .inr ⟨w, ok, rfl⟩⟩

end CoreJS.Machine

end
