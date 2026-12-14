module

public import EsmSplit.CoreJS.AllocatingInitializer
public import EsmSplit.CoreJS.ReadyCompletion

@[expose] public section

/-! Object literals with distinct, fixed data keys compose checked allocating
initializers. Each value evaluation preserves the partially built record. -/

namespace CoreJS
namespace RecordInitializer

inductive Fields (promises : List HostPromise) : List PropDef → List String → Prop where
  | nil : Fields promises [] []
  | cons {text name value props names} : text.toString? = some name →
      AllocatingInitializer promises value → Fields promises props names →
      Fields promises (.init (.str text) value :: props) (name :: names)

private theorem readKey {w : World} {text : JSString} {name : String}
    (decoded : text.toString? = some name) (env : Env) (fuel : Nat) :
    (evalExpr (W := w) (fuel + 1) env (.str text) >>= toKey) = pure (.str name) := by
  change (pure (Val.str text) >>= toKey : M w PropertyKey) = _
  rw [pure_bind]
  funext s
  exact toKey_literal decoded s

private theorem evalCons {w : World} {text : JSString} {name : String}
    (decoded : text.toString? = some name) (env : Env) (fuel : Nat) (a : Addr)
    (value : Expr) (props : List PropDef) :
    evalProps (W := w) (fuel + 2) env a (.init (.str text) value :: props) =
      (evalExpr (fuel + 1) env value >>= fun v =>
        createData a (.str name) v >>= fun _ => evalProps (fuel + 1) env a props) := by
  conv =>
    lhs
    unfold evalProps
    dsimp only
  rw [← bind_assoc (evalExpr (fuel + 1) env (.str text)) toKey, readKey decoded, pure_bind]

theorem Fields.frames {w : World} {promises : List HostPromise} {props names}
    (fields : Fields promises props names) (hw : HostPromise.Worlds promises w)
    {r : Nat} (env : Env) (a : Addr) (owned : a.region = r) (fuel : Nat) :
    Local r (fun _ => False) (evalProps (W := w) fuel env a props) := by
  induction fields generalizing fuel with
  | nil =>
    cases fuel
    · exact local_outOfFuel
    · exact local_pure ()
  | cons decoded value _ ih =>
    match fuel with
    | 0 | 1 => exact local_outOfFuel
    | fuel + 2 =>
      rw [evalCons decoded]
      exact (value.frames w hw r _ env).bind' fun v =>
        (local_defineOwn owned _ (dataDesc v)).bind' fun _ => ih _

theorem Fields.completes {promises : List HostPromise} {props names}
    (fields : Fields promises props names) (unique : names.Nodup) :
    ∃ bound, ∀ w, HostPromise.Worlds promises w → ∀ env a fuel, bound ≤ fuel →
      ∀ (base s : State w), Sized s →
      base.objAt a = none → Extends base s → Fresh s a names →
      ∃ t, evalProps fuel env a props s = .ok () t ∧ Sized t ∧ Extends base t := by
  induction fields with
  | nil =>
    refine ⟨1, ?_⟩
    intro w hw env a fuel enough base s sized _ keep _
    cases fuel with
    | zero => omega
    | succ _ => exact ⟨s, rfl, sized, keep⟩
  | @cons _ name _ _ _ decoded value _ ih =>
    obtain ⟨valueBound, completes⟩ := value.completes
    obtain ⟨restBound, rest⟩ := ih (List.nodup_cons.mp unique).2
    refine ⟨max (valueBound + 2) (restBound + 1), ?_⟩
    intro w hw env a fuel enough base s sized absent keep fresh
    have enoughValue := Nat.le_trans (Nat.le_max_left (valueBound + 2) (restBound + 1)) enough
    have enoughRest := Nat.le_trans (Nat.le_max_right (valueBound + 2) (restBound + 1)) enough
    obtain ⟨n, rfl⟩ : ∃ n, fuel = n + 2 := ⟨fuel - 2, by omega⟩
    obtain ⟨v, s1, evalValue, sized1, keep1⟩ := completes w hw (n + 1) env s (by omega) sized
    obtain ⟨o, atObj, opened⟩ := fresh
    obtain ⟨s2, wrote, sized2, _, _, fresh2⟩ := createData_fresh (v := v)
      ⟨o, keep1.objs _ _ atObj, opened⟩
      (List.nodup_cons.mp unique).1 sized1
    have afterWrite := defineOwn_keeps a (.str name) (dataDesc v) (keep.trans keep1) absent
    change (createData a (.str name) v s1).Keeps base at afterWrite
    rw [wrote] at afterWrite
    obtain ⟨t, run, sizedT, extendsT⟩ := rest w hw env a (n + 1) (by omega) base s2 sized2
      absent afterWrite fresh2
    refine ⟨t, ?_, sizedT, extendsT⟩
    simp only [evalCons decoded, M.bind_apply, evalValue, wrote, run]

def fields? {promises : List HostPromise}
    (checkValue : ∀ e, Option (PLift (AllocatingInitializer promises e))) :
    (props : List PropDef) → Option ((names : List String) ×' Fields promises props names)
  | [] => some ⟨[], .nil⟩
  | .init (.str text) value :: props =>
    match decoded : text.toString? with
    | some name => do
      let ⟨valueProof⟩ ← checkValue value
      let ⟨names, rest⟩ ← fields? checkValue props
      return ⟨name :: names, .cons decoded valueProof rest⟩
    | none => none
  | _ => none

def check {promises : List HostPromise}
    (checkValue : ∀ e, Option (PLift (AllocatingInitializer promises e))) (props : List PropDef) :
    Option (PLift (AllocatingInitializer promises (.obj props))) := do
  let ⟨names, fields⟩ ← fields? checkValue props
  if unique : names.Nodup then
    return ⟨by
      constructor
      · intro w hw r fuel env
        cases fuel with
        | zero => exact local_outOfFuel
        | succ fuel =>
          unfold evalExpr
          refine (local_alloc _).bind fun a ⟨_, _, region, allocated⟩ => ?_
          exact (fields.frames hw env a ((alloc_region allocated).trans region) fuel).bind' fun _ =>
            local_pure (Val.obj a)
      · obtain ⟨bound, complete⟩ := fields.completes unique
        refine ⟨bound + 1, ?_⟩
        intro w hw fuel env s enough sized
        obtain ⟨n, rfl⟩ : ∃ n, fuel = n + 1 := ⟨fuel - 1, by omega⟩
        obtain ⟨a, s1, allocated, sized1, _⟩ :=
          total_alloc (W := w) { proto := some objectProto, props := [] } s sized
        have fresh : Fresh s1 a names :=
          ⟨_, alloc_objAt allocated, rfl, rfl, rfl, rfl, alloc_region allocated ▸ sized.2.2, fun _ _ => rfl⟩
        obtain ⟨t, run, sizedT, kept⟩ := complete w hw env a n (by omega) s s1 sized1
          (alloc_ok allocated).1 (alloc_ok allocated).2 fresh
        refine ⟨Val.obj a, t, ?_, sizedT, kept⟩
        simp only [evalExpr, M.bind_apply, allocated, run]
        rfl⟩
  else none

end RecordInitializer
end CoreJS
