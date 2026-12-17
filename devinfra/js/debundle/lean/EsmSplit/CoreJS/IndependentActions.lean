module

public import EsmSplit.CoreJS.StateImage

@[expose] public section

namespace CoreJS.IndepSwap

variable {W : World}

/-- From a state in `P`, `m` completes or exhausts its bound; it never throws, stops or violates a premise. -/
def OkOrFuel {α : Type} (P : State W → Prop) (m : M W α) : Prop :=
  ∀ s, P s → (∃ a t, m s = .ok a t) ∨ m s = .fuel

/-- A successful step from a state in `P` ends in `P`. -/
def Keeps {α : Type} (P : State W → Prop) (m : M W α) : Prop :=
  ∀ s a t, P s → m s = .ok a t → P t

/-- Successful runs of `A` then `B` from `P` are successful runs of `B` then `A` with the same values and final
state. -/
abbrev SwapOk {α β : Type} (P : State W → Prop) (A : M W α) (B : M W β) := CommuteOn P A B

private def both {α β : Type} (a : M W α) (b : M W β) : M W Unit := do
  let _ ← a
  let _ ← b
  pure ()

private theorem both_ok {α β : Type} {a : M W α} {b : M W β} {s t : State W} :
    both a b s = .ok () t ↔ Img b (Img a (· = s)) t := by
  constructor
  · intro h
    obtain ⟨x, u, ha, rest⟩ := bind_ok h
    obtain ⟨y, v, hb, done⟩ := bind_ok rest
    cases done
    exact ⟨u, y, ⟨s, x, rfl, ha⟩, hb⟩
  · rintro ⟨u, y, ⟨_, x, rfl, ha⟩, hb⟩
    simp only [both, M.bind_apply, ha, hb]
    rfl

private theorem both_total {α β : Type} {P : State W → Prop} {a : M W α} {b : M W β}
    (aTotal : OkOrFuel P a) (bTotal : OkOrFuel P b) (keep : Keeps P a) : OkOrFuel P (both a b) := by
  intro s hs
  rcases aTotal s hs with ⟨x, u, ha⟩ | ha
  · rcases bTotal u (keep s x u hs ha) with ⟨y, t, hb⟩ | hb
    · exact .inl ⟨(), t, both_ok.mpr ⟨u, y, ⟨s, x, rfl, ha⟩, hb⟩⟩
    · exact .inr (by simp only [both, M.bind_apply, ha, hb])
  · exact .inr (by simp only [both, M.bind_apply, ha])

/-- The equal images give exactly the same successful endpoints. With both orders
total up to fuel, failure to reach any endpoint is exhaustion in both orders.
The continuation can itself throw, stop, exhaust fuel or violate a promise. -/
theorem swapActions {α β γ : Type} {P : State W → Prop} {a : M W α} {b : M W β}
    (ab : CommuteOn P a b) (ba : CommuteOn P b a)
    (aTotal : OkOrFuel P a) (bTotal : OkOrFuel P b) (aKeeps : Keeps P a) (bKeeps : Keeps P b)
    (tail : M W γ) (s : State W) (hs : P s) :
    (a >>= fun _ => b >>= fun _ => tail) s = (b >>= fun _ => a >>= fun _ => tail) s := by
  have image := img_comm_on (X := (· = s)) (fun _ h => h.symm ▸ hs) ab ba
  have ok (t : State W) : both a b s = .ok () t ↔ both b a s = .ok () t := by
    rw [both_ok, both_ok, image]
  have same : both a b s = both b a s := by
    rcases both_total aTotal bTotal aKeeps s hs with ⟨⟨⟩, t, ht⟩ | hf
    · exact ht.trans ((ok t).mp ht).symm
    · rcases both_total bTotal aTotal bKeeps s hs with ⟨⟨⟩, t, ht⟩ | hg
      · have hit := (ok t).mpr ht
        rw [hf] at hit
        cases hit
      · exact hf.trans hg.symm
  have attach {δ ε : Type} (x : M W δ) (y : M W ε) :
      (both x y >>= fun _ => tail) = (x >>= fun _ => y >>= fun _ => tail) := by
    simp only [both, bind_assoc, pure_bind]
  rw [← attach a b, ← attach b a, M.bind_apply, M.bind_apply, same]

end CoreJS.IndepSwap

end
