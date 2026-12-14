module

public import EsmSplit.CoreJS.Schedule

@[expose] public section

/-!
# CoreJS: all-outcomes exchanges of independent units

`Indep P n u v` states what two linked units must satisfy, at bound `n` and from
states in `P`, for `u; v` and `v; u` to have *equal* runs: the same result in
every outcome, including the final state, a thrown value, a stop and an
exhausted bound. It is a semantic premise about the two unit steps, not about a
checker strategy:

- their successful steps commute in both orders (`uv`, `vu`): neither reads or
  writes what the other writes, so the final states agree;
- each step from `P` either completes or exhausts its bound (`uTotal`, `vTotal`).
  A unit that may throw or stop is not independent of a unit that writes state:
  the abrupt result carries the state, which differs by the other unit's writes;
- both steps keep `P` (`uKeeps`, `vKeeps`).

`Indep.swap` is the adjacent exchange. `runUnits_reorder` lifts it to any two
linear extensions of a dependency relation whose incomparable pairs are
independent: the trace lemma a checker needs once it has built the dependency
graph of a schedule.

The bound is a per-unit depth (`runUnits` gives each unit `n`), so an exhausted
bound carries no state and exchanges like any other outcome.
-/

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
def SwapOk {α β : Type} (P : State W → Prop) (A : M W α) (B : M W β) : Prop :=
  ∀ s, P s → ∀ u s' a b, A s = .ok a u → B u = .ok b s' → ∃ u', B s = .ok b u' ∧ A u' = .ok a s'

/-- Two units whose order does not matter for any outcome, from states in `P`, at bound `n`. -/
structure Indep (P : State W → Prop) (n : Nat) (u v : LinkedUnit) : Prop where
  uv : SwapOk P (unitStep n u : M W Flow) (unitStep n v)
  vu : SwapOk P (unitStep n v : M W Flow) (unitStep n u)
  uTotal : OkOrFuel P (unitStep n u : M W Flow)
  vTotal : OkOrFuel P (unitStep n v : M W Flow)
  uKeeps : Keeps P (unitStep n u : M W Flow)
  vKeeps : Keeps P (unitStep n v : M W Flow)

theorem Indep.symm {P : State W → Prop} {n : Nat} {u v : LinkedUnit} (h : Indep P n u v) : Indep P n v u :=
  ⟨h.vu, h.uv, h.vTotal, h.uTotal, h.vKeeps, h.uKeeps⟩

/-- If `u` exhausts its bound from `s`, it does so after `v` as well. -/
private theorem fuel_after {P : State W → Prop} {n : Nat} {u v : LinkedUnit} (h : Indep P n u v)
    {s t : State W} {b : Flow} (hs : P s) (hu : (unitStep n u : M W Flow) s = .fuel)
    (hv : (unitStep n v : M W Flow) s = .ok b t) : (unitStep n u : M W Flow) t = .fuel := by
  rcases h.uTotal t (h.vKeeps s b t hs hv) with ⟨a, s', hu'⟩ | hu'
  · obtain ⟨_, hu'', _⟩ := h.vu s hs t s' b a hv hu'
    rw [hu] at hu''
    cases hu''
  · exact hu'

