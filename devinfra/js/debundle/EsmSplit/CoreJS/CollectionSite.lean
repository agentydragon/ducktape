module

public import EsmSplit.CoreJS.Modules.ProgramLink
public import EsmSplit.CoreJS.Runtime.ECMAScript.Collections.Intrinsics

public section

namespace CoreJS.CollectionKind

/-- Inspect the live host read at this site before executing a direct empty
collection declaration. A recognized constructor with no witness is an
error, even when an effectful getter would return the original identity. -/
@[expose] def checkSite {w : World}
    (native? : (k : CollectionKind) → (t : w.σ) → Option
      (PLift (w.hostRef (.binding k.global) t = some (.identity k.identity, t))))
    (u : LinkedUnit) (s : State w) : Except String (Option (Nat × String)) := do
  if let .decl _ _ (.new (.prim (.globalRef binding) []) []) := u.stmt then
    if let some k := all.find? (fun k => binding == k.global) then
      let some _ := native? k s.world.state |
        throw s!"unit {u.id}: cannot discharge the native {binding} lookup at this site"
      return some (u.id, binding)
  return none

end CoreJS.CollectionKind

end
