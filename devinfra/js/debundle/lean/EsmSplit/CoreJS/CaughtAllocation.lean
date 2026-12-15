module

public import EsmSplit.CoreJS.Fuel
public import EsmSplit.CoreJS.KeptPivot
public import EsmSplit.CoreJS.LinkedCells
public import EsmSplit.CoreJS.PrefixProjection
public import EsmSplit.CoreJS.ThrowPivot

public section

namespace CoreJS.CaughtAllocation

open LinkedBehavior
variable {w : World}

def handler (x y : Name) : Stmt :=
  .tryCatch (.block [.throw (.var x)]) (some y) (.block [.ret (.var y)])

def body (x y : Name) (e : Expr) : List Stmt :=
  [.decl .let_ x e, handler x y]

private theorem readHead (env : Env) (x : Name) (s : State w) (a : Addr) (v : Val)
    (bound : s.cellAt a = some ⟨some v, true⟩) :
    readVar {env with vars := (x,a) :: env.vars} x s = .ok v s := by
  simp [readVar, M.bind_apply, getState, bound, List.lookup, pure]

private theorem caught (n : Nat) (x y : Name) (s : State w) (env : Env) (v : Val)
    (read : readVar env x s = .ok v s) (size : Sized s) :
    ∃ t, execStmt (n + 5) env (handler x y) s = .ok (.ret v) t := by
  obtain ⟨a, t, created, _, _⟩ := total_newCell ⟨some v, true⟩ s size
  have readY := readHead env y t a v (newCell_value created)
  refine ⟨t, ?_⟩
  rw [handler, execStmt_tryCatch]
  have thrown : execStmt (n+4) env (.block [.throw (.var x)]) s = .throw v s := by
    change ((readVar env x >>= fun a => throwVal a) >>= fun f =>
      match (f : Flow) with | .normal => pure .normal | j => pure j) s = _
    simp [M.bind_apply, read, throwVal]
  have returned : execStmt (n+4) {env with vars := (y,a) :: env.vars} (.block [.ret (.var y)]) t =
      .ok (.ret v) t := by
    change ((readVar {env with vars := (y,a) :: env.vars} y >>= fun a => pure (Flow.ret a)) >>= fun f =>
      match f with | .normal => pure .normal | j => pure j) t = _
    rw [M.bind_apply, M.bind_apply, readY]; rfl
  have declared : declare env [(y, ⟨some v, true⟩)] s =
      .ok {env with vars := (y,a) :: env.vars} t := by
    rw [declare, M.bind_apply, newCells, M.bind_apply, created]; rfl
  simp only [M.bind_apply, attempt, thrown, declared, returned]

theorem completes (n : Nat) (x y : Name) (e : Expr) (env : Env) (s : State w) (a : Addr) (fresh : s.cellAt a = some ⟨none, true⟩)
    (size : Sized s) (total : e.total = true) (allocs : e.allocOnly = true)
    (reads : e.readsNow = []) (keys : e.keyReads = []) (need : e.need ≤ n + 5) :
    ∃ v t, execStmts (n + 7) {env with vars := (x,a) :: env.vars} (body x y e) s = .ok (.ret v) t := by
  let inner := {env with vars := (x,a) :: env.vars}
  obtain ⟨v, t, eval, ht⟩ := (total_completes (W := w) (n + 5)).1 inner e s total allocs need size
    (by simp [Initialized, reads]) (by simp [Keyed, keys])
  have keep := allocOnly_extends allocs (n + 5) inner s
  rw [eval] at keep
  change Extends s t at keep
  have written := keep.cells _ _ fresh
  have live := readHead env x (t.assign a v) a v (by rw [State.cellAt_assign_self, written]; rfl)
  obtain ⟨_, u, hu, su, _⟩ := total_setCell a v t ht
  change Res.ok () (t.assign a v) = _ at hu
  cases hu
  obtain ⟨final, finish⟩ := caught n x y _ inner v live su
  refine ⟨v, final, ?_⟩
  change execStmts (n + 7) inner (body x y e) s = _
  have init : initVar inner x v t = .ok () (t.assign a v) := by
    simp [inner, initVar, List.lookup]; rfl
  have decl : execStmt (n + 6) inner (.decl .let_ x e) s = .ok .normal (t.assign a v) := by
    change (evalExpr (n+5) inner e >>= fun v => initVar inner x v >>= fun _ => pure Flow.normal) s = _
    rw [M.bind_apply, eval]
    change (initVar inner x v >>= fun _ => pure Flow.normal) t = _
    rw [M.bind_apply, init]; rfl
  rw [body, execStmts, continueBody, M.bind_apply, decl]
  change execStmts (n+6) inner [handler x y] (t.assign a v) = _
  rw [execStmts, continueBody, M.bind_apply, finish]; rfl

