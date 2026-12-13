module

public import EsmSplit.CoreJS.ClassParents

public section

namespace CoreJS

variable {W : World}

/-- The real property reader on a canonical numeric key. A missing answer
for an in-bounds element stops the run. Invalid indices return undefined
even when a prototype has the same key. No case invokes a getter. -/
theorem getProp_integerView {s : State W} {a : Addr} {o : Obj} {view : IntegerView}
    {key : String} {index : Option Nat} (call : Call W)
    (record : s.objAt a = some o) (plain : o.proxy = none)
    (typed : o.integerView = some view) (noOwn : o.props.lookup (.str key) = none)
    (numeric : integerIndex (.str key) = some index) :
    getProp call (.obj a) (.str key) s =
      match index.filter (· < view.length) with
      | none => .ok .undef s
      | some i =>
        match W.integerElement view i s.world.state with
        | none => .unknown (.world "missing typed-array backing") s
        | some n => .ok (.num n) s := by
  let result := match index.filter (· < view.length) with
    | none => PropertyResult.known none
    | some i =>
      match W.integerElement view i s.world.state with
      | none => .missingBacking
      | some n => .known (some (.data (.num n) true true true))
  have terminal : propertyAt s o (.str key) = some result := by
    unfold propertyAt
    simp only [noOwn, typed, numeric]
    unfold result
    cases index.filter (· < view.length) with
    | none => rfl
    | some i => simp only; cases W.integerElement view i s.world.state <;> rfl
  obtain ⟨steps, count⟩ := Nat.exists_eq_succ_of_ne_zero (Nat.ne_of_gt (State.objectCount_pos_of_objAt record))
  have direct : proxyLookup s a (.str key) = none := by
    simp [proxyLookup, count, findOnPrototype, record, proxyLookupStep, plain, terminal]
  have ordinary : hostConstructorLookup s a (.str key) = false := by
    simp [hostConstructorLookup, count, findOnPrototype, record, hostConstructorLookupStep, terminal]
  have found : findProp s s.objectCount a (.str key) = result := by
    simp [findProp, count, findOnPrototype, record, terminal]
  change getFrom call a (.obj a) (.str key) s = _
  rw [getFrom_of_noProxy call _ direct]
  simp only [getOrdinaryFromWith, M.bind_apply, lookupProp, direct, ordinary, Bool.false_eq_true,
    ite_false, found]
  unfold result
  cases index.filter (· < view.length) with
  | none => rfl
  | some i => simp only; cases W.integerElement view i s.world.state <;> rfl

end CoreJS

end
