module

public import EsmSplit.CoreJS.EvalFrame
public import EsmSplit.CoreJS.HostPromise
public import EsmSplit.CoreJS.IntrinsicInitializer
public import EsmSplit.CoreJS.LinkedPivotStructure
public import EsmSplit.CoreJS.LocalPivotShape
public import EsmSplit.CoreJS.StringInitializer
import EsmSplit.CoreJS.StableIntrinsic

public section

/-! Interpret the structural pivot checks for the evaluator and admit additional
initializers under their host promises. -/

namespace CoreJS.LinkedBehavior

theorem localPivotOk_sound {W : World} {pivot : LinkedUnit} (ok : localPivotOk pivot = true)
    (fuel : Nat) :
    Local (pivot.id + 1) (fun _ => False) (execStmt fuel pivot.env pivot.stmt : M W Flow) := by
  obtain ⟨id, stmt, env⟩ := pivot
  cases stmt
  case decl kind name
    initial =>
    obtain ⟨alloc, write, reads⟩ := localPivotOk_decl ok
    exact decl_local alloc fuel env kind name
      (fun x known c found => Or.inr (reads x known c found)) write
  case «opaque» code decls funs free action =>
    cases action with
    | world => contradiction
    | closures fns =>
      simp only [localPivotOk] at ok
      apply closures_local
      intro name hn c found
      obtain ⟨decl, member, rfl⟩ := List.mem_map.mp hn
      exact inRegion_owns (List.all_eq_true.mp ok _ member) found
  all_goals contradiction

abbrev PivotLocal (w : World) (n : Nat) (u : LinkedUnit) :=
  Local (u.id + 1) (fun _ => False) (execStmt n u.env u.stmt : M w Flow)

abbrev PivotLocalFor (promises : List HostPromise) (u : LinkedUnit) :=
  ∀ w, HostPromise.Worlds promises w → ∀ n, PivotLocal w n u

abbrev PureInitializer (promises : List HostPromise) (e : Expr) : Prop :=
  (∀ w, HostPromise.Worlds promises w → ∀ fuel env,
    (evalExpr fuel env e : M w Val) = outOfFuel ∨ ∃ v, evalExpr (W := w) fuel env e = pure v) ∧
  ∃ bound, ∀ w, HostPromise.Worlds promises w → ∀ fuel env, bound ≤ fuel →
    ∃ v, evalExpr (W := w) fuel env e = pure v

theorem PureShape.evaluate {promises e} (shape : PureShape promises e) : PureInitializer promises e := by
  cases shape with
  | padded padded =>
    exact ⟨by
        intro w _ fuel env
        rcases evalExpr_padded (W := w) fuel env e padded with ⟨_, run⟩ | done
        · exact Or.inl run
        · exact Or.inr done,
      e.paddingDepth, by
        intro w _ fuel env enough
        rcases evalExpr_padded (W := w) fuel env e padded with ⟨small, _⟩ | done
        · omega
        · exact done⟩
  | string shape =>
    let a := shape.interpret
    exact ⟨fun w _ => a.closed w, a.depth, fun w _ fuel env hf => ⟨.str a.text, funext fun s => by
      have run := a.run env s (fun _ _ h => by contradiction) fuel
      simp only [hf, ite_true] at run
      exact run⟩⟩
  | intrinsic d hd shape =>
    have evaluate := shape.evaluate
    exact ⟨fun w hw => evaluate.1 w (HostPromise.intrinsics_worlds hw d hd), 4,
      fun w hw => evaluate.2 w (HostPromise.intrinsics_worlds hw d hd)⟩

def pureInitializer? (promises : List HostPromise) (e : Expr) : Option (PLift (PureInitializer promises e)) :=
  (pureShape? promises e).map fun ⟨shape⟩ => ⟨shape.evaluate⟩

theorem LocalPivotShape.localFor {ps u} (shape : LocalPivotShape ps u) : PivotLocalFor ps u := by
  cases shape with
  | structural ok => exact fun _ _ => localPivotOk_sound ok
  | @decl id kind name e env owned rhs =>
    intro w hw fuel
    have hx (c : Addr) (h : env.vars.lookup name = some c) : c.region = id + 1 := inRegion_owns owned h
    cases fuel with
    | zero => exact local_outOfFuel
    | succ n =>
      have expr : Local (id + 1) (fun _ => False) (evalExpr n env e : M w Val) := by
        rcases rhs with pureShape | allocation
        · rcases pureShape.evaluate.1 w hw n env with exhausted | ⟨x, value⟩
          · rw [exhausted]; exact local_outOfFuel
          · rw [value]; exact local_pure _
        · exact (AllocatingInitializer.ofShape allocation).frames w hw _ n env
      change Local (id + 1) (fun _ => False) (execStmt (n + 1) env (.decl kind name e) : M w Flow)
      cases kind <;> unfold execStmt
      case var => exact expr.bind' fun v => (local_writeVar hx v).bind' fun _ => local_pure _
      all_goals exact expr.bind' fun v => (local_initVar hx v).bind' fun _ => local_pure _

def checkedLocal? (promises : List HostPromise) (pivot : LinkedUnit) : Option (PLift (PivotLocalFor promises pivot)) :=
  (localPivotShape? promises pivot).map fun ⟨shape⟩ => ⟨shape.localFor⟩

/-- Nomination and the locality checker cannot disagree about the local arm.
The additional run-ahead arms still need their own linked-site checks. -/
theorem checkedLocal?_isSome (ps : List HostPromise) (u : LinkedUnit) :
    (checkedLocal? ps u).isSome = (localPivotShape? ps u).isSome := by
  simp [checkedLocal?]

end CoreJS.LinkedBehavior
