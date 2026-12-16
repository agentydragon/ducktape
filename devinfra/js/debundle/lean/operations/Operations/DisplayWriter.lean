module

public import EsmSplit.CoreJS.ClassParents
public import EsmSplit.CoreJS.HoistedFunctionLink
public import EsmSplit.CoreJS.Reachability
public import EsmSplit.CoreJS.RetainedCallback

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
        simp only [runUnit, CoreJS.inRegion, M.bind_apply, execStmt, evalExpr, initVar, found, setCell, modifyState]
        exact ih checked
      · contradiction
    · contradiction

/-- The caller specifies the expected exit. Compare the complete closure
body even if the host never chooses to deliver this callback. -/
inductive Exit where
  | normal
  | raise (reason : String)
  | tdz (late : Name)

def diagnostic (late : Name) := s!"cannot access '{late}' before initialization"

/-- Check an actual uninitialized capture, not a missing lexical name. -/
def Exit.Pending (closed : Env) (cells : Addr → Option CoreJS.Binding) : Exit → Prop
  | .tdz late => ∃ a, closed.vars.lookup late = some a ∧ cells a = some ⟨none, true⟩
  | _ => True

def Exit.tail : Exit → List CoreJS.Stmt
  | .tdz late => [.ret (.var late)]
  | .normal => []
  | .raise reason => [.throw (.str reason)]

def Exit.finish {w : World} (s : State w) : Exit → Res w Val
  | .tdz late => Error.raiseNative .reference (diagnostic late) s
  | .normal => .ok .undef s
  | .raise reason => .throw (.str reason) s

/-- Native exceptions cross the host boundary as handles, with allocation and
publication reflected in the returned state. -/
def Exit.report {w : World} (s : State w) : Exit → Res w Told
  | .tdz late => (attempt (Error.raiseNative .reference (diagnostic late)) >>= toldOf) s
  | .normal => .ok (.value (.prim .undef)) s
  | .raise reason => .ok (.threw (.prim (.str reason))) s

def writer (key : DisplayKey) (target : Name) (bit : Bool) (mode : Exit) (site : Option (Nat × Nat) := none) : Func :=
  .mk (.binding key) .normal false [] (.expr (.assign (.var target) (.bool bit)) :: mode.tail) site

variable {w : World} {s : State w}

/-- Read the actual own name descriptor, including the display lookup. -/
theorem readNameWith {a : Addr} {o : Obj} {key : DisplayKey}
    (obj : s.objAt a = some o) (plain : o.proxy = none)
    (field : o.props.lookup (.str "name") = some (.named key false false true)) (call : Call w) :
    getProp call (.obj a) (.str "name") s = .ok (.str (s.display.render key)) s := by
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
  change getFrom call a (.obj a) "name" s = _
  rw [getFrom_of_noProxy call _ noProxy]
  simp only [getOrdinaryFromWith, M.bind_apply, lookup]
  rfl

theorem readName {a : Addr} {o : Obj} {key : DisplayKey}
    (obj : s.objAt a = some o) (plain : o.proxy = none)
    (field : o.props.lookup (.str "name") = some (.named key false false true)) (n : Nat) :
    getProp (callFn n) (.obj a) (.str "name") s = .ok (.str (s.display.render key)) s :=
  readNameWith obj plain field _

/-- Both deliveries execute the same assignment before the tail can read
a late binding. Leave that read to the caller. -/
private theorem invoke_tail {mode : Exit} {a cell : Addr} {o : Obj} {key : DisplayKey} {target : Name}
    {closed : Env} {bit old : Bool}
    (obj : s.objAt a = some o) (plain : o.proxy = none)
    {site : Option (Nat × Nat)} (code : o.code = some (.closure (writer key target bit mode site) closed []))
    (capture : closed.vars.lookup target = some cell)
    (live : s.cellAt cell = some ⟨some (.bool old), true⟩)
    (args : (freeStmts (writer key target bit mode site).body).contains "arguments" = false)
    (nt : (freeStmts (writer key target bit mode site).body).contains newTargetName = false)
    (n : Nat) :
    callFn (n + 5) (.obj a) .undef [] s =
      (execStmts (n + 3) {closed with this := .undef} mode.tail >>= Flow.functionResult)
        (s.assign cell (.bool bit)) := by
  have get : getNonProxyObj a s = .ok o s := by simp [getNonProxyObj, obj, plain]
  have dispatch : callFn (n + 5) (.obj a) .undef [] s =
      runLocalCall (callFn (n + 4)) (execStmts (n + 4)) (writer key target bit mode site) closed .undef [] s := by
    simp only [callFn, dispatchCall, dispatchCallWithDeferred, proxyCallTarget, inspectProxy,
      State.proxyOf, pure, M.bind_apply, obj, Option.bind_some, plain, get, code]
    rfl
  let inner := {closed with this := Val.undef}
  have write : execStmt (n + 3) inner (.expr (.assign (.var target) (.bool bit))) s =
      .ok .normal (s.assign cell (.bool bit)) := by
    change (((writeVar inner target (.bool bit) >>= fun _ => pure (Val.bool bit)) >>= fun _ => pure Flow.normal) s) = _
    simp only [writeVar, inner, capture, M.bind_apply, getState, live]
    rfl
  have enter : enterFunction (writer key target bit mode site) closed .undef [] .undef s = .ok inner s := by
    simp only [enterFunction, strictArgumentsBindings, newTargetBindings, args, nt, Bool.and_false, Bool.false_eq_true,
      ↓reduceIte]
    cases mode <;> rfl
  rw [dispatch]
  change ((enterFunction (writer key target bit mode site) closed .undef [] >>= fun env =>
    execStmts (n + 4) env (writer key target bit mode site).body >>= Flow.functionResult) s) = _
  rw [M.bind_apply, enter]
  change ((continueBody (execStmt (n + 3) inner (.expr (.assign (.var target) (.bool bit))))
    (execStmts (n + 3) inner mode.tail) >>= Flow.functionResult) s) = _
  simp only [continueBody, M.bind_apply, write]
  rfl

