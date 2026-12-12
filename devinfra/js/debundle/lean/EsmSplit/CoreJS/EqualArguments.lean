module

public import EsmSplit.CoreJS.OpenCall
public import EsmSplit.CoreJS.StateMatch

@[expose] public section

namespace CoreJS.HoistedFunctionLink.EqualArguments

open LinkedBehavior DirectCallSchedule SyntaxMatch

variable {w : World} {p q : Program}

/-- The operands are pure numbers. No coercion, host request or callback
can precede dispatch in either spelling. -/
def number? : Expr → Option Float
  | .num x => some x
  | .binary .add (.num x) (.num y) => some (x + y)
  | _ => none

theorem arguments {arg : Expr} {x : Float} (checked : number? arg = some x)
    (n : Nat) (env : Env) :
    evalArgs (W := w) (n + 3) env [arg] = pure [.num x] := by
  unfold number? at checked
  split at checked <;> try contradiction
  all_goals
    cases checked
    simp only [evalArgs, Expr.argument, evalExpr, Bool.false_eq_true, ↓reduceIte, pure_bind]
    rfl

structure Cut where
  site : TerminalCall
  rest : List LinkedUnit

/-- Only the first executable initializer. In particular, two arbitrary
prefixes that happen to finish in the same state are not accepted. -/
def cut? (linked : CheckedLink p World.probe []) : Option Cut :=
  if linked.ready.region = 0 then
    match executableUnits linked with
    | (id, .decl .const x (.call (.var f) [arg]), env) :: rest =>
      match linkedValue linked.ready env f, number? arg, env.vars.lookup x with
      | some callee, some v, some result =>
        if linked.ready.cellAt result = some ⟨none, false⟩ then
          some ⟨⟨id, callee, .num v, result⟩, rest⟩
        else none
      | _, _, _ => none
    | _ => none
  else none

theorem reaches {linked : CheckedLink p World.probe []} {cut : Cut}
    (checked : cut? linked = some cut) (display : Display) (dispatch : Nat → Call w) (n : Nat) :
    Reaches p display dispatch (n + 3) cut.site.id (cut.site.withRest dispatch (n + 1) cut.rest)
      { linkState w display linked.ready with region := cut.site.id + 1 } := by
  unfold cut? at checked
  split at checked <;> try contradiction
  next root =>
    split at checked <;> try contradiction
    next id x f arg env rest units =>
      split at checked <;> try contradiction
      next callee value result hf ha hx =>
        split at checked <;> try contradiction
        cases checked
        refine ⟨linked.forWorld w display, [], env, x, .var f, [arg], rest, root, units, ?_⟩
        have fn := read_linked (s := { linkState w display linked.ready with region := id + 1 })
          (env := env) (x := f) (v := callee) hf
        rw [suspend, arguments ha]
        simp only [run, List.foldr_nil, pure_bind, evalExpr, TerminalCall.withRest,
          TerminalCall.pending, initVar, hx, bind_assoc]
        simp only [M.bind_apply, modifyState,
          CheckedLink.forWorld, fn]
        rfl

def unitMatch : MatchEq LinkedUnit
  | (i, a, e), (j, b, d) => do
    let ⟨id⟩ ← scalarEq i j
    let ⟨stmt⟩ ← stmtEq a b
    let ⟨env⟩ ← scalarEq e d
    return ⟨id ▸ stmt ▸ env ▸ rfl⟩

def cutMatch : MatchEq Cut
  | ⟨⟨i, f, a, r⟩, us⟩, ⟨⟨j, g, b, t⟩, vs⟩ => do
    let ⟨id⟩ ← scalarEq i j
    let ⟨callee⟩ ← scalarEq f g
    let ⟨arg⟩ ← scalarEq a b
    let ⟨result⟩ ← scalarEq r t
    let ⟨rest⟩ ← listEq unitMatch us vs
    return ⟨id ▸ callee ▸ arg ▸ result ▸ rest ▸ rfl⟩

structure Evidence (a : CheckedLink p World.probe []) (b : CheckedLink q World.probe []) where
  cut : Cut
  left : cut? a = some cut
  right : cut? b = some cut
  ready : a.ready = b.ready

/-- Compare actual argument values, retaining exact state, result cell,
statement identity and captured suffix. No private rows are hidden. -/
def check (a : CheckedLink p World.probe []) (b : CheckedLink q World.probe []) :
    Option (Evidence a b) :=
  match h : cut? a, k : cut? b with
  | some left, some right => do
    let ⟨same⟩ ← cutMatch left right
    let ⟨ready⟩ ← StateMatch.probe a.ready b.ready
    return ⟨left, h, k.trans (congrArg some same.symm), ready⟩
  | _, _ => none

variable {a : CheckedLink p World.probe []} {b : CheckedLink q World.probe []}

/-- Both programs reach the very same open call before dispatch. The only
change since linking is the allocation region, including for worlds that
record the entire interaction history. -/
theorem Evidence.common (e : Evidence a b) (display : Display) (dispatch : Nat → Call w) (n : Nat) :
    let atCall := { linkState w display a.ready with region := e.cut.site.id + 1 }
    let hit := fun program => Reaches program display dispatch (n + 3) e.cut.site.id
      (e.cut.site.withRest dispatch (n + 1) e.cut.rest) atCall
    hit p ∧ hit q := by
  have right := reaches e.right display dispatch n
  rw [← e.ready] at right
  exact ⟨reaches e.left display dispatch n, right⟩

/-- The same handler may reenter, throw, or return to the common suffix.
No completed run or prediction of a reply is required. -/
theorem Evidence.replies (e : Evidence a b) (display : Display) (dispatch : Nat → Call w) (n : Nat) :
    let site := e.cut.site
    let atCall := { linkState w display a.ready with region := site.id + 1 }
    let reply := dispatch (n + 3) site.callee .undef [site.argument] atCall
    let full := fun program => ((link program >>= fun ms => run dispatch (n + 5) (unitsOf ms))
      (initialState w program.regions display))
    let both := fun outcome => full p = outcome ∧ full q = outcome
    (∀ v next, reply = .ok v next →
      both ((site.withRest dispatch (n + 1) e.cut.rest).resume v next)) ∧
    (∀ err next, reply = .throw err next → both (.throw err next)) := by
  obtain ⟨left, right⟩ := e.common display dispatch n
  dsimp only
  rw [left.run, right.run]
  constructor <;> intro _ _ h <;>
    simp [OpenCall.invoke, TerminalCall.withRest, M.bind_apply, h]

end CoreJS.HoistedFunctionLink.EqualArguments

end
