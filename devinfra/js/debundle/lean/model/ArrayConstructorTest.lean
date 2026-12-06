import EsmSplit.CoreJS.Eval

open CoreJS

private def ctor : Val := .host "intrinsic.Array"

private def ownData (o : Obj) (key : String) (value : Val) : Bool :=
  match o.props.lookup (.str key) with
  | some (.data v true true true) => v == value
  | _ => false

private def lengthIs (o : Obj) (n : Nat) (writable : Bool := true) : Bool :=
  match o.props.lookup (.str "length") with
  | some (.data (.num value) w false false) => value == Float.ofNat n && w == writable
  | _ => false

private def rangeError (m : M World.probe Val) : M World.probe Bool := do
  match ← attempt m with
  | .error (.error .range _) => pure true
  | _ => pure false

private def scenario : M World.probe (List Bool) := do
  let .obj sparse ← construct 30 ctor [.num 3] | throwErr .type "Array constructor failed"
  let first ← getObj sparse
  setProp (callFn 30) (.obj sparse) (.str "1") .undef
  let filled ← getObj sparse
  defineOwn sparse (.str "length") { writable := some false }
  setProp (callFn 30) (.obj sparse) (.str "2") (.str "last")
  let frozenLength ← getObj sparse
  let .obj denseOne ← callFn 30 ctor .undef [.undef] | throwErr .type "Array call failed"
  let one ← getObj denseOne
  let .obj denseTwo ← construct 30 ctor [.num 1, .num 2] |
    throwErr .type "dense Array constructor failed"
  let two ← getObj denseTwo
  let .obj maximum ← construct 30 ctor [.num 4294967295] |
    throwErr .type "maximum Array length failed"
  let max ← getObj maximum
  let setter ← alloc
    { proto := some functionProto, props := [],
      code := some (.closure (.mk (.fixed "set") .method false ["v"] [.ret .undef])
        ⟨[], .undef, none⟩ []) }
  defineOwn arrayProto (.str "0")
    { get := some .undef, set := some (.obj setter), configurable := some true }
  let .obj inherited ← construct 30 ctor [.num 3] | throwErr .type "setter Array failed"
  setProp (callFn 30) (.obj inherited) (.str "0") (.num 7)
  let afterSetter ← getObj inherited
  pure
    [lengthIs first 3, (first.props.lookup (.str "0")).isNone,
      (first.props.lookup (.str "1")).isNone, ownData filled "1" .undef,
      (filled.props.lookup (.str "0")).isNone, lengthIs filled 3,
      ownData frozenLength "2" (.str "last"), lengthIs frozenLength 3 false,
      ownData one "0" .undef, lengthIs one 1,
      ownData two "0" (.num 1), ownData two "1" (.num 2), lengthIs two 2,
      lengthIs max 4294967295, (max.props.lookup (.str "0")).isNone,
      (afterSetter.props.lookup (.str "0")).isNone, lengthIs afterSetter 3,
      ← rangeError (construct 30 ctor [.num 2.5]),
      ← rangeError (callFn 30 ctor .undef [.num (-1)]),
      ← rangeError (construct 30 ctor [.num 4294967296])]

def main : IO Unit := do
  let s := { initialState World.probe 1 [] with region := 1 }
  match scenario s with
  | .ok values _ => IO.println (String.intercalate "\n" (values.map toString))
  | .throw _ _ => throw (IO.userError "scenario unexpectedly threw")
  | .unknown why _ => throw (IO.userError why.message)
  | .fuel => throw (IO.userError "scenario exhausted fuel")
  | .violated promise => throw (IO.userError s!"scenario violated {promise}")
