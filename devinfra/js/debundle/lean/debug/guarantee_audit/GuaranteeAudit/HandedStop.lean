module

public import GuaranteeAudit.Separation

@[expose] public section

namespace GuaranteeAudit.HandedStop

open CoreJS CoreJS.LinkedBehavior GuaranteeAudit.Separation

set_option maxRecDepth 8000
set_option maxHeartbeats 2000000

attribute [local cbv_eval] List.mergeSort_singleton
-- The realm heap is large, and these runs never read it.
attribute [local cbv_opaque] builtins

/-! The probe world declines the property write after the object is handed
over. The reason, output and host are identical, including the handle. Only
the heap reachable through that handle distinguishes the two stops. -/

def offer (flag : Bool) := Program.single [
  .expr (.assign (.member (.host "sink") (.str "item")) (.obj [.init (.str "flag") (.bool flag)]))]

def record (flag : Bool) : Obj :=
  { proto := some objectProto, props := [(.str "flag", .data (.bool flag) true true true)] }

def offered (d : Display) (flag : Bool) : State World.probe :=
  { stopped World.probe d #[] with
    heap := #[builtins, #[record flag]]
    world := { state := (), handed := #[⟨1, 0⟩] } }

theorem offer_unknown (d : Display) (flag : Bool) :
    runProgram World.probe d 8 (offer flag) =
      .unknown (.model "an object is written to a property of host value sink") (offered d flag) := by
  cbv

private theorem visible (flag : Bool) :
    View (offered [] flag) .undef (.obj ⟨1, 0⟩) = some (.inl (record flag)) := by
  have exposed : Exposed (offered [] flag) .undef (.obj ⟨1, 0⟩) :=
    .handed (by simp [offered])
  rw [View, ite_eq_left exposed]
  rfl

theorem handed_before_stop :
    Strength.endings.Holds (fun w => w = World.probe) (offer true) (offer false) ∧
    ¬ Strength.upToStop.Holds (fun w => w = World.probe) (offer true) (offer false) := by
  have quiet (flag : Bool) (w : World) (hw : w = World.probe) (d : Display) (n : Nat) :
      NoVerdict (runProgram w d n (offer flag)) := by
    subst w
    exact noVerdict_of_unknown (offer_unknown d flag) n
  refine ⟨preserves_of_noVerdict (quiet true) (quiet false), ?_⟩
  intro h
  have seen : StopsWith World.probe [] (offer true) _ _ _ :=
    ⟨8, .inl ⟨_, _, offer_unknown [] true, rfl, rfl, rfl⟩⟩
  have done : Ends World.probe [] (offer false) _ := ⟨8, offer_unknown [] false, by simp⟩
  have obs := (h.2 World.probe rfl [] _ _ _).mp seen
  rcases (stops_iff done).mp obs with ⟨_, _, eq, _, _, view⟩ | ⟨_, _, _, eq, _⟩ <;> cases eq
  have same := congrFun view (.obj ⟨1, 0⟩)
  rw [visible, visible] at same
  cases same

end GuaranteeAudit.HandedStop

end
