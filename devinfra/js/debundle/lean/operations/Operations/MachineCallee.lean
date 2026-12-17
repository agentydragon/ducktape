module

public import Operations.MachineProjection

public section

namespace EsmSplit.Approaches.Operations.MachineProjection

open CoreJS CoreJS.Machine

variable {w : World} {s : State w} {env : Env} {f : Expr} {v : Val} {cost : Nat}

/-- [EvaluateCall](https://tc39.es/ecma262/#sec-evaluatecall) and
[EvaluateNew](https://tc39.es/ecma262/#sec-evaluatenew) save the result of
GetValue before ArgumentListEvaluation. A direct call supplies undefined
as thisValue. Construction uses the saved value as newTarget too.
Only the callee read must preserve the state. Both equalities keep the
actual argument computation, including writes, throws and suspension. -/
theorem Reads.beforeArguments (read : Reads s env f cost v) (es : List Expr)
    (k : List Frame) (n : Nat) :
    Machine.run (n+1+cost+1) (.expr env (.call f es), k) s =
      Machine.run n (.args env es, .callArgs v .undef :: k) s ∧
    Machine.run (n+1+cost+1) (.expr env (.new f es), k) s =
      Machine.run n (.args env es, .newArgs v :: k) s :=
  ⟨read (.callCallee env es :: k) (n+1), read (.newCallee env es :: k) (n+1)⟩

/-- The standalone lowering reads the writable global object at this
point in the program. The field may already hold a replacement. -/
theorem Reads.writableGlobal {o : Obj} {key : String}
    (record : s.objAt globalObject = some o) (plain : o.proxy = none)
    (field : o.props.lookup (.str key) = some (.data v true false true)) :
    Reads s env (.get (.prim .globalObject []) (.str key)) 7 v :=
  Reads.member (i := 3) (x := .obj globalObject) (fun _ _ => rfl)
    (fun _ => getProp_ownData _ record plain field)

/-- A saved alias and the live global have different lookup costs. If
they still agree at the call site, each leaves exactly the same fuel
and frames for the arguments. No equality is required after a write. -/
theorem writableBeforeArguments {o : Obj} {key : String} {saved : Name}
    (record : s.objAt globalObject = some o) (plain : o.proxy = none)
    (field : o.props.lookup (.str key) = some (.data v true false true))
    (alias : readVar env saved s = .ok v s)
    (es : List Expr) (k : List Frame) (n : Nat) :
    let live := Expr.get (.prim .globalObject []) (.str key)
    Machine.run (n+9) (.expr env (.call live es), k) s =
      Machine.run (n+3) (.expr env (.call (.var saved) es), k) s ∧
    Machine.run (n+9) (.expr env (.new live es), k) s =
      Machine.run (n+3) (.expr env (.new (.var saved) es), k) s := by
  have current := (Reads.writableGlobal (env := env) record plain field).beforeArguments es k n
  have captured := (Reads.named alias).beforeArguments es k n
  exact ⟨current.1.trans captured.1.symm, current.2.trans captured.2.symm⟩

end EsmSplit.Approaches.Operations.MachineProjection

end