/-- The adjacent exchange: two independent units give equal runs in either order. -/
theorem Indep.swap {P : State W → Prop} {n : Nat} {u v : LinkedUnit} (h : Indep P n u v)
    (rest : List LinkedUnit) (s : State W) (hs : P s) :
    (runUnits n (u :: v :: rest) : M W Unit) s = runUnits n (v :: u :: rest) s := by
  rw [runUnits_cons_apply, runUnits_cons_apply n v]
  rcases h.uTotal s hs with ⟨a, t, hu⟩ | hu
  · rw [hu]
    dsimp only
    rw [runUnits_cons_apply]
    rcases h.vTotal t (h.uKeeps s a t hs hu) with ⟨b, s', hv⟩ | hv
    · obtain ⟨u', hv', hu'⟩ := h.uv s hs t s' a b hu hv
      rw [hv, hv']
      dsimp only
      rw [runUnits_cons_apply, hu']
    · rw [hv]
      rcases h.vTotal s hs with ⟨b, t', hv'⟩ | hv'
      · rw [hv']
        dsimp only
        rw [runUnits_cons_apply]
        rcases h.uTotal t' (h.vKeeps s b t' hs hv') with ⟨a', s', hu'⟩ | hu'
        · obtain ⟨_, hu'', hv''⟩ := h.vu s hs t' s' b a' hv' hu'
          rw [hu] at hu''
          cases hu''
          rw [hv] at hv''
          cases hv''
        · rw [hu']
      · rw [hv']
  · rw [hu]
    rcases h.vTotal s hs with ⟨b, t', hv'⟩ | hv'
    · rw [hv']
      dsimp only
      rw [runUnits_cons_apply, fuel_after h hs hu hv']
    · rw [hv']

/-- Equal continuations from every state in `P` stay equal after a unit that keeps `P`. -/
theorem runUnits_cons_congr {P : State W → Prop} {n : Nat} {x : LinkedUnit} {l l' : List LinkedUnit}
    (hx : Keeps P (unitStep n x : M W Flow))
    (h : ∀ t, P t → (runUnits n l : M W Unit) t = runUnits n l' t) (s : State W) (hs : P s) :
    (runUnits n (x :: l) : M W Unit) s = runUnits n (x :: l') s := by
  rw [runUnits_cons_apply, runUnits_cons_apply]
  cases hstep : (unitStep n x : M W Flow) s with
  | ok f t => exact h t (hx s f t hs hstep)
  | _ => rfl

/-- Bring `x` to the front past units that are each independent of it. -/
theorem runUnits_pull {P : State W → Prop} {n : Nat} {x : LinkedUnit} (b : List LinkedUnit) :
    ∀ (a : List LinkedUnit), (∀ c ∈ a, Indep P n c x) →
      ∀ s, P s → (runUnits n (a ++ x :: b) : M W Unit) s = runUnits n (x :: (a ++ b)) s
  | [], _, _, _ => rfl
  | c :: a, hind, s, hs => by
    have hc := hind c (List.mem_cons_self ..)
    have ih := runUnits_pull b a (fun d hd => hind d (List.mem_cons_of_mem _ hd))
    show (runUnits n (c :: (a ++ x :: b)) : M W Unit) s = runUnits n (x :: c :: (a ++ b)) s
    rw [runUnits_cons_congr hc.uKeeps ih s hs]
    exact hc.swap (a ++ b) s hs

/-- Two linear extensions of a dependency relation give equal runs when every pair that the relation leaves
unordered is independent. `dep x y` means that `x` must run before `y`. -/
theorem runUnits_reorder {P : State W → Prop} {n : Nat} {dep : LinkedUnit → LinkedUnit → Prop}
    (hind : ∀ x y, ¬dep x y → ¬dep y x → Indep P n x y) :
    ∀ (l l' : List LinkedUnit), (∀ u ∈ l, Keeps P (unitStep n u : M W Flow)) → l.Perm l' →
      l.Pairwise (fun x y => ¬dep y x) → l'.Pairwise (fun x y => ¬dep y x) →
        ∀ s, P s → (runUnits n l : M W Unit) s = runUnits n l' s
  | [], l', _, hp, _, _, s, _ => by rw [List.Perm.nil_eq hp]
  | x :: t, l', hkeep, hp, hl, hl', s, hs => by
    obtain ⟨a, b, rfl⟩ := List.append_of_mem (hp.subset (List.mem_cons_self ..))
    have hpt : t.Perm (a ++ b) := (hp.trans List.perm_middle).cons_inv
    have hsub : List.Sublist (a ++ b) (a ++ x :: b) :=
      (List.Sublist.refl a).append ((List.Sublist.refl b).cons x)
    have hpull : ∀ c ∈ a, Indep P n c x := by
      intro c hc
      have before := List.pairwise_append.mp hl' |>.2.2 c hc x (List.mem_cons_self ..)
      have after := (List.pairwise_cons.mp hl).1 c (hpt.symm.subset (List.mem_append_left _ hc))
      exact hind c x after before
    rw [runUnits_pull b a hpull s hs]
    exact runUnits_cons_congr (hkeep x (List.mem_cons_self ..))
      (fun t' ht' => runUnits_reorder hind t (a ++ b) (fun u hu => hkeep u (List.mem_cons_of_mem _ hu)) hpt
        (List.pairwise_cons.mp hl).2 (hl'.sublist hsub) t' ht') s hs

end CoreJS.IndepSwap

end
