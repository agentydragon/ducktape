module

public import EsmSplit.CoreJS.Host.HostPromise
public import EsmSplit.CoreJS.Modules.ProgramLink

public section

namespace CoreJS.LinkedBehavior

/-- A top-level property store or deletion has an explicit receiver. Computed keys
can overwrite any property for that receiver. -/
private def propertyMutation? : Expr → Option (Expr × Expr)
  | .assign (.member base key) _ | .assignOp (.member base key) _ _
  | .assignLogical (.member base key) _ _ | .update (.member base key) _ _
  | .delete base key => some (base, key)
  | _ => none

/-- A frame for implicit protocol reads may not know the receiver's
identity. A computed key can replace any descriptor, including a symbol.
This screens explicit writes; it does not certify an arbitrary call. -/
def mayStoreKey (key : String) (u : LinkedUnit) : Bool := Id.run do
  let e ← match u.stmt with
    | .expr e | .decl _ _ e => pure e
    | _ => return false
  let some (_, k) := propertyMutation? e | return false
  match k with
  | .str text => return text.toString?.all (· == key)
  | _ => return true

/-- A missing key denotes a computed access, which can select any key.
Receivers name possible realm bindings, not the local alias spelling. -/
structure PropertyAccess where
  receivers : List String
  key : Option String

structure HostEvent where
  unit : LinkedUnit
  capture : Option PropertyAccess
  mutation : Option PropertyAccess

/-- Observe accesses before updating the destination. Keep all possible
receivers through reassignment and opaque calls: a later copy may still
denote the original object. The schedule checker treats unclassified
effects as barriers independently of explicit descriptor mutations. -/
def hostEvents (units : List LinkedUnit) : Array HostEvent := Id.run do
  let mut aliases : Std.HashMap Addr (List String) := {}
  let mut events := #[]
  for u in units do
    let receiver (e : Expr) := match e with
      | .prim (.globalRef name) [] => [name]
      | .var name => ((u.env.vars.lookup name).bind fun c => aliases[c]?).getD []
      | _ => []
    let access (base key : Expr) : PropertyAccess :=
      ⟨receiver base, match key with | .str text => text.toString? | _ => none⟩
    let rhs := match u.stmt with
      | .expr e | .decl _ _ e => some e
      | _ => none
    let capture := match u.stmt with
      | .decl _ _ (.get base key) => some (access base key)
      | _ => none
    let mutation := (rhs.bind propertyMutation?).map fun (base,key) => access base key
    events := events.push ⟨u, capture, mutation⟩
    let some (name, value) := (match u.stmt with
      | .decl _ name e | .expr (.assign (.var name) e) => some (name,e)
      | _ => none) | continue
    if let some cell := u.env.vars.lookup name then
      for globalName in receiver value do
        aliases := aliases.insert cell ((aliases.getD cell []).insert globalName)
  return events

/-- Restrict a row's snapshot to writes that can precede it. A missing
occurrence conservatively includes the entire schedule. -/
def writtenBefore (promises : List HostPromise) (units : List LinkedUnit) (stop : Nat) :
    List HostRef := Id.run do
  let refs := (HostPromise.premisesFor promises).refs
  if refs.isEmpty then return []
  let mut written : List HostRef := []
  for event in hostEvents units do
    if event.unit.id == stop then break
    let some store := event.mutation | continue
    for name in store.receivers do
      let some (.identity id) := refs.lookup (.binding name) | continue
      for (r, _) in refs do
        if let .property owner k := r then
          if owner == id && store.key.all (· == k) then written := written.insert r
  return written

end CoreJS.LinkedBehavior

end