private def arrow (name : DisplayName) (x y : Name) (e : Expr) : Func :=
  .mk name .arrow false [] (body x y e)

private theorem localCall (n : Nat) (x y : Name) (name : DisplayName) (e : Expr)
    (env : Env) (s : State w) (size : Sized s) (total : e.total = true) (allocs : e.allocOnly = true)
    (reads : e.readsNow = []) (keys : e.keyReads = []) (need : e.need ≤ n + 5) :
    ∃ v t, runLocalCall (callFn (n+7)) (execStmts (n+7)) (arrow name x y e) env .undef [] s = .ok v t := by
  obtain ⟨a, u, created, su, _⟩ := total_newCell ⟨none, true⟩ s size
  obtain ⟨v, t, ran⟩ := completes n x y e env u a (newCell_value created) su total allocs reads keys need
  have entered : enterFunction (arrow name x y e) env .undef [] .undef s =
      .ok {env with vars := (x,a) :: env.vars} u := by
    have declared : declare env [(x, ⟨none, true⟩)] s =
        .ok {env with vars := (x,a) :: env.vars} u := by
      rw [declare, M.bind_apply, newCells, M.bind_apply, created]; rfl
    change (declare env [(x, ⟨none, true⟩)] >>= fun inner => pure inner) s = _
    rw [M.bind_apply, declared]; rfl
  refine ⟨v, t, ?_⟩
  change (enterFunction (arrow name x y e) env .undef [] >>= fun inner =>
    execStmts (n+7) inner (body x y e) >>= Flow.functionResult) s = _
  rw [M.bind_apply, entered]
  simp only [M.bind_apply, ran]
  rfl

private def closure (env : Env) (f : Func) : Obj :=
  { proto := some f.intrinsicProto, code := some (.closure f (env.capture f.closes) []),
    props := [("length", .data (.num (Float.ofNat f.length)) false false true),
      ("name", f.display.property)] }

private theorem invoked (n : Nat) (x y : Name) (name : DisplayName) (e : Expr)
    (env : Env) (s : State w) (size : Sized s) (total : e.total = true) (allocs : e.allocOnly = true)
    (reads : e.readsNow = []) (keys : e.keyReads = []) (need : e.need ≤ n + 5) :
    ∃ t, execStmt (n+10) env (.expr (.call (.func (arrow name x y e)) [])) s = .ok .normal t := by
  let f := arrow name x y e
  obtain ⟨a, u, created, su, _⟩ := total_alloc (closure env f) s size
  have obj : u.objAt a = some (closure env f) := by
    unfold alloc at created
    split at created <;> try contradiction
    rename_i row get
    cases created
    rw [objAt_push get]
    simp
  have made : makeFunc env f f.display s = .ok (.obj a) u := by
    change (alloc (closure env f) >>= fun a => pure (Val.obj a)) s = _
    rw [M.bind_apply, created]; rfl
  have target : proxyCallTarget (.obj a) u = .ok (.obj a) u := by
    simp [proxyCallTarget, inspectProxy, State.proxyOf, M.bind_apply, obj, closure, pure]
  have get : getNonProxyObj a u = .ok (closure env f) u := by
    simp [getNonProxyObj, obj, closure]
  obtain ⟨v, t, ran⟩ := localCall n x y name e (env.capture f.closes) u su total allocs reads keys need
  have call : callFn (n+8) (.obj a) .undef [] u = .ok v t := by
    simp only [callFn, dispatchCall, dispatchCallWithDeferred, M.bind_apply, target, get,
      closure, Func.kind, Func.opaqueBody, f, arrow]
    exact ran
  refine ⟨t, ?_⟩
  change ((makeFunc env f >>= fun c => callFn (n+8) c .undef []) >>= fun _ => pure Flow.normal) s = _
  rw [M.bind_apply, M.bind_apply, made]
  simp only [call]; rfl

