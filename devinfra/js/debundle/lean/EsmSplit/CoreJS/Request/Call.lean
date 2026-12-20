module

public import EsmSplit.CoreJS.Request.Frame

@[expose] public section

/-! Call and constructor requests preserve the heap envelope given framed callbacks. -/

namespace CoreJS

variable {W : World}

/-- The graph envelope does not change when a nested call substitutes its lexical capabilities. -/
theorem ReachFrame.withCells {r R inside outside A P} {m : M W α} (hf : ReachFrame G r R inside A P m)
    (roots : ∀ a, some a ∈ inside → A (.cell a)) : ReachFrame G r R outside A P m := by
  constructor
  · intro s H C hs hr
    exact hf.replace s H C (hs.withCells roots) hr
  · intro s hs hr
    exact hf.preserves s (hs.withCells roots) hr
  · intro s hs hr
    have result := hf.accessible s (hs.withCells roots) hr
    cases h : m s <;> rw [h] at result
    · exact ⟨result.1, result.2.withCells hs.supplied⟩
    · exact ⟨result.1, result.2.withCells hs.supplied⟩
    · exact result.withCells hs.supplied
    · exact trivial
    · exact trivial
  · intro s hs hr
    exact hf.checkpoint s (hs.withCells roots) hr

def CallFramed (G : Nat → Prop) (r : Nat) (R : Addr → Prop) (cells : List (Option Addr)) (A : HeapNode → Prop)
    (call : Call W) : Prop :=
  ∀ f this args,
    SafeVal A f →
      SafeVal A this →
      (∀ arg ∈ args, SafeVal A arg) → ReachFrame G r R cells A (SafeVal A) (call f this args)

/-- Invoke a reachable callable with a reachable receiver and arguments. -/
theorem perform_call {r R cells A} (call : Call W) (construct : Val → List Val → M W Val) (code)
    (hf : CallFramed G r R cells A call) (f this : WVal) (args : List WVal) :
    ReachFrame G r R cells A (fun _ => True)
      (perform call construct code cells (.call f this args)) :=
  (reachFrame_fromW r R cells A f).bind fun callee hc =>
    (reachFrame_fromW r R cells A this).bind fun receiver hr =>
      (reachFrame_fromWList r R cells A args).bind fun vs hv =>
        (hf callee receiver vs hc hr hv).bind fun v safe =>
          (reachFrame_toW r R cells A v safe).bind fun w _ =>
            reachFrame_pure r R cells A (Told.value w) trivial

/-- Invoke a reachable constructor with reachable arguments. -/
theorem perform_construct {r R cells A} (call : Call W) (construct : Val → List Val → M W Val)
    (code)
    (hf :
      ∀ f args,
        SafeVal A f →
          (∀ arg ∈ args, SafeVal A arg) → ReachFrame G r R cells A (SafeVal A) (construct f args))
    (f : WVal) (args : List WVal) :
    ReachFrame G r R cells A (fun _ => True)
      (perform call construct code cells (.construct f args)) :=
  (reachFrame_fromW r R cells A f).bind fun callee hc =>
    (reachFrame_fromWList r R cells A args).bind fun vs hv =>
      (hf callee vs hc hv).bind fun v safe =>
        (reachFrame_toW r R cells A v safe).bind fun w _ =>
          reachFrame_pure r R cells A (Told.value w) trivial

theorem CallFramed.getter {r R cells A} {call : Call W} (hf : CallFramed G r R cells A call)
    (f base : Val) (safe : SafeVal A f) (recv : SafeVal A base) :
    ReachFrame G r R cells A (SafeVal A) (call f base []) :=
  hf f base [] safe recv (by simp)

theorem CallFramed.setter {r R cells A} {call : Call W} (hf : CallFramed G r R cells A call)
    (f base value : Val) (sf : SafeVal A f) (sb : SafeVal A base) (sv : SafeVal A value) :
    ReachFrame G r R cells A (SafeVal A) (call f base [value]) :=
  hf f base [value] sf sb fun _ h => List.mem_singleton.mp h ▸ sv

end CoreJS

end
