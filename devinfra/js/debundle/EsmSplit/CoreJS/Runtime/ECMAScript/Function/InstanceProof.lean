module

public import EsmSplit.CoreJS.Machine.Machine

public section

namespace CoreJS

variable {W : World}

/-- Neither native descriptor call has to hand a symbol key to the world. -/
theorem define_symbol_dispatch (n : Nat) (self target desc : Val) (key : WellKnownSymbol) :
    Machine.call (W := W) (n + 1) (.host Object.definePropertyHandle) self
        [target, .symbol (.wellKnown key), desc] =
      prim (Machine.call n) .defineProperty [target, .symbol (.wellKnown key), desc] := by
  rfl

theorem read_symbol_dispatch (n : Nat) (self target : Val) (key : WellKnownSymbol) :
    Machine.call (W := W) (n + 1) (.host IntrinsicName.objectGetOwnPropertyDescriptor) self
        [target, .symbol (.wellKnown key)] =
      prim (Machine.call n) .getOwnPropertyDescriptor [target, .symbol (.wellKnown key)] := by
  rfl

/-- Use the state *after* the property read: a getter can run code.
A noncallable receiver of the actual intrinsic gives false. -/
theorem instance_read_intrinsic (call : Call W) (value : Val) (ctor : Addr) {s t : State W}
    (read : getProp call (.obj ctor) (.symbol (.wellKnown .hasInstance)) s =
      .ok (.host "%Function.prototype[%Symbol.hasInstance%]%") t) :
    instanceOf call value (.obj ctor) s =
      if isCallable t (.obj ctor) then ordinaryInstance call value (.obj ctor) t
      else .ok (.bool false) t := by
  simp only [instanceOf, requireObj, pure_bind]
  cases h : isCallable t (.obj ctor) <;>
    simp [M.bind_apply, read, getState, h] <;> rfl

theorem instance_missing_noncallable (call : Call W) (value : Val) (ctor : Addr) {s t : State W}
    (read : getProp call (.obj ctor) (.symbol (.wellKnown .hasInstance)) s = .ok .undef t)
    (absent : isCallable t (.obj ctor) = false) :
    instanceOf call value (.obj ctor) s =
      throwErr .type "right-hand side of instanceof is not callable" t := by
  simp only [instanceOf, requireObj, pure_bind]
  simp [M.bind_apply, read, getState, absent] <;> rfl

end CoreJS

end
