module

public import Operations.SharedPrefix
public import EsmSplit.CoreJS.BindingUpdate
public import EsmSplit.CoreJS.OwnDataRead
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

open CoreJS.Machine in
/-- A checked prefix contains only hoisted declarations and Boolean lexical
initializers. Each statement gets the same budget, regardless of prefix length. -/
theorem initializeCells_machine {us : List LinkedUnit} {s t : State World.probe}
    (checked : initializeCells us s = some t) (w : World) (d : Display) (n : Nat) :
    Machine.runUnits (n + 5) us (linkState w d s) = .ok () (linkState w d t) := by
  induction us generalizing s with
  | nil => cases checked; rfl
  | cons u rest ih =>
    obtain ⟨id, stmt, env⟩ := u
    unfold initializeCells at checked
    split at checked
    · exact ih checked
    · split at checked
      · rename_i cell found
        have decl (x : Name) (b : Bool) :
            (Machine.execStmt (n + 5) env (.decl .let_ x (.bool b)) : M w Flow) =
              (initVar env x (.bool b) >>= fun _ => pure .normal) :=
          SharedPrefix.finish env .let_ x (.bool b) n
        rw [Machine.runUnits]
        simp only [CoreJS.inRegion, M.bind_apply, decl, initVar, found, setCell, modifyState]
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
    getProp (Machine.call n) (.obj a) (.str "name") s = .ok (.str (s.display.render key)) s :=
  readNameWith obj plain field _

open CoreJS.Machine in
/-- Dispatch costs one tick. The assignment and its statement frames
consume nine more, leaving six for the tail even at the smallest bound. -/
private theorem invoke_tail {mode : Exit} {a cell : Addr} {o : Obj} {key : DisplayKey} {target : Name}
    {closed : Env} {bit old : Bool}
    (obj : s.objAt a = some o) (plain : o.proxy = none)
    {site : Option (Nat × Nat)} (code : o.code = some (.closure (writer key target bit mode site) closed []))
    (capture : closed.vars.lookup target = some cell)
    (live : s.cellAt cell = some ⟨some (.bool old), true⟩)
    (args : (freeStmts (writer key target bit mode site).body).contains "arguments" = false)
    (nt : (freeStmts (writer key target bit mode site).body).contains newTargetName = false)
    (n : Nat) :
    Machine.call (n + 16) (.obj a) .undef [] s =
      ((Machine.run (n + 6) (.stmts {closed with this := .undef} mode.tail, []) >>= Ret.flow?) >>=
        Flow.functionResult) (s.assign cell (.bool bit)) := by
  let f := writer key target bit mode site
  have dispatch : Machine.call (n + 16) (.obj a) .undef [] s =
      suspendingLocalCall (Machine.call (n + 15)) (Machine.run (n + 15)) f closed .undef [] s := by
    simp only [Machine.call, Machine.dispatch, continuation?, getState, obj, Option.bind_some, code,
      dispatchCall, dispatchCallWithDeferred, proxyCallTarget, inspectProxy, State.proxyOf, plain,
      M.bind_apply, pure, getNonProxyObj, Option.isSome_none, Bool.false_eq_true, ↓reduceIte]
    rfl
  let inner := {closed with this := Val.undef}
  have write : writeVar inner target (.bool bit) s = .ok () (s.assign cell (.bool bit)) := by
    simp only [writeVar, inner, capture, M.bind_apply, getState, live]
    rfl
  have enter : enterFunction (writer key target bit mode site) closed .undef [] .undef s = .ok inner s := by
    simp only [enterFunction, strictArgumentsBindings, newTargetBindings, args, nt, Bool.and_false, Bool.false_eq_true,
      ↓reduceIte]
    cases mode <;> rfl
  have body : Machine.run (n + 15) (.stmts inner f.body, []) s =
      Machine.run (n + 6) (.stmts inner mode.tail, []) (s.assign cell (.bool bit)) := by
    let k : List Frame := [.exprStmt, .stmtsRest inner mode.tail]
    change ((Next.over k <$> guarded (do
      writeVar inner target (.bool bit)
      give (.val (.bool bit)))) >>= Machine.run (n + 8)) s = _
    simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, write]
    rfl
  rw [dispatch]
  change ((enterFunction f closed .undef [] >>= fun env =>
    (Machine.run (n + 15) (.stmts env f.body, []) >>= Ret.flow?) >>= Flow.functionResult) s) = _
  rw [M.bind_apply, enter]
  simp only [M.bind_apply, body]
  rfl

/-- Invoke the exported closure through machine dispatch. Its one write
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
    Machine.call (n + 16) (.obj a) .undef [] s = mode.finish (s.assign cell (.bool bit)) := by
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
    exact (RetainedCallback.returning (readVar inner late) inner n after).trans read

/-- The actual callback request and reply conversion used by Machine.converse.
An abrupt exit carries the store at the throw. -/
theorem report {mode : Exit} {slot fuel : Nat} {a : Addr} {after : State w}
    (held : s.world.handed[slot]? = some a)
    (called : Machine.call fuel (.obj a) .undef [] s = mode.finish after) :
    (attempt (RetainedCallback.invokeMachine fuel slot) >>= toldOf) s = mode.report after := by
  have resolve : fromW (.handle slot) s = .ok (.obj a) s := by simp [fromW, held]
  change (attempt (fromW (.handle slot) >>= fun fn => Machine.call fuel fn .undef [] >>= fun v =>
    toW v >>= fun out => pure (Told.value out)) >>= toldOf) s = _
  cases mode <;> simp only [attempt, M.bind_apply, resolve, called, Exit.finish] <;> try rfl
  cases hp : Error.prototype? w.errorRealm (some .reference) <;> cases row : after.heap[after.region]? <;>
    simp only [Exit.report, attempt, Error.raiseNative, hp, M.bind_apply, alloc, row, throwErr, throwVal]

end EsmSplit.Approaches.Operations.DisplayWriter

end
