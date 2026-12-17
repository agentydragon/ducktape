module

public import EsmSplit.CoreJS.MoveLocal
public import EsmSplit.CoreJS.ReadyCompletion

public section

namespace CoreJS.ExactProjectedSwap

/-- Arrays of primitive literals, including the unary minus retained by lowering. -/
inductive LiteralElement : Expr → Prop where
  | primitive {e} : e.isLiteral = true → LiteralElement e
  | neg (n : Float) : LiteralElement (.unary .neg (.num n))

inductive LiteralElements : List Expr → Prop where
  | nil : LiteralElements []
  | cons {e es} : LiteralElement e → LiteralElements es → LiteralElements (e :: es)

private def literalElement? : (e : Expr) → Option (PLift (LiteralElement e))
  | .unary .neg (.num n) => some ⟨.neg n⟩
  | e => if literal : e.isLiteral = true then some ⟨.primitive literal⟩ else none

def literalElements? : (es : List Expr) → Option (PLift (LiteralElements es))
  | [] => some ⟨.nil⟩
  | e :: es => do
    let ⟨element⟩ ← literalElement? e
    let ⟨rest⟩ ← literalElements? es
    return ⟨.cons element rest⟩

private theorem LiteralElement.allocOnly {e} (checked : LiteralElement e) : e.allocOnly = true := by
  cases checked with
  | primitive literal => cases e <;> simp_all [Expr.isLiteral, Expr.allocOnly]
  | neg => rfl

theorem LiteralElements.allocOnly {es} (checked : LiteralElements es) :
    (Expr.arr es).allocOnly = true := by
  induction checked with
  | nil => rfl
  | cons element _ rest => simpa [Expr.allocOnly, allocOnlyAll, element.allocOnly] using rest

/-- The bound is exact on primitive literals and their numeric negations. -/
private theorem LiteralElement.evaluate {e} (checked : LiteralElement e)
    (w : World) (fuel : Nat) (env : Env) :
    ∃ v, evalExpr (W := w) fuel env e = if fuel < e.need then outOfFuel else pure v := by
  cases checked with
  | primitive literal =>
    cases e <;> simp only [Expr.isLiteral, Bool.false_eq_true] at literal
    all_goals exact ⟨_, by cases fuel <;> rfl⟩
  | neg n =>
    refine ⟨.num (-n), ?_⟩
    cases fuel with
    | zero => rfl
    | succ remaining => cases remaining <;> rfl

/-- The argument evaluator does not invoke an iterator on any admitted element.
It consumes one level of fuel for each cons and the empty tail. -/
private theorem LiteralElements.evaluate {es} (checked : LiteralElements es)
    (w : World) (fuel : Nat) (env : Env) :
    ∃ vs, evalArgs (W := w) fuel env es = if fuel < needAll es then outOfFuel else pure vs := by
  induction checked generalizing fuel with
  | nil => exact ⟨[], by cases fuel <;> rfl⟩
  | @cons e es element _ ih =>
    cases fuel with
    | zero => exact ⟨[], by simp [evalArgs, needAll]⟩
    | succ fuel =>
      obtain ⟨v, first⟩ := element.evaluate w fuel env
      obtain ⟨vs, rest⟩ := ih fuel
      refine ⟨v :: vs, ?_⟩
      have compare : fuel < max e.need (needAll es) ↔ fuel < e.need ∨ fuel < needAll es := by omega
      simp only [evalArgs, Expr.argument_of_allocOnly element.allocOnly, Bool.false_eq_true,
        ↓reduceIte, first, rest, needAll, Nat.succ_lt_succ_iff, compare]
      by_cases headFuel : fuel < e.need <;> by_cases tailFuel : fuel < needAll es <;>
        simp [headFuel, tailFuel] <;> rfl

/-- [Array Initializer](https://tc39.es/ecma262/#sec-array-initializer):
dense literals and the lowering's sparse literals with explicit hole indices.
Only constant elements are admitted, so evaluating left to right cannot
invoke an iterator, getter or conversion callback. Keep the actual hole list:
an elision advances length without defining an own property. -/
@[expose] def arrayExpr (holes : Option (List Nat)) (es : List Expr) : Expr :=
  match holes with
  | none => .arr es
  | some indices => .prim (.sparseArray indices) es

private def build (holes : Option (List Nat)) (vs : List Val) : Obj :=
  match holes with
  | none => arrayObject vs
  | some indices => sparseArrayObject indices vs

private theorem LiteralElements.run {w : World} {es} (checked : LiteralElements es)
    (env : Env) (holes : Option (List Nat)) (fuel : Nat) :
    ∃ vs, evalExpr (W := w) fuel env (arrayExpr holes es) =
      if fuel ≤ needAll es then outOfFuel else (do
        let a ← alloc (build holes vs)
        pure (.obj a)) := by
  cases fuel with
  | zero => exact ⟨[], by simp only [Nat.zero_le, ite_true]; rfl⟩
  | succ fuel =>
    obtain ⟨vs, evaluated⟩ := checked.evaluate w fuel env
    refine ⟨vs, ?_⟩
    cases holes <;> by_cases small : fuel < needAll es <;>
      simp only [arrayExpr, evalExpr, evaluated, show (fuel + 1 ≤ needAll es) = (fuel < needAll es) from rfl,
        small, ite_true, ite_false, pure_bind] <;> rfl

theorem LiteralElements.evalArray {w : World} {es} (checked : LiteralElements es)
    (env : Env) (holes : Option (List Nat)) (fuel : Nat) (s : State w) (sized : Sized s) :
    if fuel ≤ needAll es then evalExpr fuel env (arrayExpr holes es) s = .fuel
    else ∃ v t, evalExpr fuel env (arrayExpr holes es) s = .ok v t ∧ Sized t ∧ Extends s t := by
  obtain ⟨vs, run⟩ := checked.run (w := w) env holes fuel
  rw [run]
  split
  · rfl
  · obtain ⟨a, t, allocated, sizedT, _⟩ := total_alloc (build holes vs) s sized
    exact ⟨.obj a, t, by rw [M.bind_apply, allocated]; rfl, sizedT, (alloc_ok allocated).2⟩

theorem LiteralElements.localExpr {w : World} {es} (checked : LiteralElements es)
    (env : Env) (holes : Option (List Nat)) (r fuel : Nat) :
    Local r (fun _ => False) (evalExpr (W := w) fuel env (arrayExpr holes es)) := by
  obtain ⟨vs, run⟩ := checked.run (w := w) env holes fuel
  rw [run]
  split
  · exact local_outOfFuel
  · exact (local_alloc _).bind' fun _ => local_pure _

theorem LiteralElements.localDecl {w : World} {es} (checked : LiteralElements es)
    (env : Env) (holes : Option (List Nat)) (r : Nat) (kind : DeclKind) (x : Name)
    (own : ∀ c, env.vars.lookup x = some c → c.region = r) (fuel : Nat) :
    Local r (fun _ => False) (execStmt (W := w) fuel env (.decl kind x (arrayExpr holes es))) := by
  cases fuel with
  | zero => exact local_outOfFuel
  | succ fuel =>
    have localExpr := checked.localExpr (w := w) env holes r fuel
    cases kind <;> unfold execStmt
    case var => exact localExpr.bind' fun v => (local_writeVar own v).bind' fun _ => local_pure _
    all_goals exact localExpr.bind' fun v => (local_initVar own v).bind' fun _ => local_pure _

end CoreJS.ExactProjectedSwap

end
