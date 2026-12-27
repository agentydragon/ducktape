module

public import CoreJS.Preserve.Visible
public meta import Lean.Elab.Command

public section

/-!
# Constructor laws for `Visible`

`visible_constructors T by tac` states and proves, for each constructor `c` of `T`, that `Visible V (c a b …)` is the
conjunction of `Visible V` for the arguments that can hold a reference.
-/

namespace Walk

open Lean Meta Elab Command Term

/-- `Visible V a`, or nothing for a type or plain data. -/
meta def visible? (V a : Expr) : MetaM (Option Expr) := do
  unless (← getLevel (← inferType a)) == .one do return none
  let p ← mkAppOptM ``CoreJS.Visible #[none, none, V, a]
  let plain ← mkAppOptM ``CoreJS.Plain #[p.getArg! 0, p.getArg! 1]
  return if (← synthInstance? plain).isSome then none else some p

syntax (name := visibleConstructors) "visible_constructors " ident " by " tacticSeq : command

@[command_elab visibleConstructors] meta def elabVisibleConstructors : CommandElab := fun stx => do
  let `(visible_constructors $T by $tac) := stx | throwUnsupportedSyntax
  liftTermElabM do
    let .inductInfo info ← getConstInfo (← realizeGlobalConstNoOverloadWithInfo T) | throwError "not an inductive type"
    for ctor in info.ctors do
      let statement ← withLocalDecl `V .implicit (← mkArrow (.const ``Nat []) (mkSort .zero)) fun V => do
        forallTelescope (← inferType (.const ctor [])) fun args _ => do
          let left ← mkAppM ``CoreJS.Visible #[V, mkAppN (.const ctor []) args]
          let parts ← args.toList.filterMapM fun a => visible? V a
          mkForallFVars #[V] (← mkForallFVars args (← mkAppM ``Iff #[left, mkAndN parts]))
      let name := ctor ++ `visible
      let proof ← elabTermEnsuringType (← `(by intros; ($tac))) statement
      synthesizeSyntheticMVarsNoPostponing
      addDecl <| .thmDecl { name, levelParams := [], type := statement, value := ← instantiateMVars proof }
      for attr in [`simp, `grind] do
        let stx ← if attr == `simp then `(attr| simp) else `(attr| grind =)
        let attr ← elabAttr (← `(Parser.Term.attrInstance| $stx:attr))
        applyAttributes name #[attr]

end Walk

end
