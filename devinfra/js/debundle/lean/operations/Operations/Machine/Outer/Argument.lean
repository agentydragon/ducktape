module

public import Operations.Machine.Outer.Prefix
public import Operations.Machine.Outer.Terminal

public section

namespace EsmSplit.Approaches.Operations.MachineOuter

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink

variable {w : World} {s : State w} {env : Env} {f arg : Name} {callee : Val}
  {addr : Addr} {mutable : Bool}

open CoreJS.Machine in
/-- The failed read unwinds argHead, callArgs and declStmt. Preserve the
actual error object and its allocation state, or the model stop if the
world cannot allocate it. -/
theorem inspectArgumentTDZ (fn : readVar env f s = .ok callee s)
    (lookup : env.vars.lookup arg = some addr) (cell : s.cellAt addr = some ⟨none, mutable⟩)
    (x : Name) (n : Nat) :
    inspectStmt (n+10) env (.decl .const x (.call (.var f) [.var arg])) s =
      .over (Error.raiseNative .reference s!"cannot access '{arg}' before initialization" s) := by
  rw [seekArgument fn x arg (n+5), seek]
  simp only [Config.stop?, Config.finished?, Config.pause?, boundary, Machine.step, Machine.enter,
    map_eq_pure_bind, guarded, attempt, readVar, lookup, getState, M.bind_apply, cell]
  cases hp : Error.prototype? w.errorRealm (some .reference) <;> cases row : s.heap[s.region]? <;>
    simp only [Error.raiseNative, hp, throwErr, throwVal, alloc, row, M.bind_apply] <;> rfl

/-- A previous callback can leave the argument uninitialized. The declaration
is then refused by the site check and no dispatcher or suffix can change
the failure. The allocation region belongs to this statement. -/
theorem Prefix.argumentTDZ {p : Program} {d : Display} {l : CheckedLink p w d}
    {dispatch : Nat → Call w} {n id : Nat} {x : Name} {rest : List LinkedUnit}
    (before : Prefix dispatch (n+10) l ((id, .decl .const x (.call (.var f) [.var arg]), env) :: rest) s)
    (fn : linkedValue s env f = some callee)
    (lookup : env.vars.lookup arg = some addr) (cell : s.cellAt addr = some ⟨none, mutable⟩) :
    directInitializer? s (id, .decl .const x (.call (.var f) [.var arg]), env) = none ∧
    schedule dispatch (n+10) l =
      Error.raiseNative .reference s!"cannot access '{arg}' before initialization" {s with region := id + 1} := by
  constructor
  · have missing : linkedValue s env arg = none := by simp [linkedValue, lookup, cell]
    simp [directInitializer?, fn, missing]
  · have failed := inspectArgumentTDZ (s := {s with region := id + 1}) (f := f)
      (callee := callee) (read_linked fn) lookup cell x n
    rw [before.factor, run, M.bind_apply, inRegion_result]
    unfold exec
    rw [failed]
    cases hp : Error.prototype? w.errorRealm (some .reference) <;> cases row : s.heap[id+1]? <;>
      simp only [Split.run, Error.raiseNative, hp, throwErr, throwVal, alloc, row, M.bind_apply] <;> rfl

end EsmSplit.Approaches.Operations.MachineOuter

end