/- The witness is used only to exclude other outcomes by fuel monotonicity.
The exact bound at which a unit first completes need never be computed. -/
private def Finishes (ready : State World.probe) (u : LinkedUnit) : Prop :=
  ∃ bound, ∀ w display n, bound ≤ n → ∀ pre (s : State w),
    runUnits n pre (linkState w display ready) = .ok () s → ∃ f t, unitStep n u s = .ok f t

private theorem sized {ready : State World.probe} {i : Nat}
    (rows : i+1 < ready.heap.size ∧ i+1 < ready.cells.size)
    {display n pre} {s : State w} (ran : runUnits n pre (linkState w display ready) = .ok () s) :
    Sized {s with region := i+1} := by
  obtain ⟨heap, cells⟩ := runUnits_preservesRegionCounts ran
  exact ⟨by change (s.heap[i+1]?).isSome; simp [heap, linkState, rows.1],
    by change (s.cells[i+1]?).isSome; simp [cells, linkState, rows.2], Nat.succ_ne_zero _⟩

private def closed (e : Expr) : Prop :=
  e.total = true ∧ e.allocOnly = true ∧ e.readsNow = [] ∧ e.keyReads = []

private instance (e : Expr) : Decidable (closed e) := by unfold closed; infer_instance

/-- A discarded array can still allocate or exhaust fuel. Require eventual
completion in its own region before using the normal-run exchange proof. -/
private def discardedArray? (ready : State World.probe) :
    (u : LinkedUnit) → Option (PLift (Finishes ready u))
  | (id, .expr (.arr es), env) =>
    if ok : closed (.arr es) ∧ id+1 < ready.heap.size ∧ id+1 < ready.cells.size then
      some ⟨by
        obtain ⟨⟨total, allocs, reads, keys⟩, rows⟩ := ok
        refine ⟨(Expr.arr es).need + 1, ?_⟩
        intro w display n hn pre s ran
        cases n with
        | zero => omega
        | succ n =>
          obtain ⟨v, t, eval, _⟩ := (total_completes (W := w) n).1 env (.arr es) _ total allocs
            (by omega) (sized rows ran) (by simp [Initialized, reads]) (by simp [Keyed, keys])
          exact ⟨.normal, _, runUnit_of (by simp only [execStmt, M.bind_apply, eval]; rfl)⟩⟩
    else none
  | _ => none

private def call? (ready : State World.probe) : (u : LinkedUnit) → Option (PLift (Finishes ready u))
  | (id, .expr (.call (.func (.mk name .arrow false [] [.decl .let_ x e,
      .tryCatch (.block [.throw (.var z)]) (some y) (.block [.ret (.var r)])])) []), env) =>
    if ok : x = z ∧ y = r ∧ closed e ∧ id+1 < ready.heap.size ∧ id+1 < ready.cells.size then
      some ⟨by
        obtain ⟨rfl, rfl, ⟨total, allocs, reads, keys⟩, rows⟩ := ok
        refine ⟨e.need + 10, ?_⟩
        intro w display n hn pre s ran
        obtain ⟨k, rfl⟩ := Nat.exists_eq_add_of_le hn
        rw [show e.need + 10 + k = e.need + k + 10 by omega] at *
        obtain ⟨t, done⟩ := invoked (e.need+k) x y name e env _ (sized rows ran)
          total allocs reads keys (by omega)
        exact ⟨_, _, runUnit_of done⟩⟩
    else none
  | _ => none

