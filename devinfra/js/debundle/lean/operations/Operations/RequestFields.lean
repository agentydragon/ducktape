module

public import Lean.Data.Json

public section

namespace EsmSplit.Approaches.Operations.RequestFields

open Lean (Json)

/-- Validate a closed record before reading its optional fields. Maps such as
a declaration of module imports have application-defined keys instead. -/
def checkFields (kind path : String) (fields : List String) (json : Json) : Except String Unit := do
  let obj ← json.getObj?.mapError fun error => s!"{path}: {error}"
  for (key, _) in obj.toList do
    unless fields.contains key do throw s!"unknown {kind} field {path}.{key}"

/-- Only omission selects the default. A present value, including null, must decode. -/
def optionalField (path : String) (json : Json) (key : String)
    (decode : Json → Except String α) : Except String (Option α) := do
  let some value := (← json.getObj?).get? key | return none
  (some <$> decode value).mapError fun error => s!"{path}.{key}: {error}"

end EsmSplit.Approaches.Operations.RequestFields

end
