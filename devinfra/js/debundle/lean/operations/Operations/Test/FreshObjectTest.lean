module

import Operations.Reference
import EsmSplit.CoreJS.FreshObject

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

-- Model the writable global explicitly. The CLI still lowers bare Object
-- as a host reference, checked independently in standalone_builtins_test.
private def binding := Expr.get (.prim .globalObject []) (.str "Object")
private def inherited := Expr.get (.obj []) (.str "constructor")
private def saved := Expr.var "saved"
private def save := Stmt.decl .const "saved" binding

private def expect (label : String) (a b : Expr) : Stmt :=
  .ite (.binary .strictEq a b) (.block []) (.throw (.str (.text label)))

private def run (w : World) (body : List Stmt) (prepare := true) : IO (Res w Unit) := do
  let link ← IO.ofExcept (checkLink (.single body))
  let l := link.forWorld w []
  let s := if prepare then FreshObject.ready l else l.ready
  return (machineTrace 256 0 (unitsOf l.linked) s).finish 256

-- The RHS first overwrites the same property. On success, keep the
-- allocation it returns. On a throw, only the inner write takes effect.
private def nestedWrite {w : World} (s : State w) : IO Unit := do
  let env : Env := ⟨[], .undef, none⟩
  let target := Target.member (.prim .globalObject []) (.str "Object")
  let outer (last : Expr) := Expr.assign target (.seq (.assign target (.num 7)) last)
  let write := Machine.Control.expr env (outer (.obj []))
  -- Two sets cost ten ticks each, plus the number, sequence, object and final return.
  let .fuel := Machine.run 26 (write, []) s | throw (IO.userError "nested write completed early")
  let .ok (.val (.obj result)) t := Machine.run 27 (write, []) s
    | throw (IO.userError "nested write lost the result")
  let .ok (.val (.obj fresh)) _ := Machine.run 8 (.expr env binding, []) t
    | throw (IO.userError "lost outer write")
  unless fresh == result && (s.objAt result).isNone && (t.objAt result).isSome do
    throw (IO.userError "did not publish the RHS allocation")
  let .ok (.val (.obj ctor)) _ := Machine.run 8 (.expr env inherited, []) t
    | throw (IO.userError "constructor lookup failed")
  unless ctor == FreshObject.ctor do throw (IO.userError "global write changed inherited constructor")
  let .throw _ stopped := Machine.run 27 (.expr env (outer (.var "missing")), []) s
    | throw (IO.userError "outer assignment swallowed a throw")
  let .ok (.val (.num marker)) _ := Machine.run 8 (.expr env binding, []) stopped
    | throw (IO.userError "abrupt RHS lost inner write")
  unless marker == 7 do throw (IO.userError "abrupt RHS changed the stored value")

public def main : IO Unit := do
  let w := referenceWorld []
  let witness := [save, Stmt.ite (.binary .strictEq inherited saved)
    (.throw (.str "same constructor")) (.block [])]
  -- The mixed representation used to skip this throw.
  let .ok () _ ← run w witness false | throw (IO.userError "lost mixed-identity control")
  let .throw (.str "same constructor") _ ← run w witness
    | throw (IO.userError "failed to observe inherited constructor identity")

  let replacement := Expr.var "replacement"
  let input := Expr.var "input"
  let replace := Expr.assign (.member (.prim .globalObject []) (.str "Object")) replacement
  let body := [save, .decl .const "replacement" (.obj []), .decl .const "input" (.obj []),
    -- Resolve the constructor before the second argument overwrites its binding.
    expect "re-read global" (.new binding [input, replace]) input,
    expect "stale binding" binding replacement, expect "wrong inherited value" inherited saved,
    expect "wrong call result" (.callMethod (.obj []) (.str "constructor") [replacement]) replacement,
    .decl .const "alias" (.new saved [input]),
    .expr (.assign (.member (.var "alias") (.str "key")) (.num 7)),
    expect "lost alias" (.get input (.str "key")) (.num 7),
    .decl .const "Child" (.derived (.fixed "Child") false saved [] none),
    .decl .const "child" (.new (.var "Child") [input]),
    expect "lost new target" (.get (.var "child") (.str "constructor")) (.var "Child"),
    .expr (.assign (.member (.var "child") (.str "key")) (.num 8)),
    expect "derived alias" (.get input (.str "key")) (.num 7),
    .expr (.assign (.member (.get saved (.str "prototype")) (.str "constructor")) replacement),
    expect "stale prototype" inherited replacement]
  match ← run w body with
  | .ok () _ => pure ()
  | .throw (.str why) _ => throw (IO.userError s!"Object construction: {why}")
  | _ => throw (IO.userError "Object construction did not complete")
  let .throw (.str "wrong inherited value") _ ← run w body false
    | throw (IO.userError "mixed constructor survived replacement")

  let fresh := [save, .decl .const "first" (.new saved []),
    .expr (.assign (.member (.var "first") (.str "key")) (.bool true)),
    expect "wrong prototype" (.get (.var "first") (.str "constructor")) saved,
    expect "reused object" (.get (.new saved [.null]) (.str "key")) .undef,
    expect "undefined prototype" (.get (.new saved [.undef]) (.str "constructor")) saved]
  let .ok () _ ← run w fresh | throw (IO.userError "nullish construction must allocate")

  -- Boxing requires internal slots. A plain object would give a false success.
  let .unknown (.model "Object requires a supported object identity") _ ←
    run w [save, .expr (.new saved [.num 1])]
    | throw (IO.userError "unexpected result for primitive boxing")

  -- The heritage link and spec constructor carry identical host code.
  -- A distinct heap new target must still supply its own prototype.
  let .ok () s ← run w [] | throw (IO.userError "empty link failed")
  nestedWrite s
  let ctor := Val.obj FreshObject.ctor
  let link := Val.obj objectConstructorLink
  let .ok (.obj result) t := Machine.construct 32 ctor link [ctor] s
    | throw (IO.userError "distinct target did not construct")
  unless (s.objAt result).isNone && (t.objAt result).any (·.proto == some objectProto) do
    throw (IO.userError "equal code confused with equal heap identity")
  let .unknown (.model "direct Object construction requires the intrinsic heap constructor") _ :=
    Machine.construct 32 link link [ctor] s
    | throw (IO.userError "heritage link impersonated the intrinsic")
  let .unknown (.world "unimplemented host constructor %Object%") _ :=
    Machine.construct 32 (.host IntrinsicName.object) ctor [ctor] s
    | throw (IO.userError "host new target confused with the heap constructor")
