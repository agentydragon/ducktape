module

import Operations.Graph
import Operations.Machine.Outer.Argument
import NativeJs.Input

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink EsmSplit.Approaches.Operations
open EsmSplit.Approaches.Operations.MachineOuter

private def exercise {p : Program} {w : World} (l : CheckedLink p w []) (selfRead : Bool) : IO Unit := do
  let cells ← IO.ofExcept (EntryExports.resolve p.entry l.linked)
  let some live := cells.lookup "live" | throw (IO.userError "missing live binding")
  let some result := cells.lookup "result" | throw (IO.userError "missing result binding")
  match rows : executableUnits l with
  | [row, (id, .decl .const x (.call (.var f) [.var arg]), env)] =>
    have start : Prefix Machine.call 100 l [row, (id, .decl .const x (.call (.var f) [.var arg]), env)] l.ready := by
      rw [← rows]
      exact Prefix.start _ _ (by decide)
    match ran : run Machine.call 100 [row] l.ready with
    | .ok () prior =>
      let stmt := Stmt.decl .const x (.call (.var f) [.var arg])
      let inspect := fun n => inspectStmt n env stmt {prior with region := id + 1}
      let checked := directInitializer? prior (id, stmt, env)
      unless (prior.cellAt live).bind (·.value) == some (.num 7) do
        throw (IO.userError "missing callback write")
      let .over .fuel := inspect 9 | throw (IO.userError "early request or completion")
      if selfRead then
        match fn : linkedValue prior env f, lookup : env.vars.lookup arg with
        | some _, some addr =>
          match cell : prior.cellAt addr with
          | some ⟨none, _⟩ =>
            have _refused := (start.step ran).argumentTDZ (n := 90) fn lookup cell
            pure ()
          | _ => throw (IO.userError "expected uninitialized input")
        | _, _ => throw (IO.userError "missing operands")
        let .over (.throw e _) := inspect 10 | throw (IO.userError "failed read reached dispatch")
        let .throw v t := schedule Machine.call 100 l | throw (IO.userError "missed argument failure")
        unless checked.isNone && v == e && t.region == id + 1 && t.cellAt result == some ⟨none, false⟩ &&
            (t.cellAt live).bind (·.value) == some (.num 7) do
          throw (IO.userError "failed read changed the pending declaration or ran use")
        match Error.prototype? w.errorRealm (some .reference), v with
        | none, .error .reference _ => pure ()
        | some proto, .obj a =>
          unless a.region == id + 1 && (prior.objAt a).isNone && (t.objAt a).bind Obj.proto == some proto do
            throw (IO.userError "wrong ReferenceError allocation")
        | _, _ => throw (IO.userError "wrong error kind")
      else
        let .atCall site 0 _ := inspect 10 | throw (IO.userError "missing second dispatch")
        let .ok () t := schedule Machine.call 100 l | throw (IO.userError "initialized argument stopped")
        unless checked.isSome && site.args == [.num 3] && t.cellAt result == some ⟨some (.num 3), false⟩ &&
            (t.cellAt live).bind (·.value) == some (.num 9) do throw (IO.userError "lost second call")
    | _ => throw (IO.userError "callback failed")
  | _ => throw (IO.userError "expected two lexical calls")

public def main : IO Unit := do
  for selfRead in [false, true] do
    let source := "export var live; function invoke(fn) { return fn(); } " ++
      "function mark() { live = 7; return 3; } function use(x) { live = 9; return x; } " ++
      "const first = invoke(mark); export const result = use(" ++ (if selfRead then "result" else "first") ++ ");"
    let parsed ← IO.ofExcept (NativeJs.resolveSource source)
    let file ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program)
    let input ← IO.ofExcept (({} : GraphInput).push file)
    let state ← IO.ofExcept (GraphState.init [] file.name input)
    let l ← IO.ofExcept (checkLink state.installed)
    exercise l selfRead
    exercise (l.forWorld {World.probe with errorRealm := some .node} []) selfRead
