module

public import EsmSplit.CoreJS.Modules.LinkWorld
public import EsmSplit.CoreJS.CellAssignment
import EsmSplit.CoreJS.Equivalence.SyntaxMatch
public import EsmSplit.CoreJS.Machine.Machine
import EsmSplit.CoreJS.Machine.MachineCall
import EsmSplit.CoreJS.BindingUpdate

public section

namespace CoreJS.ConstWriterEntry

open LinkedBehavior

/-- Check the actual linked units and the closure installed by hoisting.
The caller must rule out any other top-level statement or import effect. -/
structure Source (p : Program) where
  link : CheckedLink p World.probe []
  initId : Nat
  writerId : Nat
  env : Env
  writerEnv : Env
  x : Name
  n : Float
  m : Float
  label : DisplayName
  self : Bool
  site : Option (Nat × Nat)
  closed : Env
  target : Addr
  binding : Addr
  writable : Bool
  fn : Addr
  obj : Obj
  order : unitsOf link.linked = [
    (initId, .decl .const x (.num n), env),
    (writerId, .funDecl (.mk label .normal self [] [.expr (.assign (.var x) (.num m))] site), writerEnv)]
  dest : env.vars.lookup x = some target
  fresh : link.ready.cellAt target = some ⟨none, false⟩
  hoisted : writerEnv.vars.lookup label.spelling = some binding
  live : link.ready.cellAt binding = some ⟨some (.obj fn), writable⟩
  found : link.ready.objAt fn = some obj
  plain : obj.proxy = none
  code : obj.code = some (.closure (.mk label .normal self [] [.expr (.assign (.var x) (.num m))] site) closed [])
  captures : closed.vars.lookup x = some target
  notArguments : x ≠ "arguments"
  notTarget : x ≠ newTargetName

/-- Only accept an actual linked source with the checked initializer,
hoisted function and capture. A mutable binding or a call before the
initializer cannot receive this evidence. -/
def check? (p : Program) : Option (Source p) := do
  match linked : link p (initialState World.probe p.regions []) with
  | .ok modules ready =>
    let checked : CheckedLink p World.probe [] := ⟨modules, ready, linked⟩
    match order : unitsOf modules with
    | [(i, .decl .const x (.num n), env),
        (j, .funDecl (.mk label .normal self [] [.expr (.assign (.var y) (.num m))] site), writer)] =>
      let .isTrue name := decEq y x | none
      let .isFalse notArgs := decEq x "arguments" | none
      let .isFalse notNew := decEq x newTargetName | none
      let ⟨target, dest⟩ ← (env.vars.lookup x).attach
      let ⟨binding, hoisted⟩ ← (writer.vars.lookup label.spelling).attach
      match fresh : ready.cellAt target, live : ready.cellAt binding with
      | some ⟨none, false⟩, some ⟨some (.obj fn), writable⟩ =>
        let ⟨obj, found⟩ ← (ready.objAt fn).attach
        match plain : obj.proxy, code : obj.code with
        | none, some (.closure f closed []) =>
          let ⟨same⟩ ← SyntaxMatch.funcEq f
            (.mk label .normal self [] [.expr (.assign (.var x) (.num m))] site)
          let .isTrue captures := decEq (closed.vars.lookup x) (some target) | none
          return ⟨checked, i, j, env, writer, x, n, m, label, self, site, closed,
            target, binding, writable, fn, obj, by rw [name] at order; exact order,
            dest, fresh, hoisted, live, found, plain, by rw [same] at code; exact code, captures, notArgs, notNew⟩
        | _, _ => none
      | _, _ => none
    | _ => none
  | _ => none

variable {p : Program}

@[expose] def Source.after (h : Source p) (w : World) (d : Display) : State w :=
  { (linkState w d h.link.ready).assign h.target (.num h.n) with region := 0 }

theorem Source.machine (h : Source p) (w : World) (d : Display) (fuel : Nat) :
    Machine.runProgram w d fuel p =
      if fuel < 4 then .fuel else .ok () (h.after w d) := by
  simp only [Machine.runProgram, M.bind_apply, link_from_probe h.link, h.order]
  match fuel with
  | 0 | 1 | 2 => rfl
  | k+3 =>
    have step : (Machine.execStmt (k+3) h.env (.decl .const h.x (.num h.n)) : M w Flow) =
        (((Machine.Next.over [] <$> Machine.guarded
          (do initVar h.env h.x (.num h.n); Machine.give (.flow .normal))) >>=
            Machine.run k) >>= Machine.Ret.flow?) := by rfl
    simp only [Machine.runUnits, step, initVar, h.dest]
    cases k <;> rfl

