module

public import EsmSplit.CoreJS.HostPromise
public import EsmSplit.CoreJS.ReadyCompletion

@[expose] public section

namespace CoreJS

/-- An initializer that writes only its running region, completes when the
region is present, and keeps its existing bindings unchanged. -/
structure AllocatingInitializer (promises : List HostPromise) (e : Expr) : Prop where
  frames : ∀ w, HostPromise.Worlds promises w → ∀ r fuel env,
    Local r (fun _ => False) (evalExpr (W := w) fuel env e)
  completes : ∃ bound, ∀ w, HostPromise.Worlds promises w → ∀ fuel env (s : State w), bound ≤ fuel → Sized s →
    ∃ v t, evalExpr (W := w) fuel env e s = .ok v t ∧ Sized t ∧ Extends s t

end CoreJS

end
