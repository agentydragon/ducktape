module

public import EsmSplit.CoreJS.CallbackPrefix
public import EsmSplit.CoreJS.ExternalCall

@[expose] public section

namespace CoreJS.InterleavedCallbacks

open CallbackHandle HoistedFunctionLink RetainedCallback

/-- Two writers can give the same reply while setting different values. -/
def writer (name : String) (bit raised : Bool) : Func :=
  .mk (.fixed name) .normal false [] [
    .expr (.assign (.var "live") (.bool bit)),
    if raised then .throw (.str "written") else .ret (.str "written")]

structure Writer where
  slot : Nat
  addr : Addr
  name : String
  bit : Bool
  raised : Bool

def Writer.request (f : Writer) := Request.call (.handle f.slot) (.prim .undef) []

def Writer.report (f : Writer) : Told :=
  if f.raised then .threw (.prim (.str "written")) else .value (.prim (.str "written"))

variable {w : World} {s t : State w} {cell : Addr} {a b f : Writer} {msg pending : Told}

def Saved (s : State w) (cell : Addr) (f : Writer) : Prop :=
  ∃ o closed, Holds s f.slot f.addr o ∧ o.proxy = none ∧
    o.code = some (.closure (writer f.name f.bit f.raised) closed []) ∧ closed.vars.lookup "live" = some cell

theorem Saved.alias (left : Saved s cell a) (right : Saved s cell b) :
    a.slot = b.slot ↔ a.addr = b.addr := by
  obtain ⟨_, _, first, _⟩ := left
  obtain ⟨_, _, second, _⟩ := right
  exact first.sameSlot_iff second

open Machine in
/-- Dispatch the actual closure. Both exits keep exactly one write and
leave the heap, host state and canonical handle table unchanged. -/
theorem Saved.invoke {v : Val} (saved : Saved s cell f) (live : s.cellAt cell = some ⟨some v, true⟩)
    (n : Nat) :
    let next := s.assign cell (.bool f.bit)
    RetainedCallback.invokeMachine (n + 16) f.slot s =
      if f.raised then .throw (.str "written") next else .ok (.value (.prim (.str "written"))) next := by
  obtain ⟨o, closed, held, ordinary, code, capture⟩ := saved
  let fn := writer f.name f.bit f.raised
  let inner := { closed with this := Val.undef }
  let next := s.assign cell (.bool f.bit)
  have dispatch : Machine.call (n + 16) (.obj f.addr) .undef [] s =
      suspendingLocalCall (Machine.call (n + 15)) (Machine.run (n + 15)) fn closed .undef [] s := by
    simp only [Machine.call, Machine.dispatch, continuation?, getState, held.2, Option.bind_some, code,
      dispatchCall, dispatchCallWithDeferred, proxyCallTarget, inspectProxy, State.proxyOf, ordinary,
      M.bind_apply, pure, getNonProxyObj, Option.isSome_none, Bool.false_eq_true, ↓reduceIte]
    rfl
  have write : writeVar inner "live" (.bool f.bit) s = .ok () next := by
    simp only [writeVar, inner, capture, M.bind_apply, getState, live]
    rfl
  let exit := if f.raised then Stmt.throw (.str "written") else .ret (.str "written")
  have body : Machine.run (n + 15) (.stmts inner fn.body, []) s =
      Machine.run (n + 6) (.stmts inner [exit], []) next := by
    let k : List Frame := [.exprStmt, .stmtsRest inner [exit]]
    change ((Next.over k <$> guarded (do
      writeVar inner "live" (.bool f.bit)
      give (.val (.bool f.bit)))) >>= Machine.run (n + 8)) s = _
    simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, write]
    rfl
  have entered : enterFunction fn closed .undef [] .undef s = .ok inner s := by
    unfold fn
    cases f.raised <;> rfl
  have called : Machine.call (n + 16) (.obj f.addr) .undef [] s =
      if f.raised then .throw (.str "written") next else .ok (.str "written") next := by
    rw [dispatch]
    change ((enterFunction fn closed .undef [] >>= fun env =>
      (Machine.run (n + 15) (.stmts env fn.body, []) >>= Ret.flow?) >>= Flow.functionResult) s) = _
    rw [M.bind_apply, entered]
    simp only [M.bind_apply, body, exit]
    cases f.raised <;> rfl
  change ((fromW (.handle f.slot) >>= fun fn => Machine.call (n + 16) fn .undef [] >>= fun v =>
    toW v >>= fun out => pure (Told.value out)) s) = _
  simp only [M.bind_apply, held.resolve, called]
  cases f.raised <;> rfl

/-- A constraint on the world's own decisions, including which callback
it requests after each return or throw. No evaluator outcomes are assumed. -/
inductive Requests (w : World) (a b : Writer) : Told → w.σ → List Writer → Prop where
  | stop {msg st} : Requests w a b msg st []
  | call {msg st f next rest} (choice : f = a ∨ f = b)
      (ask : w.talk msg st = (f.request, next))
      (more : Requests w a b f.report next rest) : Requests w a b msg st (f :: rest)

