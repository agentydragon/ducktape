module

public import EsmSplit.CoreJS.Modules.ProgramLink
public import EsmSplit.CoreJS.StateImage

public section

namespace CoreJS

variable {w : World} {α : Type} {act : M w α} {idle : M w Flow} {i j : Nat}

/-- At this budget an inert action either exhausts fuel or returns in
every state. A successful step rules out exhaustion. -/
private theorem inert_unit (budget : idle = outOfFuel ∨ idle = pure .normal)
    {u t : State w} {f : Flow} (ran : inRegion j idle u = .ok f t) :
    f = .normal ∧ t = { u with region := 0 } ∧
      ∀ s : State w, inRegion j idle s = .ok .normal { s with region := 0 } := by
  rcases budget with rfl | rfl
  · cases ran
  · change Res.ok Flow.normal { u with region := 0 } = .ok f t at ran
    cases ran
    exact ⟨rfl, rfl, fun _ => rfl⟩

theorem commute_inert (budget : idle = outOfFuel ∨ idle = pure .normal) :
    Commute (inRegion i act) (inRegion j idle) := by
  intro s u t a b ha hb
  obtain ⟨rfl, rfl, hall⟩ := inert_unit budget hb
  obtain ⟨_, _, rfl⟩ := inRegion_ok_state ha
  exact ⟨_, hall s, ha⟩

theorem inert_commute (budget : idle = outOfFuel ∨ idle = pure .normal) :
    Commute (inRegion j idle) (inRegion i act) := by
  intro s u t a b ha hb
  obtain ⟨rfl, rfl, hall⟩ := inert_unit budget ha
  obtain ⟨_, _, rfl⟩ := inRegion_ok_state hb
  exact ⟨_, hb, hall _⟩

end CoreJS

end
