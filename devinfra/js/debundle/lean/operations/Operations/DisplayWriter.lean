module

public import EsmSplit.CoreJS.ClassParents
public import EsmSplit.CoreJS.HoistedFunctionLink
public import EsmSplit.CoreJS.Reachability

@[expose] public section

namespace EsmSplit.Approaches.Operations.DisplayWriter

open CoreJS CoreJS.LinkedBehavior

/-- Static initialization for a schedule of Boolean cells and hoisted
declarations. It uses the actual linked scopes and never calls the evaluator. -/
def initializeCells : List LinkedUnit → State World.probe → Option (State World.probe)
  | [], s => some s
  | (_, stmt, env) :: rest, s =>
    match stmt with
    | .funDecl _ => initializeCells rest {s with region := 0}
    | .decl .let_ name (.bool bit) =>
      match env.vars.lookup name with
      | some cell => initializeCells rest ({s with region := 0}.assign cell (.bool bit))
      | none => none
    | _ => none

theorem initializeCells_run {units : List LinkedUnit} {s t : State World.probe}
    (checked : initializeCells units s = some t) (w : World) (d : Display) (n : Nat) :
    runUnits (n + 2) units (linkState w d s) = .ok () (linkState w d t) := by
  induction units generalizing s with
  | nil => cases checked; rfl
  | cons u rest ih =>
    obtain ⟨id, stmt, env⟩ := u
    unfold initializeCells at checked
    split at checked
    · exact ih checked
    · split at checked
      · rename_i cell found
        rw [runUnits]
        simp only [runUnit, inRegion, M.bind_apply, execStmt, evalExpr, initVar, found, setCell, modifyState]
        exact ih checked
      · contradiction
    · contradiction

def writer (key : DisplayKey) (target : Name) (bit : Bool) : Func :=
  .mk (.binding key) .normal false [] [.expr (.assign (.var target) (.bool bit))]

variable {w : World} {s : State w}

/-- Read the actual own name descriptor, including the display lookup. -/
theorem readName {a : Addr} {o : Obj} {key : DisplayKey}
    (obj : s.objAt a = some o) (plain : o.proxy = none)
    (field : o.props.lookup (.str "name") = some (.named key false false true)) (n : Nat) :
    getProp (callFn n) (.obj a) (.str "name") s = .ok (.str (s.display.render key)) s := by
  have noProxy : proxyLookup s a "name" = none := by
    cases count : s.objectCount with
    | zero => simp [proxyLookup, count, findOnPrototype]
    | succ n => simp [proxyLookup, count, findOnPrototype, obj, proxyLookupStep, plain, propertyAt, field]
  have lookup : lookupProp a "name" s = .ok (some (.named key false false true)) s := by
    simp only [lookupProp, noProxy]
    have enough := State.objectCount_pos_of_objAt obj
    cases count : s.objectCount with
    | zero => simp [count] at enough
    | succ n => simp [findProp, propertyAt, obj, field, hostConstructorLookup, hostConstructorLookupStep,
        count, findOnPrototype]
  change getFrom (callFn n) a (.obj a) "name" s = _
  rw [getFrom_of_noProxy (callFn n) _ noProxy]
  simp only [getOrdinaryFromWith, M.bind_apply, lookup]
  rfl

/-- Invoke the exported closure through evaluator dispatch. Its one write
uses the captured address, independent of the spelling printed there. -/
theorem invoke {a cell : Addr} {o : Obj} {key : DisplayKey} {target : Name}
    {closed : Env} {bit old : Bool}
    (obj : s.objAt a = some o) (plain : o.proxy = none)
    (code : o.code = some (.closure (writer key target bit) closed []))
    (capture : closed.vars.lookup target = some cell)
    (live : s.cellAt cell = some ⟨some (.bool old), true⟩)
    (args : (freeStmts (writer key target bit).body).contains "arguments" = false)
    (nt : (freeStmts (writer key target bit).body).contains newTargetName = false)
    (n : Nat) :
    callFn (n + 5) (.obj a) .undef [] s = .ok .undef (s.assign cell (.bool bit)) := by
  have get : getNonProxyObj a s = .ok o s := by simp [getNonProxyObj, obj, plain]
  have dispatch : callFn (n + 5) (.obj a) .undef [] s =
      runLocalCall (execStmts (n + 4)) (writer key target bit) closed .undef [] s := by
    simp only [callFn, dispatchCall, dispatchCallWithDeferred, proxyCallTarget, inspectProxy,
      State.proxyOf, pure, M.bind_apply, obj, Option.bind_some, plain, get, code]
    rfl
  let inner := {closed with this := Val.undef}
  have write : execStmt (n + 3) inner (.expr (.assign (.var target) (.bool bit))) s =
      .ok .normal (s.assign cell (.bool bit)) := by
    change (((writeVar inner target (.bool bit) >>= fun _ => pure (Val.bool bit)) >>= fun _ => pure Flow.normal) s) = _
    simp only [writeVar, inner, capture, M.bind_apply, getState, live]
    rfl
  have enter : enterFunction (writer key target bit) closed .undef [] .undef s = .ok inner s := by
    simp only [enterFunction, strictArgumentsBindings, newTargetBindings, args, nt, Bool.and_false, Bool.false_eq_true,
      ↓reduceIte]
    rfl
  rw [dispatch]
  change ((enterFunction (writer key target bit) closed .undef [] >>= fun env =>
    execStmts (n + 4) env (writer key target bit).body >>= Flow.functionResult) s) = _
  rw [M.bind_apply, enter]
  change ((continueBody (execStmt (n + 3) inner (.expr (.assign (.var target) (.bool bit))))
    (execStmts (n + 3) inner []) >>= Flow.functionResult) s) = _
  simp only [continueBody, M.bind_apply, write]
  rfl

end EsmSplit.Approaches.Operations.DisplayWriter

end
