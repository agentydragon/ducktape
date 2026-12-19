module

public import Operations.ArithmeticAudit
public import Operations.ProjectedSchedule

public section

namespace EsmSplit.Approaches.Operations.ArithmeticPrefix

open CoreJS CoreJS.LinkedBehavior ArithmeticPlacement SemanticCut

/-- Lift a fact indexed by completed occurrences without losing any of the
runtime state. Each runner establishes this invariant from its own normal result. -/
@[expose] def Reached (P : (Nat → Prop) → State World.probe → Prop) (E : Nat → Prop)
    (w : World) (d : Display) (t : State w) := ∃ s, P E s ∧ t = linkState w d s

theorem initial {P s w d} (h : P (fun _ : Nat => False) s) :
    Reached P (fun _ => False) w d (linkState w d s) := ⟨s, h, rfl⟩

/-- In a scanner, discharge this obligation only for source slots enabled at
E. The same probe transition is used at every display, world and fuel. -/
@[expose] def Step (P : (Nat → Prop) → State World.probe → Prop) (E : Nat → Prop) (x : Nat) (row : LinkedUnit) :=
  ∀ s, P E s → ∃ b : Budget s [row], P (add E x) b.next

private theorem liftNormal {P E x w d t u row}
    (next : Step P E x row) (atCut : Reached P E w d t)
    (normal : ∀ s, t = linkState w d s → ∀ b : Budget s [row], u = linkState w d b.next) :
    Reached P (add E x) w d u := by
  obtain ⟨s, hs, eq⟩ := atCut
  obtain ⟨b, hb⟩ := next s hs
  exact ⟨b.next, hb, normal s eq b⟩

theorem evalStep {P E x w d n t u row}
    (next : Step P E x row) (atCut : Reached P E w d t) (hit : runUnits n [row] t = .ok () u) :
    Reached P (add E x) w d u := by
  apply liftNormal next atCut
  rintro s rfl b
  rw [b.rows.eval w d n] at hit
  split at hit <;> cases hit
  rfl

theorem machineStep {P E x w d n t u row}
    (next : Step P E x row) (atCut : Reached P E w d t) (hit : Machine.runUnits n [row] t = .ok () u) :
    Reached P (add E x) w d u := by
  apply liftNormal next atCut
  rintro s rfl b
  rw [b.toPrefixBudget.run n w trivial d] at hit
  split at hit <;> cases hit
  rfl

/-- The planner owes the guard only at enabled slots in its accepted plan.
Both Cuts are built from the same probe laws; no machine budget is substituted
for the evaluator depth. -/
structure Guards (a : ProjectedSchedule.Plan) (row : Nat → LinkedUnit) (start : State World.probe) where
  P : (Nat → Prop) → State World.probe → Prop
  seed : P (fun _ => False) start
  advance : ∀ x ∈ a.source, ∀ E, Enabled a.edge E x → Step P E x (row x)
  exchange : ∀ i ∈ a.source, ∀ j ∈ a.source, a.rank j < a.rank i →
    ScheduleFrontier.Independent (a.effect i) (a.effect j) → ∀ E s,
    Enabled a.edge E i → Enabled a.edge E j → P E s →
    Comparison s [row i,row j] [row j,row i]

def Guards.evalCuts {a row start} (g : Guards a row start) (w : World) (d : Display) (n : Nat) :
    ProjectedSchedule.Cuts a row (runUnits n) (linkState w d start) where
  I := fun E => Reached g.P E w d
  initial := ArithmeticPrefix.initial g.seed
  step := fun x hx E _ _ en cut hit => evalStep (g.advance x hx E en) cut hit
  pair := by
    rintro i hi j hj inv ind E _ ei ej ⟨s, live, rfl⟩
    exact (g.exchange i hi j hj inv ind E s ei ej live).runs w d n

def Guards.machineCuts {a row start} (g : Guards a row start) (w : World) (d : Display) (n : Nat) :
    ProjectedSchedule.Cuts a row (Machine.runUnits n) (linkState w d start) where
  I := fun E => Reached g.P E w d
  initial := ArithmeticPrefix.initial g.seed
  step := fun x hx E _ _ en cut hit => machineStep (g.advance x hx E en) cut hit
  pair := by
    rintro i hi j hj inv ind E _ ei ej ⟨s, live, rfl⟩
    exact (g.exchange i hi j hj inv ind E s ei ej live).machine w d n

end EsmSplit.Approaches.Operations.ArithmeticPrefix

end
