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

/-- Source writes cannot justify a stable property snapshot. Track direct bindings
and aliases by linked cell, independently of their spelling in different modules. -/
def writtenReads (promises : List HostPromise) (units : List LinkedUnit) : List HostRef := Id.run do
  let refs := (HostPromise.premisesFor promises).refs
  if refs.isEmpty then return []
  let mut aliases : Std.HashMap Addr String := {}
  let mut written : List HostRef := []
  for u in units do
    let receiver (base : Expr) : Option String := do
      match base with
      | .prim (.globalRef name) [] =>
        let .identity id ← refs.lookup (.binding name) | none
        return id
      | .var name => aliases.get? (← u.env.vars.lookup name)
      | _ => none
    let some e := (match u.stmt with
      | .expr e | .decl _ _ e => some e
      | _ => none) | continue
    if let .decl _ name _ := u.stmt then
      if let some id := receiver e then
        if let some cell := u.env.vars.lookup name then aliases := aliases.insert cell id
    if let some (base, key) := propertyMutation? e then
      if let some id := receiver base then
        let known := match key with | .str text => text.toString? | _ => none
        for (r, _) in refs do
          if let .property owner k := r then
            if owner == id && known.all (· == k) then written := written.insert r
  return written

end CoreJS.LinkedBehavior

end
