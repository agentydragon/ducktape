module

public import EsmSplit.CoreJS.AbruptObservation
public import EsmSplit.CoreJS.Request.Frame

public section

namespace CoreJS.LinkedBehavior

variable {W : World}

/-- Replacing a region the envelope avoids keeps the edges out of the envelope. -/
private theorem edge_put {A : HeapNode → Prop} {t : State W} {r : Nat}
    (away : ∀ node, A node → node.addr.region ≠ r) {H : Array Obj} {C : Array Binding}
    {a b : HeapNode} (ha : A a) : Edge (t.put r H C) a b ↔ Edge t a b := by
  have hr := away a ha
  constructor
  · intro edge
    cases edge with
    | obj ho hm =>
      simp only [HeapNode.addr] at hr
      rw [State.objAt_put, ite_eq_right hr] at ho
      exact .obj ho hm
    | cell hc hm =>
      simp only [HeapNode.addr] at hr
      rw [State.cellAt_put, ite_eq_right hr] at hc
      exact .cell hc hm
  · intro edge
    cases edge with
    | obj ho hm =>
      simp only [HeapNode.addr] at hr
      exact .obj (by rw [State.objAt_put, ite_eq_right hr]; exact ho) hm
    | cell hc hm =>
      simp only [HeapNode.addr] at hr
      exact .cell (by rw [State.cellAt_put, ite_eq_right hr]; exact hc) hm

/-- Replacing a region that neither the handed objects nor the thrown value can
reach leaves the view unchanged. -/
theorem view_put {A : HeapNode → Prop} {t : State W} {v : Val} {r : Nat}
    (access : Access [] A t) (safe : SafeVal A v) (away : ∀ node, A node → node.addr.region ≠ r)
    (H : Array Obj) (C : Array Binding) : View (t.put r H C) v = View t v := by
  have access' : Access [] A (t.put r H C) :=
    Access.put (R := fun _ => False) access ⟨away, fun _ _ h => h.elim⟩ H C
  have forward {node} (h : Exposed (t.put r H C) v node) : Exposed t v node := by
    induction h with
    | handed ha => exact .handed ha
    | thrown hn => exact .thrown hn
    | edge ha he ih =>
      exact .edge ih ((edge_put away (ha.envelope access' safe)).mp he)
  have backward {node} (h : Exposed t v node) : Exposed (t.put r H C) v node := by
    induction h with
    | handed ha => exact .handed ha
    | thrown hn => exact .thrown hn
    | edge ha he ih =>
      exact .edge ih ((edge_put away (ha.envelope access safe)).mpr he)
  funext node
  unfold View
  by_cases h : Exposed t v node
  · have hr := away node (h.envelope access safe)
    simp only [backward h, h, ↓reduceIte]
    cases node with
    | obj a =>
      simp only [HeapNode.addr] at hr
      simp only [content, State.objAt_put, hr, ↓reduceIte]
    | cell a =>
      simp only [HeapNode.addr] at hr
      simp only [content, State.cellAt_put, hr, ↓reduceIte]
  · have h' : ¬Exposed (t.put r H C) v node := fun h' => h (forward h')
    simp only [h, h', ↓reduceIte]

private theorem view_eraseRow {A : HeapNode → Prop} {s : State W} {q : Nat} {v : Val}
    (access : Access [] A (s.put q #[] #[])) (safe : SafeVal A v)
    (away : ∀ n, A n → n.addr.region ≠ q) :
    View (s.put q #[] #[]) v = View s v := by
  have restore : (s.put q #[] #[]).put q (s.heap[q]?.getD #[]) (s.cells[q]?.getD #[]) = s := by
    rw [State.put_put]
    cases s
    simp only [State.put, set!_same rfl]
  have h := view_put access safe away (s.heap[q]?.getD #[]) (s.cells[q]?.getD #[])
  rwa [restore, eq_comm] at h

end CoreJS.LinkedBehavior

namespace CoreJS.Res

open LinkedBehavior

variable {W : World} {α : Type} {r : Res W α} {q : Nat} {A : HeapNode → Prop}
    (access : (r.put q #[] #[]).Accessible [] A (fun _ => True))
    (away : ∀ n, A n → n.addr.region ≠ q)

include access away

/-- Recover the raw throw observation on the actual heap. The queue is
empty in either observation; no roots owned by a queued job are discarded. -/
theorem throwsWith_eraseRow (v : Val) (out : Array String) (world : Host W)
    (view : HeapNode → Option (Obj ⊕ Binding)) :
    (r.put q #[] #[]).ThrowsWith v out world view ↔ r.ThrowsWith v out world view := by
  cases r with
  | throw x s =>
    by_cases same : x = v
    · subst v
      have hidden := view_eraseRow access.2 access.1 away
      simp [Res.ThrowsWith, Res.put, hidden]
      rfl
    · simp [Res.ThrowsWith, Res.put, same]
  | _ => simp [Res.ThrowsWith, Res.put]

/-- An unknown stop compares the handed heap even if jobs remain. This
does not establish equality of the heap reachable from those jobs. -/
theorem unknownWith_eraseRow (out : Array String) (world : Host W)
    (view : HeapNode → Option (Obj ⊕ Binding)) :
    (r.put q #[] #[]).UnknownWith out world view ↔ r.UnknownWith out world view := by
  cases r with
  | unknown why s =>
    have hidden := view_eraseRow (v := .undef) access (by simp [SafeVal, Val.nodes]) away
    simp [Res.UnknownWith, Res.put, and_assoc, hidden]
    rfl
  | _ => simp [Res.UnknownWith, Res.put]

end CoreJS.Res

end
