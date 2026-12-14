module

public import EsmSplit.CoreJS.MoveLocal

public section

namespace CoreJS.CalleeReadPrefix

variable {w : World}

/-- Arbitrary binding reads are safe when the computation only changes
its own region. Check the condition and both branches at smaller depth. -/
private def readLocal : Expr → Bool
  | .cond c t e => readLocal c && readLocal t && readLocal e
  | e => e.allocOnly

private theorem expr_local (r : Nat) (env : Env) (n : Nat) (e : Expr)
    (ok : readLocal e = true) :
    Local r (fun _ => True) (evalExpr n env e : M w Val) := by
  induction n generalizing e with
  | zero => exact local_outOfFuel
  | succ n ih =>
    by_cases alloc : e.allocOnly = true
    · exact (allocOnly_local r _ _).1 env e alloc fun _ _ _ _ => .inl trivial
    cases e <;> simp only [readLocal] at ok
    case cond c t f =>
      obtain ⟨⟨hc, ht⟩, hf⟩ := by simpa only [Bool.and_eq_true] using ok
      rw [evalExpr]
      apply (ih c hc).bind'
      intro v
      apply (local_lift _).bind'
      intro b
      cases b
      · exact ih f hf
      · exact ih t ht
    all_goals exact (alloc ok).elim

def checkUnit (src fn : Addr) (u : LinkedUnit) : Bool :=
  match u.stmt with
  | .decl _ x init =>
    let r := u.id + 1
    src.region != r && fn.region != r &&
      (u.env.vars.lookup x).all (fun a => a.region == r) && readLocal init
  | _ => false

private theorem step {src fn : Addr} {u : LinkedUnit} {n : Nat} {s t : State w} {flow : Flow}
    (ok : checkUnit src fn u = true) (run : runUnit n u.env u.id u.stmt s = .ok flow t) :
    t.cellAt src = s.cellAt src ∧ t.objAt fn = s.objAt fn := by
  obtain ⟨id, stmt, env⟩ := u
  cases stmt <;> simp only [checkUnit] at ok
  case decl kind x init =>
    simp only [Bool.and_eq_true, bne_iff_ne] at ok
    obtain ⟨⟨⟨cell, obj⟩, owns⟩, reads⟩ := ok
    have target : ∀ c, env.vars.lookup x = some c → c.region = id + 1 := by
      intro c found
      simpa [found] using owns
    have frame : Local (id + 1) (fun _ => True) (execStmt n env (.decl kind x init) : M w Flow) := by
      cases n with
      | zero => exact local_outOfFuel
      | succ n =>
        cases kind <;> unfold execStmt
        case var =>
          exact (expr_local _ env n init reads).bind' fun v =>
            (local_writeVar target v).seq (local_pure _)
        all_goals exact (expr_local _ env n init reads).bind' fun v =>
          (local_initVar target v).seq (local_pure _)
    obtain ⟨mid, exec, rfl⟩ := inRegion_ok_state run
    let start := { s with region := id + 1 }
    obtain ⟨H, C, rfl, _⟩ := frame start start flow mid ⟨rfl, rfl, rfl, rfl, fun _ _ => rfl⟩ exec
    change (start.put (id + 1) H C).cellAt src = _ ∧ (start.put (id + 1) H C).objAt fn = _
    rw [State.cellAt_put, ite_eq_right cell, State.objAt_put, ite_eq_right obj]
    exact ⟨rfl, rfl⟩
  all_goals contradiction

/-- The prefix may copy the callee, but no successful path can change
either its linked cell or the actual heap object the pair dispatches to. -/
theorem preserves {src fn : Addr} {pre : List LinkedUnit} {n : Nat} {s t : State w}
    (ok : pre.all (checkUnit src fn) = true) (run : runUnits n pre s = .ok () t) :
    t.cellAt src = s.cellAt src ∧ t.objAt fn = s.objAt fn := by
  induction pre generalizing s with
  | nil => cases run; exact ⟨rfl, rfl⟩
  | cons u rest ih =>
    simp only [List.all_cons, Bool.and_eq_true] at ok
    obtain ⟨_, mid, head, tail⟩ := bind_ok run
    have first := step (u := u) ok.1 head
    have later := ih ok.2 tail
    exact ⟨later.1.trans first.1, later.2.trans first.2⟩

end CoreJS.CalleeReadPrefix
