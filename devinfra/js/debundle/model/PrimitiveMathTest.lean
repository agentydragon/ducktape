module

import ModelMachineExpr
import CoreJS.Runtime.ECMAScript.Startup.Basic

public section

open CoreJS

private def standard : World :=
  HostPremises.ecmascript.startupWorld ECMAScriptStartup.world

-- The standard observations include the Math binding and min/max, not imul/trunc.
private def observed : World :=
  let reads : HostPremises := { refs := [
    (.property IntrinsicName.math "imul", .identity (.intrinsic .«%Math.imul%»)),
    (.property IntrinsicName.math "trunc", .identity (.intrinsic .«%Math.trunc%»))] }
  reads.startupWorld standard

private def evaluate (world : World) (key : String) (args : List Expr) :=
  let expr := Expr.callMethod (.prim (.globalRef "Math") []) (.str key) args
  CoreJS.ModelTest.runExpr 100 ⟨[], .undef, none⟩ expr (initialState world 0 [])

private def result (key : String) (args : List Expr) : IO Unit := do
  let .ok (.ret (.num number)) _ := evaluate observed key args
    | throw (IO.userError s!"Math.{key} did not return a number")
  if number.isNaN then IO.println "NaN" else IO.println number.toBits.toNat

private def expectMissing (world : World) (key : String) : IO Unit := do
  match evaluate world key [.num 2, .num 3] with
  | .unknown (.unansweredHostRef (.property owner name)) _ =>
    unless owner == IntrinsicName.math && name == key do
      throw (IO.userError s!"unexpected missing observation for Math.{key}")
  | _ => throw (IO.userError s!"assumed an unobserved Math.{key}")

def main : IO Unit := do
  let negativeZero := Float.ofBits 0x8000000000000000
  for key in ["imul", "trunc"] do
    expectMissing standard key
  -- The concrete reference realm answers these reads. The layout promise
  -- alone still leaves the writable member to the chosen world.
  for key in ["atan2", "cos", "sin", "sqrt"] do
    expectMissing (HostPremises.ecmascript.startupWorld World.probe) key
  let .ok (.ret (.num sign)) _ := evaluate standard "sign" [.num 2]
    | throw (IO.userError "Math.sign was not available from the ECMAScript premise")
  unless sign == 1 do
    throw (IO.userError "Math.sign returned the wrong positive sign")
  let replaced : HostPremises := { refs := [(.property IntrinsicName.math "imul", .identity (.intrinsic .«%Math.trunc%»))] }
  let .ok (.ret (.num n)) _ := evaluate (replaced.startupWorld standard) "imul" [.num 2.5, .num 3]
    | throw (IO.userError "Math.imul replacement failed")
  unless n == 2 do
    throw (IO.userError "Math.imul ignored its observed replacement")
  let replacement : HostPremises := { refs := [(.property IntrinsicName.math "atan2", .identity (.intrinsic .«%Math.abs%»))] }
  let .ok (.ret (.num changed)) _ := evaluate (replacement.startupWorld standard) "atan2" [.num (-2), .num 1]
    | throw (IO.userError "replaced Math.atan2 failed")
  unless changed == 2 do
    throw (IO.userError "Math.atan2 ignored the observed function identity")
  unless evaluate standard "atan2" [.num Num.nan, .obj []] matches .unknown .. do
    throw (IO.userError "Math.atan2 skipped the second conversion after NaN")
  for key in ["imul", "trunc", "ceil", "min", "max", "sign", "atan2", "cos", "sin", "sqrt"] do
    unless evaluate observed key [.obj []] matches .unknown .. do
      throw (IO.userError s!"assumed object coercion in Math.{key}")
  for fn in ["min", "max"] do
    for args in [[], [.num 0, .num negativeZero], [.num negativeZero, .num 0],
        [.num 12, .num (-3), .num 7], [.num Num.nan], [.str "1"], [.num Num.nan, .num 1], [.num 1, .undef],
        [.str "bad", .num 0], [.str "-0", .null], [.bool true, .str "2.5", .bool false]] do
      result fn args
  for args in [[], [.num 3], [.num 4294967295, .num 4294967295], [.num 2147483648, .num 3],
      [.num 4294967297, .num (-3)], [.num (-2.9), .str "3.8"], [.num Num.inf, .num 9],
      [.num Num.nan, .bool true], [.null, .num 4], [.str "0xff", .bool true, .num 99]] do
    result "imul" args
  for key in ["trunc", "ceil"] do
    for args in [[], [.num negativeZero], [.num (-0.75)], [.num (-1.75)], [.str "1.75", .num 3],
        [.num Num.inf], [.num (-Num.inf)], [.num Num.nan], [.str "bad"], [.null], [.bool true],
        [.num (Float.ofBits 0x8000000000000001)], [.num (Float.ofBits 0x7fefffffffffffff)]] do
      result key args
  for args in [[], [.num 0], [.num negativeZero], [.num (-2.5)], [.num 3.5], [.num Num.nan],
      [.num Num.inf], [.num (-Num.inf)], [.str "-0"], [.str "bad"], [.null], [.bool true], [.undef]] do
    result "sign" args
  let coordinates := [-Num.inf, -1, negativeZero, 0, 1, Num.inf, Num.nan]
  for y in coordinates do
    for x in coordinates do
      result "atan2" [.num y, .num x]
  for args in [[], [.num 1], [.str "-0", .str "-1"], [.bool true, .null],
      [.str "1", .num 2, .str "ignored"], [.str "bad", .num 1]] do
    result "atan2" args
  for key in ["cos", "sin", "sqrt"] do
    for args in [[], [.num 0], [.num negativeZero], [.num (-1)], [.num 1], [.num 2], [.num Num.nan],
        [.num Num.inf], [.num (-Num.inf)], [.str "-0"], [.str "4", .num 7], [.str "bad"], [.null],
        [.bool true]] do
      result key args

end
