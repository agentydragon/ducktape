module

public import CoreJS.HostContract.Premises
public import CoreJS.Runtime.Coercion

public section

/-! Synchronous Storage methods for explicitly supplied Window storage areas.
An omitted area leaves its contents unknown. Named properties, quota, access
exceptions, and storage events are outside this model. -/

namespace CoreJS.WindowStorage

abbrev Area := List (JSString × JSString)

structure State where
  localStorage : Option Area := none
  sessionStorage : Option Area := none

private def owners : List String := ["localStorage", "sessionStorage"]

private def methods : List String := ["getItem", "setItem", "removeItem"]

private def identity (method : String) : String := s!"Storage.prototype.{method}"

/-- A Window exposing both storage objects and their shared method identities. -/
def premises : HostPremises where
  typeofBindings := HostPremises.types .object owners
  typeofIdentities := HostPremises.types .object (owners.map HostIdentity.embedder) ++
    HostPremises.types .function (methods.map fun m => HostIdentity.embedder (identity m))
  refs := owners.flatMap fun owner =>
    [(.binding owner, .identity (.embedder owner)), (.property (.embedder "window") owner, .identity (.embedder owner))] ++
      (methods.map fun method => (.property (.embedder owner) method, .identity (.embedder (identity method))))

def objectIdentity (name : String) : Option HostObjectIdentity := do
  guard (owners.contains name || methods.any fun method => identity method == name)
  return { identity := .embedder name }

private def asString (value : WVal) : Option JSString :=
  match value with
  | .prim p => (toStr p.val).toOption
  | _ => none

/-- Handle Storage calls in a host conversation. Other requests belong to the
surrounding world. -/
def talk (message : Told) (state : State) : Option (Request × State) := do
  let .host (.embedder name) receiver args construct := message | none
  let method ← methods.find? fun method => identity method == name
  if construct then
    return (.throw (.error .type "Storage methods are not constructors"), state)
  let .host (.embedder owner) := receiver | return (.throw (.error .type "incompatible Storage receiver"), state)
  unless owners.contains owner do
    return (.unknown "unsupported Storage receiver", state)
  let isLocal := owner == "localStorage"
  let area := if isLocal then state.localStorage else state.sessionStorage
  let some entries := area | return (.unknown "Storage call requires an explicit initial area", state)
  let key :: args := args | return (.throw (.error .type "missing Storage key"), state)
  let some key := asString key | return (.unknown "Storage key needs a modeled DOMString conversion", state)
  if method == "getItem" then
    return (.done (.prim ((entries.lookup key).map Primitive.str |>.getD .null)), state)
  let put := fun next => if isLocal then {state with localStorage := some next}
    else {state with sessionStorage := some next}
  if method == "removeItem" then
    return (.done (.prim .undef), put (entries.filter (·.1 != key)))
  let value :: _ := args | return (.throw (.error .type "missing Storage value"), state)
  let some value := asString value | return (.unknown "Storage value needs a modeled DOMString conversion", state)
  let next := if (entries.lookup key).isSome then
    entries.map fun pair => if pair.1 == key then (key, value) else pair
    else entries ++ [(key, value)]
  return (.done (.prim .undef), put next)

end CoreJS.WindowStorage

end
