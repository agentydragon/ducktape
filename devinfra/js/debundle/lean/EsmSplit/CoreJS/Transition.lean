module

public import EsmSplit.CoreJS.State

@[expose] public section

namespace CoreJS

variable {W : World} {α β : Type}

/-- Continue from an already computed result. Only success supplies a state
to the continuation. In particular, a stop keeps its diagnostic and state. -/
def Res.bindM (r : Res W α) (k : α → M W β) : Res W β :=
  match r with
  | .ok a t => k a t
  | .throw v t => .throw v t
  | .unknown why t => .unknown why t
  | .fuel => .fuel
  | .violated p => .violated p

theorem M.bind_result (m : M W α) (k : α → M W β) (s : State W) :
    (m >>= k) s = (m s).bindM k := by
  rw [M.bind_apply]
  cases m s <;> rfl

theorem Res.bindM_ok {r : Res W α} {k : α → M W β} {b : β} {t : State W}
    (ok : r.bindM k = .ok b t) : ∃ a mid, r = .ok a mid ∧ k a mid = .ok b t := by
  cases r <;> try cases ok
  exact ⟨_, _, rfl, ok⟩

/-- Invert a successful bind that snapshots the intermediate state. -/
theorem M.bind_snapshot_ok {m : M W α} {k : α → State W → M W β} {b : β} {s t : State W}
    (ok : (m >>= fun a => getState >>= k a) s = .ok b t) :
    ∃ a mid, m s = .ok a mid ∧ k a mid mid = .ok b t := by
  rw [bind_result] at ok
  obtain ⟨a, mid, ran, next⟩ := Res.bindM_ok ok
  exact ⟨a, mid, ran, next⟩

end CoreJS

end