private def init? (ready : State World.probe) : (u : LinkedUnit) → Option (PLift (Finishes ready u))
  | (id, .decl .const x e, env) =>
    if ok : closed e ∧ (env.vars.lookup x).isSome ∧
        id+1 < ready.heap.size ∧ id+1 < ready.cells.size then
      some ⟨by
        obtain ⟨⟨total, allocs, reads, keys⟩, linked, rows⟩ := ok
        refine ⟨e.need + 1, ?_⟩
        intro w display n hn pre s ran
        cases n with
        | zero => omega
        | succ n =>
          obtain ⟨v, t, eval, ht⟩ := (total_completes (W := w) n).1 env e _ total allocs
            (by omega) (sized rows ran) (by simp [Initialized, reads]) (by simp [Keyed, keys])
          have keep := allocOnly_extends allocs n env {s with region := id+1}
          rw [eval] at keep
          obtain ⟨a, ha⟩ := Option.isSome_iff_exists.mp linked
          obtain ⟨f, u, done, _⟩ := decl_finish (kind := .const) (x := x) eval ht keep
            ⟨a, ha, nofun⟩
          exact ⟨_, _, runUnit_of done⟩⟩
    else none
  | _ => none

private def Ends (ready : State World.probe) (us : List LinkedUnit) : Prop :=
  ∃ bound, ∀ w display n, bound ≤ n → ∃ t, runUnits n us (linkState w display ready) = .ok () t

private theorem extend {ready : State World.probe} {us : List LinkedUnit} {u : LinkedUnit}
    (pre : Ends ready us) (one : Finishes ready u) : Ends ready (us ++ [u]) := by
  obtain ⟨a, first⟩ := pre
  obtain ⟨b, next⟩ := one
  refine ⟨max a b, ?_⟩
  intro w display n hn
  obtain ⟨s, ran⟩ := first w display n (by omega)
  obtain ⟨f, t, step⟩ := next w display n (by omega) us s ran
  refine ⟨t, ?_⟩
  simp only [runUnits_append, M.bind_apply, ran, runUnits_cons_apply, step]
  rfl

private def prefix? (ready : State World.probe) : (us : List LinkedUnit) → Option (PLift (Ends ready us))
  | [] => some ⟨⟨0, fun _ _ _ _ => ⟨_, rfl⟩⟩⟩
  | [u] => do
    let ⟨done⟩ ← init? ready u
    return ⟨extend (us := []) ⟨0, fun _ _ _ _ => ⟨_, rfl⟩⟩ done⟩
  | _ => none

abbrev EqualRuns (ready : State World.probe) (a b : List LinkedUnit) :=
  ∀ w display n, runUnits n a (linkState w display ready) = runUnits n b (linkState w display ready)

/-- Once one schedule eventually completes, monotonicity excludes every
smaller-budget outcome except that success or fuel. The pointwise normal
equivalence rules out success on just one side, including at the first
budget that finishes. -/
theorem exactOfNormal {a b : List LinkedUnit} {s : State w}
    (normal : ∀ n t, runUnits n a s = .ok () t ↔ runUnits n b s = .ok () t)
    (done : ∃ bound, ∀ n, bound ≤ n → ∃ t, runUnits n b s = .ok () t) (n : Nat) :
    runUnits n a s = runUnits n b s := by
  obtain ⟨bound, finishes⟩ := done
  obtain ⟨t, right⟩ := finishes (max n bound) (Nat.le_max_right _ _)
  have left := (normal _ _).mpr right
  rcases runUnits_le (Nat.le_max_left n bound) a s with h | h
  · rcases runUnits_le (Nat.le_max_left n bound) b s with k | k
    · exact h.trans k.symm
    · rw [k.trans right, (normal _ _).mpr (k.trans right)]
  · exact (h.trans left).trans ((normal _ _).mp (h.trans left)).symm

