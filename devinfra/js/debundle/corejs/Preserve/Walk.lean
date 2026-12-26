module

public import CoreJS.Preserve.Keeps
public meta import CoreJS.Preserve.Constructors
public meta import Lean.Elab.Command
public meta import Lean.Elab.Tactic
public meta import Lean.Meta.Tactic.Split

public section

/-!
# Proving `Keeps` by walking a definition

`keeps` follows the shape of the two computations. A sequence or a case split gives goals for its parts, a call of
`op` applies the rule `op.keeps`, a call of a parameter applies the hypothesis about it, and an abbreviation unfolds.
The remaining goals say that a value is visible, and `grind` proves them from the constructor laws.

`keeps_rule op` states and proves `op.keeps`. A parameter that computes (a call, a continuation) occurs twice in the
statement, with a hypothesis that relates the two. Every other parameter that can hold a reference must be visible, and
so must region 0, which holds the intrinsics. `keeps_rule op induction x` proves it by induction on the parameter `x`, or on
the first one without a name.
-/

namespace Walk

open Lean Meta Elab Command Term Tactic

meta def bindingRules : List (Name × Name) :=
  [(``Bind.bind, ``CoreJS.Keeps.bind), (``Pure.pure, ``CoreJS.Keeps.pure), (``Functor.map, ``CoreJS.Keeps.map),
    (``Functor.discard, ``CoreJS.Keeps.discard), (``ite, ``CoreJS.Keeps.ite),
    (``CoreJS.attempt, ``CoreJS.Keeps.attempt)]

meta def rule? (op : Name) : MetaM (Option Name) := do
  if let some rule := bindingRules.lookup op then return rule
  let rule := op ++ `keeps
  return if (← getEnv).contains rule then rule else none

meta def closeVisible (g : MVarId) : TacticM (Option MVarId) := g.withContext do
  if ← g.assumptionCore then return none
  try
    let tac ← `(tactic| first | exact CoreJS.Visible.all _ | (try (refine CoreJS.visible_function.2 fun _ _ => ?_; try dsimp only)); grind (gen := 16) (ematch := 16))
    let [] ← Tactic.run g (evalTactic tac) | return g
    return none
  catch _ => return g