/-- Each entry records the selected writer and the entire post-delivery
state. A singleton production prefix certifies the request, call and report. -/
inductive History (a b : Writer) (cell : Addr) :
    Nat → Told → State w → List (Writer × State w) → Told → State w → Prop where
  | stop {n msg s} : History a b cell n msg s [] msg s
  | call {n msg s f next rest pending t}
      (choice : f = a ∨ f = b)
      (step : CallbackPrefix f.slot (n + 1) msg s [(msg, f.request)] n f.report next)
      (left : Saved next cell a) (right : Saved next cell b)
      (written : next.cellAt cell = some ⟨some (.bool f.bit), true⟩)
      (more : History a b cell n f.report next rest pending t) :
      History a b cell (n + 1) msg s ((f, next) :: rest) pending t

/-- Every permitted finite interleaving runs. The residual host decision
may be a catch, propagation, another call, or no admissible answer. -/
theorem deliveries {fs : List Writer} {v : Val} (left : Saved s cell a) (right : Saved s cell b)
    (live : s.cellAt cell = some ⟨some v, true⟩) (asked : Requests w a b msg s.world.state fs) (n : Nat) :
    ∃ frames pending t, frames.map Prod.fst = fs ∧
      History a b cell (n + 16 + fs.length) msg s frames pending t ∧
      Machine.converse (n + 16 + fs.length) hostCode [] msg s = Machine.converse (n + 16) hostCode [] pending t := by
  induction fs generalizing s msg v with
  | nil => exact ⟨[], msg, s, rfl, .stop, rfl⟩
  | cons f fs ih =>
    cases asked with
    | @call _ _ _ st _ choice ask more =>
      let entered := withHostState s st
      let next := entered.assign cell (.bool f.bit)
      have saved : Saved entered cell f := choice.elim (fun h => h.symm ▸ left) (fun h => h.symm ▸ right)
      have called := saved.invoke live (n + fs.length)
      rw [show n + fs.length + 16 = n + 16 + fs.length by omega] at called
      have written : next.cellAt cell = some ⟨some (.bool f.bit), true⟩ :=
        assigned (s := entered) live (.bool f.bit)
      have step : CallbackPrefix f.slot (n + 16 + fs.length + 1) msg s
          [(msg, f.request)] (n + 16 + fs.length) f.report next := by
        have request : talk msg s = .ok f.request entered := by simp [talk_apply, ask, entered, withHostState]
        unfold RetainedCallback.invokeMachine at called
        cases raised : f.raised
        · refine .call (result := .ok (.value (.prim (.str "written")))) (next := next) request ?_ ?_ .here
          · simp only [attempt, called, next, raised, Bool.false_eq_true, ↓reduceIte]
          · simp only [Writer.report, raised, Bool.false_eq_true, ↓reduceIte]
            rfl
        · refine .call (result := .error (.str "written")) (next := next) request ?_ ?_ .here
          · simp only [attempt, called, next, raised, ↓reduceIte]
          · simp only [Writer.report, raised, ↓reduceIte]
            rfl
      obtain ⟨frames, last, t, order, steps, rest⟩ := ih (s := next) left right written more
      exact ⟨(f, next) :: frames, last, t, congrArg (List.cons f) order,
        .call choice step left right written steps, step.residual.trans rest⟩

theorem History.observed {n : Nat} {frames : List (Writer × State w)} {u : State w}
    (steps : History a b cell n msg s frames pending t) (event : (f, u) ∈ frames) :
    fromW (.handle f.slot) u = .ok (.obj f.addr) u ∧
      (a.slot = b.slot ↔ a.addr = b.addr) ∧ Saved u cell a ∧ Saved u cell b ∧
      u.cellAt cell = some ⟨some (.bool f.bit), true⟩ := by
  induction steps with
  | stop => cases event
  | call choice _ left right written _ ih =>
    rcases List.mem_cons.mp event with h | h
    · cases h
      have saved := choice.elim (fun h => h.symm ▸ left) (fun h => h.symm ▸ right)
      obtain ⟨_, _, held, _⟩ := saved
      exact ⟨held.resolve, left.alias right, left, right, written⟩
    · exact ih h

/-- Register an alias of the first writer. The machine reuses the saved
slot, and the host resumes at the last reported event in the actual state. -/
theorem call_residual {name : String} {fs : List Writer} {v : Val} (route : hostFallback s name a.addr)
    (left : Saved s cell a) (right : Saved s cell b) (live : s.cellAt cell = some ⟨some v, true⟩)
    (asked : Requests w a b (.host name (.prim .undef) [.handle a.slot] false) s.world.state fs) (n : Nat) :
    ∃ frames pending t, frames.map Prod.fst = fs ∧
      History a b cell (n + 16 + fs.length) (.host name (.prim .undef) [.handle a.slot] false)
        s frames pending t ∧
      Machine.call (n + 16 + fs.length + 1) (.host name) .undef [.obj a.addr] s =
        Machine.converse (n + 16) hostCode [] pending t := by
  obtain ⟨frames, last, final, order, history, rest⟩ := deliveries left right live asked n
  obtain ⟨_, _, held, _⟩ := left
  refine ⟨frames, last, final, order, history, Eq.trans ?_ rest⟩
  unfold hostFallback at route
  rw [ExternalCall.machine route]
  simp only [show (toW .undef : M w WVal) = pure (.prim .undef) from rfl,
    List.mapM_cons, List.mapM_nil, bind_assoc, pure_bind]
  erw [M.bind_apply, held.resend]

end CoreJS.InterleavedCallbacks

end
