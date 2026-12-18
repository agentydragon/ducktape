module

public import Operations.SharedPrefix
public import EsmSplit.CoreJS.BindingUpdate
public import EsmSplit.CoreJS.EvalLiteralValue
public import EsmSplit.CoreJS.OrderedRows

@[expose] public section

namespace EsmSplit.Approaches.Operations.ScalarFrames

open CoreJS

variable {w : World} {a b : LinkedUnit}

/-- A lexical literal has no input cells. Its only store effect is initialization
of the linked destination; returning to the root region is common to both orders. -/
structure Write (u : LinkedUnit) where
  cell : Addr
  value : Val
  evalStep : ∀ (w : World) n (s : State w), runUnits n [u] s =
    if n < 2 then .fuel else .ok () {s.assign cell value with region := 0}
  machineStep : ∀ (w : World) n (s : State w), Machine.runUnits n [u] s =
    if n < 4 then .fuel else .ok () {s.assign cell value with region := 0}

namespace Write

def literal {id : Nat} {env : Env} {kind : DeclKind} {x : Name}
    {e : Expr} {v : Val} {dest : Addr} (lex : kind ≠ .var)
    (bound : env.vars.lookup x = some dest) (lit : e.literalValue? = some v) :
    Write (id, .decl kind x e, env) where
  cell := dest
  value := v
  evalStep := by
    intro w n s
    cases kind <;> try contradiction
    all_goals
      match n with
      | 0 | 1 => rfl
      | k + 2 =>
        simp only [runUnits, runUnit, inRegion, execStmt, evalExpr_literalValue lit, initVar,
          bound, pure_bind]
        rfl
  machineStep := by
    intro w n s
    match n with
    | 0 | 1 => rfl
    | k + 2 =>
      simp only [Machine.runUnits, M.bind_apply, SharedPrefix.literalWrite lex bound lit k]
      by_cases small : k < 2
      · rw [ite_eq_left small, ite_eq_left (by omega)]
      · rw [ite_eq_right small, ite_eq_right (by omega)]
        rfl

/-- Classify only actual linked literal declarations. Unresolved destinations,
reads, and every other shape remain barriers. -/
def check? : (u : LinkedUnit) → Option (Write u)
  | (_, .decl kind x e, env) => do
    let .isTrue lex := (inferInstance : Decidable (kind ≠ .var)) | none
    let lit ← e.literalValue?.attach
    let dest ← (env.vars.lookup x).attach
    return literal lex dest.property lit.property
  | _ => none

/-- A guard on any other cell survives a normal step. This includes the
uninitialized status of a second destination at a reached cut. -/
private theorem frame (x : Write a) {s t : State w} {n cost : Nat}
    (hit : (if n < cost then Res.fuel else
      Res.ok () {s.assign x.cell x.value with region := 0}) = .ok () t)
    (c : Addr) (other : c ≠ x.cell) : t.cellAt c = s.cellAt c := by
  split at hit
  · contradiction
  cases hit
  exact s.cellAt_assign_other x.cell x.value c other

theorem evaluatorFrame (x : Write a) {fuel : Nat} {s t : State w}
    (hit : runUnits fuel [a] s = .ok () t)
    (c : Addr) (other : c ≠ x.cell) : t.cellAt c = s.cellAt c :=
  x.frame ((x.evalStep w fuel s).symm.trans hit) c other

theorem machineFrame (x : Write a) {fuel : Nat} {s t : State w}
    (hit : Machine.runUnits fuel [a] s = .ok () t)
    (c : Addr) (other : c ≠ x.cell) : t.cellAt c = s.cellAt c :=
  x.frame ((x.machineStep w fuel s).symm.trans hit) c other

private theorem swap (x : Write a) (y : Write b) (distinct : x.cell ≠ y.cell)
    (run : List LinkedUnit → M w Unit)
    (append : ∀ xs ys, run (xs ++ ys) = (run xs >>= fun _ => run ys))
    (n cost : Nat)
    (step : ∀ {u} (z : Write u) (s : State w), run [u] s =
      if n < cost then .fuel else .ok () {s.assign z.cell z.value with region := 0})
    (s : State w) : run [a,b] s = run [b,a] s := by
  have states :
      {({s.assign x.cell x.value with region := 0}).assign y.cell y.value with region := 0} =
        {({s.assign y.cell y.value with region := 0}).assign x.cell x.value with region := 0} := by
    simpa only [State.assign] using
      congrArg (fun t : State w => {t with region := 0})
        (s.assign_comm x.cell y.cell x.value y.value distinct)
  change run ([a] ++ [b]) s = run ([b] ++ [a]) s
  rw [append, append [b], M.bind_apply, M.bind_apply]
  by_cases short : n < cost <;>
    simp only [step x, step y, short, ↓reduceIte, states]

theorem evaluator (x : Write a) (y : Write b) (distinct : x.cell ≠ y.cell)
    (fuel : Nat) (s : State w) : runUnits fuel [a,b] s = runUnits fuel [b,a] s :=
  swap x y distinct (runUnits fuel)
    (OrderedRows.append _ (execStmt fuel) (fun _ _ => rfl) rfl)
    fuel 2 (fun z => z.evalStep w fuel) s

theorem machine (x : Write a) (y : Write b) (distinct : x.cell ≠ y.cell)
    (fuel : Nat) (s : State w) : Machine.runUnits fuel [a,b] s = Machine.runUnits fuel [b,a] s :=
  swap x y distinct (Machine.runUnits fuel)
    (OrderedRows.append _ (Machine.execStmt fuel) (fun _ _ => rfl) rfl)
    fuel 4 (fun z => z.machineStep w fuel) s

end Write

end EsmSplit.Approaches.Operations.ScalarFrames

end
