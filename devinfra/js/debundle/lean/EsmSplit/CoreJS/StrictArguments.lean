module

public import EsmSplit.CoreJS.Eval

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

end CoreJS

end
