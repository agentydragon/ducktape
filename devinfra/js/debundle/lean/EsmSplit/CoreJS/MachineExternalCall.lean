module

public import EsmSplit.CoreJS.ExternalCall
public import EsmSplit.CoreJS.Machine

@[expose] public section

namespace CoreJS.ExternalCall

variable {w : World} {s : State w} {name : String} {this : Val} {args : List Val}

/-- The suspending machine spends one tick before entering the conversation.
No assumption about the world's reply or the remaining fuel is required. -/
theorem machine (route : eligible s name this args) (n : Nat) :
    Machine.call true (n + 1) (.host name) this args s =
    (do let receiver ← toW this
        let inputs ← args.mapM toW
        Machine.converse true n hostCode [] (.host name receiver inputs false)) s := by
  obtain ⟨set, get, reflected, one, read, define⟩ := ordinary_of_eligible route
  simp [Machine.call]
  apply dispatch route (Machine.call true n) (Machine.converse true n)
  rfl

theorem machine_num {x : Float} (route : eligible s name .undef [.num x]) (n : Nat) :
    Machine.call true (n + 1) (.host name) .undef [.num x] s =
      Machine.converse true n hostCode [] (.host name (.prim .undef) [.prim (.num x)] false) s := by
  rw [machine route]
  rfl

end CoreJS.ExternalCall

end