/-- Record that the scrutinees of a case split are visible, where that is known. -/
meta def scrutinees (V : Expr) (g : MVarId) (matcher : Expr) : TacticM MVarId := g.withContext do
  let some app ← matchMatcherApp? matcher | return g
  let mut g := g
  for scrutinee in app.discrs do
    unless scrutinee.isFVar do
      if let some fact ← g.withContext (visible? V scrutinee) then
        let proof ← g.withContext (mkFreshExprSyntheticOpaqueMVar fact)
        if (← closeVisible proof.mvarId!).isNone then
          g := (← (← g.assert `seen fact (← instantiateMVars proof)).intro1P).2
  return g

meta partial def walk (g : MVarId) : TacticM (List MVarId) := g.withContext do
  checkSystem "keeps"
  if ← g.isAssigned then return []
  let goal ← whnfR (← instantiateMVars (← g.getType))
  if goal.isForall then
    if ← g.assumptionCore then return []
    return ← walk (← g.intros).2
  unless goal.isAppOf ``CoreJS.Keeps do return (← closeVisible g).toList
  let args := goal.getAppArgs
  let n := args.size
  let sides (f : Expr → MetaM Expr) : MetaM MVarId := do
    g.change (mkAppN goal.getAppFn (args.set! (n - 2) (← f args[n - 2]!) |>.set! (n - 1) (← f args[n - 1]!)))
  let m := args[n - 2]!
  let fn := m.getAppFn
  if m.isLambda then return [g]
  if m.isLet || fn.isLambda || fn.isMData || fn.isLet then
    return ← walk (← sides fun e => return (← zetaReduce e.consumeMData).headBeta)
  if let some op := fn.constName? then
    if op == ``dite || (← isMatcher op) then
      if let .reduced _ ← reduceMatcher? m then
        return ← walk (← sides fun e => return match ← reduceMatcher? e with | .reduced e => e.headBeta | _ => e)
      let g ← scrutinees args[n - 3]! g m
      let some gs ← g.withContext (splitTarget? g) | return [g]
      return (← gs.mapM walk).flatten
    if let some rule ← rule? op then
      return (← (← g.apply (← mkConstWithFreshMVarLevels rule)).mapM walk).flatten
  for h in ← getLCtx do
    unless h.isImplementationDetail do
      let conclusion := (← whnfR (← instantiateMVars h.type)).getForallBody
      if conclusion.isAppOf ``CoreJS.Keeps && (conclusion.getArg! (n - 2)).getAppFn == fn then
        if let some gs ← observing? (g.apply h.toExpr) then
          return (← gs.mapM walk).flatten
  if let some op := fn.constName? then
    if ← isReducible op then
      return ← walk (← sides fun e => return (← unfoldDefinition? e).getD e |>.headBeta)
  return [g]

elab "keeps" : tactic => do replaceMainGoal (← walk (← getMainGoal))

/-- The computation type `type` ends in, below its arguments. -/
meta def computes (type : Expr) : MetaM Bool := withReducible <| forallTelescopeReducing type fun _ result => return result.isAppOf ``CoreJS.M

mutual

/-- `x` and `y` of type `type` do the same for the same visible arguments. -/
meta partial def related (V type x y : Expr) : MetaM Expr := do
  match ← whnfR type with
  | .forallE name dom body _ =>
    withParameter V name .default dom fun a b hyps => do
      mkForallFVars (#[a] ++ (if a == b then #[] else #[b]) ++ hyps)
        (← related V (body.instantiate1 a) (mkApp x a).headBeta (mkApp y b).headBeta)
  | _ => mkAppM ``CoreJS.Keeps #[V, x, y]

/-- A parameter of an operation: its two versions, the same one for data, and what is assumed about them. -/
meta partial def withParameter {α : Type} (V : Expr) (name : Name) (info : BinderInfo) (type : Expr)
    (k : Expr → Expr → Array Expr → MetaM α) : MetaM α :=
  withLocalDecl name info type fun a => do
    if ← computes type then
      withLocalDecl (name.appendAfter "'") info type fun b => do
        withLocalDeclD (name.appendAfter "_keeps") (← related V type a b) fun h => k a b #[h]
    else if type.isSort then
      if type.isType then withLocalDecl `inst .instImplicit (← mkAppM ``CoreJS.HasVisible #[a]) fun h => k a a #[h]
      else k a a #[]
    else match ← visible? V a with
      | some fact => withLocalDeclD (name.appendAfter "_visible") fact fun h => k a a #[h]
      | none => k a a #[]

end

meta partial def ruleStatement (V op : Expr) : MetaM Expr := do
  let rec go (type x y : Expr) (seen : Array Expr) : MetaM Expr := do
    match type with
    | .forallE name dom body info =>
      withParameter V name info dom fun a b hyps =>
        go (body.instantiate1 a) (mkApp x a) (mkApp y b)
          (seen ++ #[a] ++ (if a == b then #[] else #[b]) ++ hyps)
    | _ =>
      if type.isAppOf ``CoreJS.M then mkForallFVars seen (← mkAppM ``CoreJS.Keeps #[V, x, y])
      else match ← whnfR type with
        | type@(.forallE ..) => go type x y seen
        | _ => throwError "{op} does not compute"
  go (← inferType op) op op #[]

/-- Introduce the parameters up to `x`, or up to the first one without a name, which becomes `x`. -/
elab "intro_until " x:ident : tactic => do
  let mut g ← getMainGoal
  repeat
    let .forallE name .. ← whnfR (← g.getType) | throwError "no parameter {x}"
    if name == x.getId || name.hasMacroScopes then
      g := (← g.intro x.getId).2
      break
    g := (← g.intro1P).2
  replaceMainGoal [g]

syntax (name := keepsRule) "keeps_rule " ident (&" induction " ident)? : command

@[command_elab keepsRule] meta def elabKeepsRule : CommandElab := fun stx => do
  let `(keeps_rule $op $[induction $x]?) := stx | throwUnsupportedSyntax
  liftTermElabM do
    let op ← realizeGlobalConstNoOverloadWithInfo op
    let statement ← withLocalDecl `V .implicit (← mkArrow (.const ``Nat []) (mkSort .zero)) fun V => do
      withLocalDeclD `zero (mkApp V (mkNatLit 0)) fun zero => do mkForallFVars #[V, zero] (← ruleStatement V (.const op []))
    let statement ← instantiateMVars statement
    let tac ← match x with
      | some x => `(tactic| (intro_until $x; induction $x:ident <;> intros <;> unfold $(mkIdent op) <;> keeps))
      | none => `(tactic| (intros; unfold $(mkIdent op); keeps))
    let proof ← elabTermEnsuringType (← `(by $tac:tactic)) statement
    synthesizeSyntheticMVarsNoPostponing
    addDecl <| .thmDecl { name := op ++ `keeps, levelParams := [], type := statement, value := ← instantiateMVars proof }

end Walk

end