theorem Source.initialized (h : Source p) (w : World) (d : Display) :
    (h.after w d).cellAt h.target = some ⟨some (.num h.n), false⟩ := by
  change ((linkState w d h.link.ready).assign _ _).cellAt h.target = _
  rw [State.cellAt_assign_self, show (linkState w d h.link.ready).cellAt h.target = _ from h.fresh]
  rfl

/-- The assignment target is resolved after entry. Import writes and
initialized immutable local writes fail at the same PutValue step. -/
theorem put {w : World} {s : State w} {inner : Env} {x : Name} {a : Addr} {v : Val}
    (bound : inner.vars.lookup x = some a) (live : s.cellAt a = some ⟨some v, false⟩)
    (call : Call w) (value : Val) :
    putRef call inner (.name x) value s = putRef call inner (.frozen x) value s := by
  simp only [putRef, writeVar, bound, M.bind_apply, getState, live]

private theorem enterWriter {x : Name} {label : DisplayName} {self : Bool} {m : Float}
    {site : Option (Nat × Nat)} {closed : Env}
    (notArguments : x ≠ "arguments") (notTarget : x ≠ newTargetName) (w : World) (args : List Val) :
    (enterFunction (.mk label .normal self [] [.expr (.assign (.var x) (.num m))] site)
      closed .undef args : M w Env) = pure {closed with this := .undef} := by
  have noArgs : (freeStmts [.expr (.assign (.var x) (.num m))]).contains "arguments" = false := by
    change [x].contains "arguments" = false
    simp [List.contains_eq_mem, Ne.symm notArguments]
  have noTarget : (freeStmts [.expr (.assign (.var x) (.num m))]).contains newTargetName = false := by
    change [x].contains newTargetName = false
    simp [List.contains_eq_mem, Ne.symm notTarget]
  simp only [enterFunction, strictArgumentsBindings, newTargetBindings, Func.kind, Func.body,
    noArgs, noTarget, Bool.and_false, Bool.false_eq_true, ↓reduceIte]
  rfl

theorem Source.entry (h : Source p) (w : World) (args : List Val) :
    (enterFunction (.mk h.label .normal h.self [] [.expr (.assign (.var h.x) (.num h.m))] h.site)
      h.closed .undef args : M w Env) = pure {h.closed with this := .undef} :=
  enterWriter h.notArguments h.notTarget w args

open Machine in
theorem machineAssignment {w : World} {s : State w} {inner : Env} {x : Name} {a : Addr} {v : Val}
    (bound : inner.vars.lookup x = some a) (live : s.cellAt a = some ⟨some v, false⟩)
    (m : Float) (stack : List Frame) (fuel : Nat) :
    Machine.run fuel (.expr inner (.assign (.var x) (.num m)), stack) s =
      Machine.run fuel (.expr inner (.assign (.frozen x) (.num m)), stack) s := by
  match fuel with
  | 0 | 1 | 2 | 3 | 4 => rfl
  | k+5 =>
    let finish (ref : Ref) : M w Ret := (Next.over stack <$> guarded (do
      putRef (Machine.call k) inner ref (.num m)
      give (.val (.num m)))) >>= Machine.run k
    change finish (.name x) s = finish (.frozen x) s
    simp only [finish, map_eq_pure_bind, guarded, attempt, M.bind_apply, put bound live]

/-- Replacing a captured const assignment with the frozen target also
preserves short runs and the pending exception handlers. -/
theorem Source.write (h : Source p) (w : World) (d : Display) (stack : List Machine.Frame) (fuel : Nat) :
    let inner := { h.closed with this := Val.undef }
    Machine.run fuel (.expr inner (.assign (.var h.x) (.num h.m)), stack) (h.after w d) =
      Machine.run fuel (.expr inner (.assign (.frozen h.x) (.num h.m)), stack) (h.after w d) :=
  machineAssignment (inner := { h.closed with this := Val.undef }) h.captures (h.initialized w d) h.m stack fuel

