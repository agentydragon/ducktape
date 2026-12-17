module

public import EsmSplit.CoreJS.LinkedPivot
public import EsmSplit.CoreJS.EvalFrame
public import EsmSplit.CoreJS.HostPromise
public import EsmSplit.CoreJS.IntrinsicInitializer
public import EsmSplit.CoreJS.StringInitializer
public import EsmSplit.CoreJS.LinkedPivotStructure

public section

/-! Compare linked units and check the frame conditions
for moving one allocating unit earlier. The evaluator supplies the generic
framing theorem separately. -/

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

/-- A closed string expression reads no lexical or host state. Host reads need
the selected descriptor's own proof. Both feed the same declaration step. -/
def pureInitializer? (promises : List HostPromise) (e : Expr) :
    Option
      (PLift
        ((∀ w,
          HostPromise.Worlds promises w →
            ∀ fuel env,
              (evalExpr fuel env e : M w Val) = outOfFuel ∨
                ∃ v, evalExpr (W := w) fuel env e = pure v) ∧
          ∃ bound, ∀ w, HostPromise.Worlds promises w → ∀ fuel env, bound ≤ fuel →
            ∃ v, evalExpr (W := w) fuel env e = pure v)) :=
  do
  if padded : e.padded = true then
    return ⟨⟨by
        intro w _ fuel env
        rcases evalExpr_padded (W := w) fuel env e padded with ⟨_, run⟩ | done
        · exact Or.inl run
        · exact Or.inr done,
      e.paddingDepth, by
        intro w _ fuel env enough
        rcases evalExpr_padded (W := w) fuel env e padded with ⟨small, _⟩ | done
        · omega
        · exact done⟩⟩
  if let some a := stringInitializer? (fun _ => none) e then
    return ⟨⟨fun w _ => a.closed w, a.depth, fun w _ fuel env hf => ⟨.str a.text, funext fun s => by
      have run := a.run env s (fun _ _ h => by contradiction) fuel
      simp only [hf, ite_true] at run
      exact run⟩⟩⟩
  (HostPromise.intrinsics promises).attach.findSome? fun ⟨d, hd⟩ => do
      let ⟨evaluate⟩ ← d.evalValue? e
      return ⟨⟨fun w hw => evaluate.1 w (HostPromise.intrinsics_worlds hw d hd), 4,
        fun w hw => evaluate.2 w (HostPromise.intrinsics_worlds hw d hd)⟩⟩

/-- A pure initializer or one that allocates only in its running region under
the selected host promises. -/
def localInitializer? (promises : List HostPromise) (e : Expr) :
    Option
      (PLift
        (∀ w, HostPromise.Worlds promises w → ∀ r fuel env,
          Local r (fun _ => False) (evalExpr (W := w) fuel env e))) :=
  match pureInitializer? promises e with
  | some ⟨evaluate⟩ =>
    some ⟨fun w hw _ fuel env => by
      rcases evaluate.1 w hw fuel env with exhausted | ⟨x, value⟩
      · rw [exhausted]; exact local_outOfFuel
      · rw [value]; exact local_pure _⟩
  | none =>
    (AllocatingInitializer.check promises e).map fun ⟨evaluate⟩ => ⟨evaluate.frames⟩

/-- Existing local evaluations need no host observations. An opted-in
descriptor can also prove an actual Number read independent of host state. -/
def checkedLocal? (promises : List HostPromise) (pivot : LinkedUnit) :
    Option (PLift (PivotLocalFor promises pivot)) := do
  if h : localPivotOk pivot = true then
    return ⟨fun _ _ => localPivotOk_sound h⟩
  match hp : pivot with
  | (id, .decl kind name e, env) =>
    let ⟨owned⟩ ←
      if h : inRegion (id + 1) env name = true then
        some (PLift.up h)
      else
        none
    let ⟨evaluate⟩ ← localInitializer? promises e
    return ⟨by
        rw [hp]
        intro w hw fuel
        have hx (c : Addr) (h : env.vars.lookup name = some c) : c.region = id + 1 :=
          inRegion_owns owned h
        cases fuel with
        | zero => exact local_outOfFuel
        | succ
          n =>
          have expr : Local (id + 1) (fun _ => False) (evalExpr n env e : M w Val) :=
            evaluate w hw (id + 1) n env
          change
            Local (id + 1) (fun _ => False) (execStmt (n + 1) env (.decl kind name e) : M w Flow)
          cases kind <;> unfold execStmt
          case var => exact expr.bind' fun v => (local_writeVar hx v).bind' fun _ => local_pure _
          all_goals exact expr.bind' fun v => (local_initVar hx v).bind' fun _ => local_pure _⟩
  | _ =>
    none

end CoreJS.LinkedBehavior
