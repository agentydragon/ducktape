module

public import EsmSplit.CoreJS.ExternalCall

public section

open CoreJS CoreJS.ExternalCall

namespace ExternalCallTest

def host : World where
  σ := Unit
  init := ()
  step := fun _ _ _ st => (.unknown "unexpected primitive call", st)
  talk := fun
    | .host "decide" (.prim .undef) [.prim (.num x)] false, st => (.done (.prim (.num x)), st)
    | .host "save" (.handle 0) [.handle 1, .handle 0] false, st => (.throw (.handle 1), st)
    | _, st => (.unknown "wrong handoff", st)

theorem decide_call (s : State host) (x : Float) (outside : worldFunction "decide" = none) (n : Nat) :
    Machine.call (n + 1) (.host "decide") .undef [.num x] s =
      Machine.converse n hostCode [] (.host "decide" (.prim .undef) [.prim (.num x)] false) s := by
  apply machine_num _ n
  have prefixNe : "decide".startsWith "get TypedArray.prototype." = false :=
    String.startsWith_string_eq_false_iff.mpr (by decide)
  simp only [eligible, hostAnswers, prefixNe, worldArgs, outside]
  rfl

/-- The receiver gets slot zero before its distinct argument gets slot one.
Repeating the receiver reuses its slot. The throw retains both handoffs. -/
theorem save_call (s : State host) (a b : Addr) (fresh : s.world.handed = #[]) (distinct : a ≠ b)
    (route : eligible s "save" (.obj a) [.obj b, .obj a]) (n : Nat) :
    Machine.call (n + 2) (.host "save") (.obj a) [.obj b, .obj a] s =
      .throw (.obj b) { s with world := { s.world with handed := #[a, b] } } := by
  have newSlot : (#[].push a).findIdx? (· == b) = none := by
    simp [distinct]
  have reuse : ((#[].push a).push b).findIdx? (· == a) = some 0 := by
    rw [Array.findIdx?_eq_some_iff_getElem]
    simp
  rw [ExternalCall.machine route]
  simp only [List.mapM_cons, List.mapM_nil, bind_assoc, pure_bind]
  simp only [bind, toW, fresh, Array.findIdx?_empty, newSlot, reuse]
  rfl

end ExternalCallTest

open ExternalCallTest

def main : IO Unit := do
  let empty : Obj := { proto := none, props := [] }
  let start := { initialState host 1 [] with region := 1 }
  let .ok a u := alloc empty start | throw (IO.userError "receiver allocation failed")
  let .ok b v := alloc empty u | throw (IO.userError "argument allocation failed")
  let .ok c s := alloc { empty with kind := .strictArguments } v | throw (IO.userError "arguments allocation failed")
  unless (worldFunction "decide").isNone do throw (IO.userError "decide is primitive")
  unless eligible s "decide" .undef [.num 7] && eligible s "save" (.obj a) [.obj b, .obj a] do
    throw (IO.userError "missing external route")
  let .fuel := Machine.call 1 (.host "decide") .undef [.num 7] s
    | throw (IO.userError "dispatch did not spend fuel")
  let .ok (.num x) _ := Machine.call 2 (.host "decide") .undef [.num 7] s
    | throw (IO.userError "missing numeric reply")
  unless x == 7 do throw (IO.userError "wrong number")
  let .throw (.obj result) t := Machine.call 2 (.host "save") (.obj a) [.obj b, .obj a] s
    | throw (IO.userError "lost throw or wrong handoff")
  unless result == b && t.world.handed == #[a, b] do throw (IO.userError "wrong retained handles")
  for name in [IntrinsicName.reflectGet, Object.definePropertiesHandle, Object.hasOwnHandle,
               "Map.prototype.get", Array.isArrayHandle] do
    if eligible s name .undef [.obj a] then throw (IO.userError s!"misrouted {name}")
  if eligible s Object.prototypeToStringHandle (.obj c) [] then
    throw (IO.userError "skipped strict arguments tag lookup")

end