open Machine in
private theorem bodyResult {w : World} {s : State w} {inner : Env} {x : Name} {a : Addr} {v : Val}
    (bound : inner.vars.lookup x = some a) (live : s.cellAt a = some ⟨some v, false⟩)
    {t : Target} (form : t = .var x ∨ t = .frozen x) (m : Float) (k : Nat) :
    ((Machine.run k (.expr inner (.assign t (.num m)), [.exprStmt, .stmtsRest inner []]) >>=
      Ret.flow?) >>= Flow.functionResult) s =
      if k < 8 then .fuel else .throw (.error .type "assignment to constant variable") s := by
  have same : Machine.run k (.expr inner (.assign t (.num m)), [.exprStmt, .stmtsRest inner []]) s =
      Machine.run k (.expr inner (.assign (.frozen x) (.num m)), [.exprStmt, .stmtsRest inner []]) s := by
    rcases form with rfl | rfl
    · exact machineAssignment bound live m _ k
    · rfl
  simp only [M.bind_apply, same]
  match k with
  | 0 | 1 | 2 | 3 | 4 | 5 | 6 | 7 | _+8 => rfl

/-- Evaluate each actual writer in its own heap. The bound includes
dispatch, statement entry, assignment, and unwinding both frames. -/
theorem callWriter {w : World} {s : State w} {fn a : Addr} {o : Obj} {closed : Env}
    {x : Name} {label : DisplayName} {self : Bool} {m : Float} {site : Option (Nat × Nat)}
    {t : Target} {v : Val}
    (found : s.objAt fn = some o) (plain : o.proxy = none)
    (code : o.code = some (.closure (.mk label .normal self [] [.expr (.assign t (.num m))] site) closed []))
    (form : t = .var x ∨ t = .frozen x)
    (captures : closed.vars.lookup x = some a) (live : s.cellAt a = some ⟨some v, false⟩)
    (notArguments : x ≠ "arguments") (notTarget : x ≠ newTargetName) (args : List Val) (fuel : Nat) :
    Machine.call fuel (.obj fn) .undef args s =
      if fuel < 11 then .fuel else .throw (.error .type "assignment to constant variable") s := by
  cases fuel with
  | zero => rfl
  | succ n =>
    rw [Machine.call_local found plain code rfl rfl]
    let inner := {closed with this := Val.undef}
    have entry : (enterFunction (.mk label .normal self [] [.expr (.assign t (.num m))] site)
        closed .undef args : M w Env) = pure inner := by
      rcases form with rfl | rfl <;>
        exact enterWriter (label := label) (self := self) (site := site) (m := m)
          (closed := closed) notArguments notTarget w args
    simp only [Machine.suspendingLocalCall, Func.kind, FuncKind.isAsync, Bool.false_eq_true,
      ↓reduceIte, ordinaryCallBody, entry, pure_bind]
    match n with
    | 0 | 1 => rfl
    | k+2 =>
      simp only [show k + 2 + 1 < 11 ↔ k < 8 by omega]
      exact bodyResult (inner := inner) captures live form m k

/-- Resolve the hoisted binding *after* initializing the distinct const cell. -/
theorem Source.dispatch (h : Source p) (w : World) (d : Display) (args : List Val) (fuel : Nat) :
    (readVar h.writerEnv h.label.spelling >>= fun f => Machine.call fuel f .undef args) (h.after w d) =
      if fuel < 11 then .fuel else .throw (.error .type "assignment to constant variable") (h.after w d) := by
  have distinct : h.binding ≠ h.target := by
    intro eq
    have held := h.live
    rw [eq, h.fresh] at held
    cases held
  have held : (h.after w d).cellAt h.binding = some ⟨some (.obj h.fn), h.writable⟩ :=
    (State.cellAt_assign_other (linkState w d h.link.ready) h.target (.num h.n) h.binding distinct).trans h.live
  have read : readVar h.writerEnv h.label.spelling (h.after w d) = .ok (.obj h.fn) (h.after w d) := by
    simp only [readVar, h.hoisted, M.bind_apply, getState, held]
    rfl
  simp only [M.bind_apply, read]
  exact callWriter (s := h.after w d) h.found h.plain h.code (.inl rfl)
    h.captures (h.initialized w d) h.notArguments h.notTarget args fuel

end CoreJS.ConstWriterEntry

end
