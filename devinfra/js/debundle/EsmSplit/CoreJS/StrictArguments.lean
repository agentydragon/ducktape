module

public import EsmSplit.CoreJS.Footprint.Frame
public import EsmSplit.CoreJS.Runtime.FunctionOps

public section

namespace CoreJS

/-- Even an ordinary replica with the very same prototype and descriptors
lacks the [[ParameterMap]] slot of CreateUnmappedArgumentsObject. -/
theorem strictArgumentsObject_separation (vs : List Val) :
    let args := strictArgumentsObject vs
    let copy : Obj := { proto := args.proto, props := args.props }
    args.propertySnapshot = copy.propertySnapshot ∧ args.proto = copy.proto ∧
    args.strictArguments = true ∧ copy.strictArguments = false ∧ args ≠ copy := by
  refine ⟨rfl, rfl, rfl, rfl, ?_⟩
  intro eq
  have bad : true = false := congrArg Obj.strictArguments eq
  contradiction

variable {W : World}

/-- The allocated object at the address used by the arguments binding
has the slot and uses ordinary, not array or integer-indexed, properties. -/
theorem strictArguments_alloc {s t : State W} {a : Addr} {vs : List Val}
    (h : alloc (strictArgumentsObject vs) s = .ok a t) :
    s.objAt a = none ∧ ∃ o, t.objAt a = some o ∧ o.strictArguments = true ∧
      o.array = false ∧ o.integerView = none ∧ o.proxy = none ∧
      ∀ key, ownIndexWrite o key = some none := by
  exact ⟨(alloc_ok h).1, _, alloc_objAt h, rfl, rfl, rfl, rfl, fun _ => rfl⟩

/-- Any successful kind-preserving write leaves the brand visible through
every existing address: aliases see the new object, other objects are framed. -/
theorem writeObj_strictArguments {s t : State W} {a : Addr} {f : Obj → Obj}
    (same : ∀ o, (f o).kind = o.kind) (ok : writeObj a f s = .ok () t)
    {b : Addr} {o : Obj} (found : s.objAt b = some o) :
    (t.objAt b).map Obj.strictArguments = some o.strictArguments := by
  have h := (writeObj_ok ok).2
  by_cases atTarget : b = a
  · subst b
    rw [modifyObj_self found h]
    simp only [Option.map_some, Obj.strictArguments, Obj.withWrite_kind, same]
  · cases h
    rw [objAt_modify _ _ _ _ atTarget, found]
    rfl

/-- The transformations passed to writeObj by ordinary definition (including
property copying), deletion, prototype replacement and freeze all satisfy the
kind-preservation premise, even when the new properties come from another object. -/
theorem ordinaryWrites_keepKind (o : Obj) (props : List (PropertyKey × Property))
    (key : PropertyKey) (parent : Option Addr) :
    ({ o with props := props } : Obj).kind = o.kind ∧
    ({ o with props := o.props.filter (·.1 != key) } : Obj).kind = o.kind ∧
    ({ o with proto := parent } : Obj).kind = o.kind ∧
    o.freeze.kind = o.kind := by
  exact ⟨rfl, rfl, rfl, rfl⟩

end CoreJS

end