private def projected? (ready : State World.probe) (pre : List LinkedUnit) (call pivot : LinkedUnit) :
    Option (PLift (EqualRuns ready (pre ++ [call, pivot]) (pre ++ [pivot, call]))) := do
  let ⟨last⟩ ← call? ready call <|> discardedArray? ready call
  let ⟨first⟩ ← init? ready pivot
  let ⟨before⟩ ← prefix? ready pre
  let ⟨loc⟩ ← checkedLocal? [] pivot
  let ⟨window⟩ ← (checkWindow ready (Thunk.mk fun _ => none) (PreparedUnit.ofUnits pre)
    [PreparedUnit.ofUnit call] pivot).toOption
  return ⟨by
    obtain ⟨A, frame⟩ := window
    rw [PreparedUnit.ofUnits_units] at frame
    obtain ⟨bound, done⟩ := extend (extend before first) last
    intro w display n
    apply exactOfNormal _ _ n
    · intro fuel t
      have normal := keptPivot_move (suffix := []) fuel t (loc w (by simp [HostPromise.Worlds]) fuel)
        (frame.forWorld w display)
      simpa [PreparedUnit.ofUnit, List.append_assoc] using normal
    · exact ⟨bound, fun m hm => by simpa using done w display m hm⟩⟩

private theorem withTail {ready : State World.probe} {a b : List LinkedUnit}
    (same : EqualRuns ready a b) (u : LinkedUnit) : EqualRuns ready (a ++ [u]) (b ++ [u]) := by
  intro w display n
  simp only [runUnits_append, M.bind_apply, same]

/-- The call may clear record facts. First commute it back before the
producer, project that schedule, then check both adjacent exchanges.
All three steps relate full states, including the local cells. -/
private def throughProducer? (ready : State World.probe) (producer call read : LinkedUnit) :
    Option (PLift (EqualRuns ready [producer,call,read] [producer,read,call])) := do
  let ⟨original⟩ ← projected? ready [] call producer
  let ⟨left, ⟨source⟩⟩ := PrefixProjection.prepareExact {} ready [call,producer,read]
  let ⟨right, ⟨candidate⟩⟩ := PrefixProjection.prepareExact {} ready [producer,read,call]
  match split : left with
  | [c,p,r] =>
    let ⟨first⟩ ← projected? ready [] c p
    let ⟨second⟩ ← projected? ready [p] c r
    let ⟨same⟩ ← sameUnits? [p,r,c] right
    return ⟨by
      intro w display n
      exact (withTail original read w display n).symm.trans ((source w display n).trans (by
        rw [split, candidate]
        exact (withTail first r w display n).trans
          ((second w display n).trans (congrFun (runUnits_same n same) _))))⟩
  | _ => none

/-- Project both orders independently. A producer may justify a nested own
read in the array initializer only when the projection holds at every fuel. -/
private def arrayExchange? (ready : State World.probe) (producer discard read : LinkedUnit) :
    Option (PLift (EqualRuns ready [producer, discard, read] [producer, read, discard])) := do
  guard (read.stmt matches .decl .const _ (.arr _))
  let ⟨left, ⟨source⟩⟩ := PrefixProjection.prepareExact {} ready [producer, discard, read]
  let ⟨right, ⟨candidate⟩⟩ := PrefixProjection.prepareExact {} ready [producer, read, discard]
  match split : left with
  | [p, d, r] =>
    let ⟨exchange⟩ ← projected? ready [p] d r
    let ⟨same⟩ ← sameUnits? [p, r, d] right
    return ⟨by
      intro w display n
      rw [source, candidate, split]
      exact (exchange w display n).trans (congrFun (runUnits_same n same) _)⟩
  | _ => none

def check? (ready : State World.probe) (pre : List LinkedUnit) (a b : LinkedUnit) :
    Option (PLift (EqualRuns ready (pre ++ [a,b]) (pre ++ [b,a]))) := do
  if a.stmt matches .expr (.arr _) then
    match h : pre with
    | [p] => return ← (h.symm ▸ arrayExchange? ready p a b)
    | _ => return ← none
  guard (a.stmt matches .expr (.call (.func _) []))
  match h : pre with
  | [] => h.symm ▸ projected? ready [] a b
  | [p] => h.symm ▸ throughProducer? ready p a b
  | _ => none

end CoreJS.CaughtAllocation
end
