module

public import EsmSplit.CoreJS.GlobalResolution
public import EsmSplit.CoreJS.Host.HostPromise

public section

namespace EsmSplit.Approaches.Operations.VmGlobalProbe

open CoreJS

variable {W : World}

/-- A typeof fallback only applies after the binding request declined.
Even at the very same state the bare identifier is still unanswered. -/
theorem fallback (name : String) (s : State W) (env : Env) (call : Call W)
    (tag : (HostPromise.typeofUndefined name).Satisfied W)
    (miss : W.hostRef (.binding name) s.world.state = none) :
    observeGlobalTypeof name s = .ok (.str "undefined") s ∧
    GlobalResolution.readBinding call env name none s =
      .unknown (.unansweredHostRef (.binding name)) s := by
  refine ⟨?_, GlobalResolution.readBinding_unanswered call env name s miss⟩
  have answer : W.globalTypeof name s.world.state = some (.ret (.str "undefined"), s.world.state) :=
    tag.1 name .undefined (by simp) _
  simp [observeGlobalTypeof, worldAnswer, World.respond, World.observeBindingType, miss, answer, fromWorld, Primitive.val]

/-- Independent receiver and property observations. These are promises
about every state, not conclusions from before/after descriptor samples. -/
theorem property (key : String)
    (root : HostPromise.ecmascriptGlobal.Satisfied W)
    (member : (HostPromise.globalPropertyUndefined key).Satisfied W) :
    (readObservedRef (.binding "globalThis") : M W Val) = pure (.host "globalThis") ∧
    (readObservedRef (.property "globalThis" key) : M W Val) = pure .undef := by
  have receiver : W.StableRead (.binding "globalThis") (.identity "globalThis") :=
    root.2.1 _ _ (by rfl)
  have field : W.StableRead (.property "globalThis" key) .undef :=
    member.2.1 _ _ (by simp)
  exact ⟨receiver.readObservedRef_eq_pure (by rfl), field.readObservedRef_eq_pure (by rfl)⟩

end EsmSplit.Approaches.Operations.VmGlobalProbe

end
