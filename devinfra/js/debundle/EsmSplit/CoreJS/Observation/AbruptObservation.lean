module

public import EsmSplit.CoreJS.Observation.HostObservation

@[expose] public section

namespace CoreJS

open LinkedBehavior

variable {W : World} {α : Type}

/-- The raw throw, before classifying a diagnostic as an engine stop. Its
view does not root queued work, so this observation requires an empty FIFO. -/
def Res.ThrowsWith (r : Res W α) (v : Val) (out : Array String) (world : Host W)
    (view : HeapNode → Option (Obj ⊕ Binding)) : Prop :=
  ∃ t, r = .throw v t ∧ t.out = out ∧ t.world = world ∧ t.jobs = #[] ∧ View t v = view

/-- A model stop exposes the handed heap. Unlike an engine-error throw,
the synchronous model-stop observation imposes no condition on the FIFO. -/
def Res.UnknownWith (r : Res W α) (out : Array String) (world : Host W)
    (view : HeapNode → Option (Obj ⊕ Binding)) : Prop :=
  ∃ why t, r = .unknown why t ∧ t.out = out ∧ t.world = world ∧ View t .undef = view

theorem Res.stopsWith_iff {r : Res W Unit} {out world view} :
    r.StopsWith out world view ↔ r.UnknownWith out world view ∨
      ∃ kind msg, r.ThrowsWith (.error kind msg) out world view := Iff.rfl

/-- After sequencing two actions, an abrupt observation either comes from
the prefix or from the continuation after the prefix completes. -/
theorem M.then_abrupt_iff {m rest : M W Unit} (P : Res W Unit → Prop)
    (noOk : ∀ t, ¬ P (.ok () t)) (s : State W) :
    P ((m >>= fun _ => rest) s) ↔ P (m s) ∨ ∃ t, m s = .ok () t ∧ P (rest t) := by
  cases h : m s with
  | ok x t => cases x; simp [M.bind_apply, h, noOk]
  | throw | unknown | fuel | violated => simp [M.bind_apply, h]

end CoreJS

end
