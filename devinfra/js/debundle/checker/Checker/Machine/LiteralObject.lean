module

import Std.Data.HashSet.Lemmas
public import Checker.Machine.LiteralBudget

public section

namespace Debundle.Checker.MachineLiteralObject

open CoreJS CoreJS.Machine

variable {w : World} {s t : State w} {a : Addr}

private theorem updateLast (row : Array Obj) (o : Obj) (f : Obj → Obj) :
    (row.push o).modify row.size f = row.push (f o) := by
  refine Array.ext_getElem? fun i => ?_
  rw [Array.getElem?_modify]
  by_cases eq : i = row.size
  · subst i; simp
  simp [Array.getElem?_push, eq, Ne.symm eq]

/-- Modifying the object just pushed into the current region has the
same result as allocating its final contents at the same address. -/
private theorem splitAlloc (o : Obj) (f : Obj → Obj) (made : alloc (f o) s = .ok a t) :
    ∃ u, alloc o s = .ok a u ∧ modifyObj a f u = .ok () t := by
  unfold alloc at made ⊢
  cases row : s.heap[s.region]? with
  | none => rw [row] at made; cases made
  | some objs =>
    rw [row] at made
    cases made
    refine ⟨_,rfl,?_⟩
    have inside : s.region < s.heap.size := by
      apply Nat.lt_of_not_ge
      intro h
      rw [Array.getElem?_eq_none h] at row
      cases row
    simp [modifyObj, modify_eq_set! _ _ _ #[], inside, updateLast,
      Array.set!, Array.setIfInBounds_setIfInBounds]

abbrev Properties := List (PropertyKey × Property)

@[expose] def ordinary (props : Properties) : Obj := { proto := some objectProto, props }

def entry (key : String) (v : Val) : PropertyKey × Property := (.str key,.data v true true true)

/-- On a fresh ordinary object a new key appends its data descriptor.
No earlier key changes position and no root write guard can fire. -/
theorem splitField {props : Properties} {key : String} {v : Val}
    (privateRegion : a.region ≠ 0) (fresh : ∀ p ∈ props, p.1 ≠ .str key)
    (made : alloc (ordinary (props ++ [entry key v])) s = .ok a t) :
    ∃ u, alloc (ordinary props) s = .ok a u ∧ createData a (.str key) v u = .ok () t := by
  have absent : props.lookup (.str key) = none := by
    apply List.lookup_eq_none_iff.mpr
    intro p h
    simpa using Ne.symm (fresh p h)
  have missing : props.any (·.1 == PropertyKey.str key) = false := by
    simpa [List.any_eq_false] using fresh
  let f := fun o : Obj => { o with props := setOwn o.props (.str key) (.data v true true true) }
  have appended : Obj.withWrite f (ordinary props) = ordinary (props ++ [entry key v]) := by
    simp [Obj.withWrite, f, ordinary, setOwn, missing, entry]
  rw [← appended] at made
  obtain ⟨u,allocated,put⟩ := splitAlloc _ _ made
  refine ⟨u,allocated,?_⟩
  have get : getNonProxyObj a u = .ok (ordinary props) u := by
    rw [getNonProxyObj,alloc_objAt allocated]
    rfl
  simp only [createData, defineOwn, defineOwnWith, M.bind_apply, get, ordinary, absent]
  rw [← writeObj_of_region privateRegion] at put
  exact put

/-- The hash set covers the names of fields already evaluated. It
allows each step to prove freshness without reading the growing object. -/
@[expose] def Covers (seen : Std.HashSet String) (props : Properties) : Prop :=
  ∀ p ∈ props, ∀ key, p.1 = .str key → key ∈ seen

/-- The batch certificate retains the actual writes, including their order
and cost. The continuation after the last field belongs to the caller. -/
inductive Writes (a : Addr) : State w → List PropDef → State w → Nat → Prop where
  | nil {s : State w} : Writes a s [] s 0
  | init {s mid t : State w} {text : JSString} {key : String} {e : Expr} {ps : List PropDef} {cost : Nat}
      (decoded : text.toString? = some key) (rhs : MachineLiteralBudget.Plain e)
      (made : createData a (.str key) rhs.value s = .ok () mid)
      (tail : Writes a mid ps t cost) : Writes a s (.init (.str text) e :: ps) t (rhs.cost+5+cost)

structure Fields (seen : Std.HashSet String) (ps : List PropDef) where
  props : Properties
  cost : Nat
  build : ∀ {w} {s t : State w} {a : Addr} (pre : Properties), Covers seen pre → a.region ≠ 0 →
    alloc (ordinary (pre ++ props)) s = .ok a t →
    ∃ u, alloc (ordinary pre) s = .ok a u ∧ Writes a u ps t cost

def check? (probe : State World.probe) (seen : Std.HashSet String) :
    (ps : List PropDef) → Option (Fields seen ps)
  | [] => some ⟨[],0,by
      intro w s t a pre _ _ made
      rw [List.append_nil] at made
      exact ⟨_,made,.nil⟩⟩
  | .init (.str text) e :: ps => do
    let ⟨key,decoded⟩ ← text.toString?.attach
    let .isTrue fresh := (inferInstance : Decidable (key ∉ seen)) | none
    let rhs ← MachineLiteralBudget.plain? probe e
    let tail ← check? probe (seen.insert key) ps
    return ⟨entry key rhs.value :: tail.props,rhs.cost+5+tail.cost,by
      intro w s t a pre covers privateRegion made
      have next : Covers (seen.insert key) (pre ++ [entry key rhs.value]) := by
        intro p h name eq
        rw [Std.HashSet.mem_insert]
        rcases List.mem_append.mp h with old | added
        · exact .inr (covers p old name eq)
        rw [List.mem_singleton] at added
        subst p
        exact .inl (by simpa [entry] using eq)
      rw [← List.singleton_append, ← List.append_assoc] at made
      obtain ⟨mid,allocated,rest⟩ := tail.build _ next privateRegion made
      obtain ⟨u,start,put⟩ := splitField privateRegion
        (fun p h eq => fresh (covers p h key eq)) allocated
      exact ⟨u,start,.init decoded rhs put rest⟩⟩
  | _ => none

end Debundle.Checker.MachineLiteralObject
end