/-- Invoke the exported closure through evaluator dispatch. Its one write
uses the captured address, independent of the spelling printed there. -/
theorem invoke {mode : Exit} {a cell : Addr} {o : Obj} {key : DisplayKey} {target : Name}
    {closed : Env} {bit old : Bool}
    (obj : s.objAt a = some o) (plain : o.proxy = none)
    {site : Option (Nat × Nat)} (code : o.code = some (.closure (writer key target bit mode site) closed []))
    (capture : closed.vars.lookup target = some cell)
    (live : s.cellAt cell = some ⟨some (.bool old), true⟩)
    (pending : mode.Pending closed s.cellAt)
    (args : (freeStmts (writer key target bit mode site).body).contains "arguments" = false)
    (nt : (freeStmts (writer key target bit mode site).body).contains newTargetName = false)
    (n : Nat) :
    callFn (n + 5) (.obj a) .undef [] s = mode.finish (s.assign cell (.bool bit)) := by
  rw [invoke_tail obj plain code capture live args nt]
  let inner := {closed with this := Val.undef}
  cases mode with
  | normal | raise => rfl
  | tdz late =>
    obtain ⟨a, bound, uninit⟩ := pending
    have other : a ≠ cell := by
      intro same
      subst a
      simp [live] at uninit
    let after := s.assign cell (.bool bit)
    have read : readVar inner late after = Error.raiseNative .reference (diagnostic late) after := by
      simp only [readVar, inner, bound, M.bind_apply, getState, after, State.cellAt_assign_other _ _ _ _ other,
        uninit]
      rfl
    change (((readVar inner late >>= fun v => pure (Flow.ret v)) >>= fun flow =>
      match flow with
      | .normal => execStmts (n + 2) inner []
      | other => pure other) >>= Flow.functionResult) after = _
    change _ = Error.raiseNative .reference (diagnostic late) after
    rw [M.bind_apply, M.bind_apply, M.bind_apply, read]
    cases hp : Error.prototype? w.errorRealm (some .reference) <;> cases row : after.heap[after.region]? <;>
      simp only [Error.raiseNative, hp, M.bind_apply, alloc, row, throwErr, throwVal]

/-- Call the same closure after the late initializer. The return comes
from the other capture; the repeated assignment cannot affect it. -/
theorem invokeInitialized {a cell delayed : Addr} {o : Obj} {key : DisplayKey} {target late : Name}
    {closed : Env} {bit old value : Bool}
    (obj : s.objAt a = some o) (plain : o.proxy = none)
    {site : Option (Nat × Nat)} (code : o.code = some (.closure (writer key target bit (.tdz late) site) closed []))
    (capture : closed.vars.lookup target = some cell)
    (live : s.cellAt cell = some ⟨some (.bool old), true⟩)
    (bound : closed.vars.lookup late = some delayed) (other : delayed ≠ cell)
    (initialized : s.cellAt delayed = some ⟨some (.bool value), true⟩)
    (args : (freeStmts (writer key target bit (.tdz late) site).body).contains "arguments" = false)
    (nt : (freeStmts (writer key target bit (.tdz late) site).body).contains newTargetName = false)
    (n : Nat) :
    callFn (n + 5) (.obj a) .undef [] s = .ok (.bool value) (s.assign cell (.bool bit)) := by
  rw [invoke_tail obj plain code capture live args nt]
  let inner := {closed with this := Val.undef}
  let after := s.assign cell (.bool bit)
  have read : readVar inner late after = .ok (.bool value) after := by
    simp only [readVar, inner, bound, M.bind_apply, getState, after, State.cellAt_assign_other _ _ _ _ other,
      initialized]
    rfl
  change (((readVar inner late >>= fun v => pure (Flow.ret v)) >>= fun flow =>
    match flow with
    | .normal => execStmts (n + 2) inner []
    | other => pure other) >>= Flow.functionResult) after = _
  rw [M.bind_apply, M.bind_apply, M.bind_apply, read]
  rfl

/-- The actual callback request and reply conversion used by converse.
An abrupt exit carries the store at the throw. -/
theorem report {mode : Exit} {slot fuel : Nat} {a : Addr} {after : State w}
    (held : s.world.handed[slot]? = some a)
    (called : callFn fuel (.obj a) .undef [] s = mode.finish after) :
    (attempt (RetainedCallback.invoke fuel slot) >>= toldOf) s = mode.report after := by
  have resolve : fromW (.handle slot) s = .ok (.obj a) s := by simp [fromW, held]
  change (attempt (fromW (.handle slot) >>= fun fn => callFn fuel fn .undef [] >>= fun v =>
    toW v >>= fun out => pure (Told.value out)) >>= toldOf) s = _
  cases mode <;> simp only [attempt, M.bind_apply, resolve, called, Exit.finish] <;> try rfl
  cases hp : Error.prototype? w.errorRealm (some .reference) <;> cases row : after.heap[after.region]? <;>
    simp only [Exit.report, attempt, Error.raiseNative, hp, M.bind_apply, alloc, row, throwErr, throwVal]

end EsmSplit.Approaches.Operations.DisplayWriter

end
