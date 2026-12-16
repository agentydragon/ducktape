module

public import EsmSplit.CoreJS.SyntaxMatch
public import EsmSplit.CoreJS.UnitAgreement
public import Std.Data.HashSet

public section

/-! Check agreement using the scope indices of the two schedules. The ordered
check and the search for unmatched units use the same per-unit comparison. -/

namespace CoreJS.LinkedBehavior

def isModuleReceiver : Val → Bool
  | .undef => true
  | _ => false

private theorem isModuleReceiver_eq {v : Val} (h : isModuleReceiver v = true) : v = .undef := by
  cases v <;>
    first
    | rfl
    | contradiction

private def sameUnit? (u v : LinkedUnit) (iu iv : ScopeIndex) (hu : iu.vars = u.env.vars)
    (hv : iv.vars = v.env.vars) : Option (PLift (SameUnit u v)) := do
  let tag ←
    if h : u.id = v.id then
      some (PLift.up h)
    else
      none
  let st ← SyntaxMatch.stmtEq u.stmt v.stmt
  let receiver ←
    if h : isModuleReceiver u.env.this && isModuleReceiver v.env.this then
      have both : isModuleReceiver u.env.this = true ∧ isModuleReceiver v.env.this = true := by
        simpa only [Bool.and_eq_true] using h
      some (PLift.up ((isModuleReceiver_eq both.1).trans (isModuleReceiver_eq both.2).symm))
    else
      none
  let home ←
    if h : u.env.home == v.env.home then
      some (PLift.up (beq_iff_eq.1 h))
    else
      none
  if names : u.stmt.free.all (fun x => iu.map[x]? == iv.map[x]?) then
    return ⟨tag.down, st.down, ⟨receiver.down, home.down, fun x hx => by
      rw [← hu, ← hv, ← iu.exact, ← iv.exact]
      exact beq_iff_eq.1 (List.all_eq_true.mp names x hx)⟩⟩
  else
    none

private def sameUnitsFrom (cu cv : Option ScopeIndex) :
    (u v : List LinkedUnit) → Option (PLift (SameUnits u v))
  | [], [] => some ⟨.nil⟩
  | x :: xs, y :: ys => do
    let ⟨iu, hu⟩ := ScopeIndex.of x.env.vars cu
    let ⟨iv, hv⟩ := ScopeIndex.of y.env.vars cv
    let head ← sameUnit? x y iu iv hu hv
    let tail ← sameUnitsFrom (some iu) (some iv) xs ys
    return ⟨.cons head.down tail.down⟩
  | _, _ => none

def sameUnits? (u v : List LinkedUnit) : Option (PLift (SameUnits u v)) :=
  sameUnitsFrom none none u v

/-- Compare proposals by their original graph-unit identities. Cache the
scope indices in each schedule's own order, where module units share them. -/
def unmatchedUnitIds (source candidate : List LinkedUnit) : Std.HashSet Nat := Id.run do
  let mut byId : Std.HashMap Nat (Σ u : LinkedUnit, { i : ScopeIndex // i.vars = u.env.vars }) := {}
  let mut prev : Option ScopeIndex := none
  for u in source do
    let ⟨i, exactScope⟩ := ScopeIndex.of u.env.vars prev
    byId := byId.insert u.id ⟨u, i, exactScope⟩
    prev := some i
  let mut unmatched : Std.HashSet Nat := {}
  prev := none
  for v in candidate do
    let ⟨iv, hv⟩ := ScopeIndex.of v.env.vars prev
    prev := some iv
    let matched := match byId[v.id]? with
      | none => false
      | some ⟨u, iu, hu⟩ => (sameUnit? u v iu iv hu hv).isSome
    unless matched do
      unmatched := unmatched.insert v.id
  return unmatched

end CoreJS.LinkedBehavior

end
