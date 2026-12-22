module

public import EsmSplit.CoreJS.LinkedScheduleDifference
public import EsmSplit.CoreJS.Equivalence.SyntaxMatch
public import EsmSplit.CoreJS.Equivalence.UnitAgreement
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

private def compareUnit (position : Nat) (u v : LinkedUnit) (iu iv : ScopeIndex)
    (hu : iu.vars = u.env.vars) (hv : iv.vars = v.env.vars) :
    Except (Thunk LinkedScheduleDifference) (PLift (SameUnit u v)) := do
  let .isTrue tag := (inferInstance : Decidable (u.id = v.id))
    | throw (Thunk.mk fun _ => .unitOrder position u.id v.id)
  let some ⟨st⟩ := SyntaxMatch.stmtEq u.stmt v.stmt
    | throw (Thunk.mk fun _ => .statement position u.id)
  if receiver : isModuleReceiver u.env.this && isModuleReceiver v.env.this then
    if home : u.env.home == v.env.home then
      match names : u.stmt.free.find? (fun x => iu.map[x]? != iv.map[x]?) with
      | some x => throw (Thunk.mk fun _ => .scopeBinding position u.id x)
      | none =>
        have both : isModuleReceiver u.env.this = true ∧ isModuleReceiver v.env.this = true := by
          simpa only [Bool.and_eq_true] using receiver
        return ⟨tag, st, ⟨(isModuleReceiver_eq both.1).trans (isModuleReceiver_eq both.2).symm,
          beq_iff_eq.1 home, fun x hx => by
            rw [← hu, ← hv, ← iu.exact, ← iv.exact]
            exact Classical.byContradiction fun different =>
              List.find?_eq_none.mp names x hx (bne_iff_ne.mpr different)⟩⟩
    else throw (Thunk.mk fun _ => .homeObject position u.id)
  else throw (Thunk.mk fun _ => .receiver position u.id)

private def compareUnitsFrom (position : Nat) (cu cv : Option ScopeIndex) :
    (u v : List LinkedUnit) → Except (Thunk LinkedScheduleDifference) (PLift (SameUnits u v))
  | [], [] => .ok ⟨.nil⟩
  | x :: xs, y :: ys => do
    let ⟨iu, hu⟩ := ScopeIndex.of x.env.vars cu
    let ⟨iv, hv⟩ := ScopeIndex.of y.env.vars cv
    let head ← compareUnit position x y iu iv hu hv
    let tail ← compareUnitsFrom (position + 1) (some iu) (some iv) xs ys
    return ⟨.cons head.down tail.down⟩
  | xs, ys => .error (Thunk.mk fun _ => .unitCount (position + xs.length) (position + ys.length))

/-- One indexed walk proves agreement or identifies the first mismatch. Only a
diagnostic caller needs to count the remaining rows on a length mismatch. -/
def compareUnits (u v : List LinkedUnit) :
    Except (Thunk LinkedScheduleDifference) (PLift (SameUnits u v)) :=
  compareUnitsFrom 0 none none u v

def sameUnits? (u v : List LinkedUnit) : Option (PLift (SameUnits u v)) :=
  (compareUnits u v).toOption

def firstLinkedScheduleDifference (source candidate : List LinkedUnit) :
    Option LinkedScheduleDifference :=
  match compareUnits source candidate with
  | .ok _ => none
  | .error difference => some difference.get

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
      | some ⟨u, iu, hu⟩ => (compareUnit 0 u v iu iv hu hv).isOk
    unless matched do
      unmatched := unmatched.insert v.id
  return unmatched

end CoreJS.LinkedBehavior

end
