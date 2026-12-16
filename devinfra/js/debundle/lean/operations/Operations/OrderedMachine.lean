module

public import Operations.GraphTrace
public import Operations.OrderedCall
public import Operations.OrderedGlobalRead
public import EsmSplit.CoreJS.LiteralValue
public import EsmSplit.CoreJS.Machine
public import EsmSplit.CoreJS.SuspendingEquivalence

@[expose] public section

namespace EsmSplit.Approaches.Operations.OrderedMachine

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink

variable {w : World}

private theorem inert_step {u : LinkedUnit} (idle : u.stmt.inert = true) (n : Nat) :
    (inRegion u.id (Machine.execStmt true (n + 2) u.env u.stmt) : M w Flow) =
      fun s => .ok .normal {s with region := 0} := by
  obtain ⟨id, stmt, env⟩ := u
  cases stmt with
  | varDecl _ | funDecl _ => rfl
  | «opaque» code decls funs free action =>
    simp only [Stmt.inert] at idle
    cases decls with
    | nil =>
      cases action with
      | closures fs => cases fs with
        | nil => rfl
        | cons => simp at idle
      | world => simp at idle
    | cons => simp at idle
  | _ => simp [Stmt.inert] at idle

/-- Inert statements cost two machine ticks (enter and return). -/
theorem filter_inert (n : Nat) (us : List LinkedUnit) (s : State w) (root : s.region = 0) :
    Machine.runUnits true (n + 2) us s =
      Machine.runUnits true (n + 2) (us.filter fun u => !u.stmt.inert) s := by
  induction us generalizing s with
  | nil => rfl
  | cons u us ih =>
    obtain ⟨id, stmt, env⟩ := u
    cases idle : stmt.inert with
    | true =>
      have step := inert_step (w := w) (u := (id, stmt, env)) idle n
      simp only [LinkedUnit.id, LinkedUnit.stmt, LinkedUnit.env] at step
      have reset : {s with region := 0} = s := by cases s; simp_all
      simp only [Machine.runUnits, step, List.filter_cons, idle,
        Bool.not_true, Bool.false_eq_true, ↓reduceIte]
      change Machine.runUnits true (n + 2) us { s with region := 0 } = _
      rw [reset]
      exact ih s root
    | false =>
      simp only [List.filter_cons, idle, Bool.not_false, ↓reduceIte, Machine.runUnits, M.bind_apply]
      cases h : inRegion id (Machine.execStmt true (n + 2) env stmt) s with
      | ok f next =>
        obtain ⟨_, _, rfl⟩ := inRegion_ok_state h
        exact ih _ rfl
      | _ => rfl

open Machine

theorem direct_same {env env' : Env} {x f : Name} (h : env.vars.lookup x = env'.vars.lookup x)
    (read : env.vars.lookup f = env'.vars.lookup f) (n : Nat) :
    (Machine.execStmt true (n + 8) env (.decl .const x (.call (.var f) [])) : M w Flow) =
      Machine.execStmt true (n + 8) env' (.decl .const x (.call (.var f) [])) :=
  OrderedCall.declaration h read (.inl rfl) .const (n+6)

/-- A primitive literal puts its value directly on the declaration frame. -/
private theorem literalTwo {e : Expr} {v : Val} (hit : e.literalValue? = some v)
    (env : Env) (kind : DeclKind) (x : Name) (n : Nat) :
    (Machine.execStmt true (n+2) env (.decl kind x e) : M w Flow) =
      (Machine.run true n (.ret (.val v), [.declStmt env kind x]) >>= Ret.flow?) := by
  cases e <;> simp only [Expr.literalValue?, Option.some.injEq, reduceCtorEq] at hit <;> subst hit <;> rfl

theorem literal {e : Expr} {v : Val} (hit : e.literalValue? = some v)
    (env : Env) (kind : DeclKind) (x : Name) (n : Nat) :
    (Machine.execStmt true (n+8) env (.decl kind x e) : M w Flow) =
      (Machine.run true (n+6) (.ret (.val v), [.declStmt env kind x]) >>= Ret.flow?) :=
  literalTwo hit env kind x (n+6)

def elements? : List Expr → Option (List Val)
  | [] => some []
  | e :: es => do return (← e.literalValue?) :: (← elements? es)

/-- Literal arguments use four transitions each and one for the empty tail.
Truncated subtraction also captures exhaustion on the way to the frame. -/
private theorem arguments {es : List Expr} {vs : List Val} (hit : elements? es = some vs)
    (env : Env) (k : List Frame) (n : Nat) :
    (Machine.run true n (.args env es, k) : M w Ret) =
      Machine.run true (n - (4 * vs.length + 1)) (.ret (.vals vs), k) := by
  induction es generalizing vs k n with
  | nil =>
    simp only [elements?, Option.some.injEq] at hit
    subst vs
    cases n <;> rfl
  | cons e es ih =>
    simp only [elements?, bind, Option.bind_eq_some_iff, pure, Option.some.injEq] at hit
    obtain ⟨v, lit, tail, rest, rfl⟩ := hit
    match n with
    | 0 | 1 | 2 =>
      rw [List.length_cons, Nat.sub_eq_zero_of_le (by omega)]
      cases e <;> simp only [Expr.literalValue?, reduceCtorEq] at lit <;> rfl
    | n + 3 =>
      have head : (Machine.run true (n+3) (.args env (e :: es), k) : M w Ret) =
          Machine.run true n (.args env es, .argTail [v] :: k) := by
        cases e <;> simp only [Expr.literalValue?, Option.some.injEq, reduceCtorEq] at lit <;> subst lit <;> rfl
      rw [head, ih rest, List.length_cons,
        show n + 3 - (4 * (tail.length + 1) + 1) = n - (4 * tail.length + 1) - 1 by omega]
      cases n - (4 * tail.length + 1) with
      | zero => rfl
      | succ =>
        match tail with
        | [] | [_] | _ :: _ :: _ => rfl

def array? : Expr → Option (Nat × Obj)
  | .arr es => do
    let vs ← elements? es
    return (4 * vs.length + 1, arrayObject vs)
  | .prim (.sparseArray holes) es => do
    let vs ← elements? es
    return (4 * vs.length + 1, sparseArrayObject holes vs)
  | _ => none

def arrayRun (env : Env) (kind : DeclKind) (x : Name) (o : Obj) : Nat → M w Ret
  | 0 => outOfFuel
  | n+1 => do
    let a ← alloc o
    Machine.run true n (.ret (.val (.obj a)), [.declStmt env kind x])

theorem arrayDecl {e : Expr} {cost : Nat} {o : Obj} (hit : array? e = some (cost, o))
    (env : Env) (kind : DeclKind) (x : Name) (n : Nat) :
    (Machine.execStmt true (n+2) env (.decl kind x e) : M w Flow) =
      (arrayRun env kind x o (n - cost) >>= Ret.flow?) := by
  unfold array? at hit
  split at hit
  all_goals try contradiction
  all_goals
    rename_i es
    simp only [bind, Option.bind_eq_some_iff, pure, Option.some.injEq, Prod.mk.injEq] at hit
    obtain ⟨vs, vals, rfl, rfl⟩ := hit
    unfold Machine.execStmt
    apply M.bind_congr _ (fun _ => rfl)
    first
    | change Machine.run true n (.args env es, [.arrayDone, .declStmt env kind x]) = _
    | change Machine.run true n (.args env es, [.primArgs (.sparseArray _), .declStmt env kind x]) = _
    rw [arguments vals]
    cases n - (4 * vs.length + 1) with
    | zero => rfl
    | succ m =>
      have step (obj : Obj) (next : M w Machine.Next)
          (eq : next = do Machine.give (.val (.obj (← alloc obj)))) :
          (Machine.Next.over [.declStmt env kind x] <$> Machine.guarded next >>= Machine.run true m) =
            arrayRun env kind x obj (m+1) := by
        funext s
        simp only [eq, map_eq_pure_bind, Machine.guarded, attempt, M.bind_apply, arrayRun, alloc]
        cases s.heap[s.region]? <;> rfl
      have sparse (obj : Obj) :
          (do Machine.give (.val (← Val.obj <$> alloc obj)) : M w Machine.Next) =
            (do Machine.give (.val (.obj (← alloc obj)))) := by
        simp only [map_eq_pure_bind, bind_assoc, pure_bind]
      match vs with
      | [] | [_] | _ :: _ :: _ => first | exact step _ _ rfl | exact step _ _ (sparse _)

/-- A singleton lexical element reads its live cell before allocating.
A throw unwinds the argument, array and declaration frames. -/
theorem readArray (env : Env) (x source : Name) (n : Nat) :
    (Machine.execStmt true (n+8) env (.decl .const x (.arr [.var source])) : M w Flow) =
      ((readVar env source >>= fun v => arrayRun env .const x (arrayObject [v]) (n+1)) >>= Ret.flow?) := by
  unfold Machine.execStmt
  apply M.bind_congr _ (fun _ => rfl)
  let k := [Frame.argHead env false [], .arrayDone, .declStmt env .const x]
  change (Next.over k <$> guarded (do give (.val (← readVar env source))) >>=
    Machine.run true (n+4)) = _
  funext s
  simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply]
  cases readVar env source s with
  | ok v t =>
    change (Next.over [.declStmt env .const x] <$> guarded
      (do give (.val (.obj (← alloc (arrayObject [v]))))) >>= Machine.run true n) t = _
    simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, arrayRun, alloc]
    cases t.heap[t.region]? <;> rfl
  | _ => rfl

private theorem readArraySame {env env' : Env} {x source : Name}
    (dest : env.vars.lookup x = env'.vars.lookup x)
    (src : env.vars.lookup source = env'.vars.lookup source) (n : Nat) :
    (Machine.execStmt true (n+2) env (.decl .const x (.arr [.var source])) : M w Flow) =
      Machine.execStmt true (n+2) env' (.decl .const x (.arr [.var source])) := by
  match n with
  | 0 | 1 => rfl
  | 2 | 3 | 4 | 5 =>
    unfold Machine.execStmt
    apply M.bind_congr _ (fun _ => rfl)
    let k (e : Env) := [Frame.argHead e false [], .arrayDone, .declStmt e .const x]
    change (Next.over (k env) <$> guarded (do give (.val (← readVar env source))) >>=
      Machine.run true _) = (Next.over (k env') <$> guarded (do give (.val (← readVar env' source))) >>=
      Machine.run true _)
    rw [readVar_agree src]
    exact OrderedGlobalRead.resumeRead _ _ _ _ (fun _ => rfl) (fun _ => rfl)
  | n+6 =>
    rw [readArray, readArray, readVar_agree src]
    simp only [arrayRun, OrderedGlobalRead.finish dest]

/-- The machine keeps whole environments on its stack. Where an
environment changes, check the small top-level grammar proved below.
Equal environments permit arbitrary statements (e.g. template providers). -/
def supported (stmt : Stmt) : Bool :=
  OrderedCall.supported stmt || match stmt with
  | .decl .const _ (.arr [.var _]) => true
  | .decl kind x e => (array? e).isSome || (e.literalValue?.isSome || OrderedGlobalRead.live (.decl kind x e))
  | _ => false

def compatible : List LinkedUnit → List LinkedUnit → Bool
  | [], [] => true
  | u :: us, v :: vs => (decide (u.env = v.env) || supported u.stmt) && compatible us vs
  | _, _ => false

private theorem statement {env env' : Env} {stmt : Stmt}
    (agree : Agree stmt.free env env') (ok : supported stmt = true) (n : Nat) :
    (Machine.execStmt true (n+2) env stmt : M w Flow) = Machine.execStmt true (n+2) env' stmt := by
  unfold supported at ok
  rcases Bool.or_eq_true_iff.mp ok with call | ok
  · exact OrderedCall.same agree call n
  split at ok
  · exact readArraySame (agree.vars _ (by simp [Stmt.free]))
      (agree.vars _ (by simp [Stmt.free, Expr.free, freeExprs])) n
  · rename_i kind x e _ _
    rcases Bool.or_eq_true_iff.mp ok with arr | ok
    · obtain ⟨⟨cost, o⟩, hit⟩ := Option.isSome_iff_exists.mp arr
      rw [arrayDecl hit, arrayDecl hit]
      cases n - cost with
      | zero => rfl
      | succ m =>
        simp only [arrayRun, OrderedGlobalRead.finish (agree.vars x (by simp [Stmt.free]))]
    rcases Bool.or_eq_true_iff.mp ok with lit | live
    · obtain ⟨v, hit⟩ := Option.isSome_iff_exists.mp lit
      rw [literalTwo hit, literalTwo hit, OrderedGlobalRead.finish (agree.vars x (by simp [Stmt.free]))]
    · exact OrderedGlobalRead.live_two agree live n
  · contradiction

private theorem runTwo {us vs : List LinkedUnit} (same : SameUnits us vs)
    (ok : compatible us vs = true) (n : Nat) :
    (Machine.runUnits true (n+2) us : M w Unit) = Machine.runUnits true (n+2) vs := by
  induction same with
  | nil => rfl
  | @cons u v us vs matched _ ih =>
    obtain ⟨id, stmt, env⟩ := u
    obtain ⟨id', stmt', env'⟩ := v
    obtain ⟨ids, stmts, agree⟩ := matched
    simp only [LinkedUnit.id, LinkedUnit.stmt, LinkedUnit.env] at ids stmts agree
    subst id'
    subst stmt'
    simp only [compatible, LinkedUnit.stmt, LinkedUnit.env, Bool.and_eq_true,
      Bool.or_eq_true, decide_eq_true_eq] at ok
    rw [Machine.runUnits, Machine.runUnits]
    apply M.bind_congr _ (fun _ => ih ok.2)
    rcases ok.1 with rfl | shape
    · rfl
    · rw [statement agree shape n]

theorem run_same {us vs : List LinkedUnit} (same : SameUnits us vs)
    (ok : compatible us vs = true) (n : Nat) :
    (Machine.runUnits true (n+8) us : M w Unit) = Machine.runUnits true (n+8) vs :=
  runTwo same ok (n+6)

def active {p : Program} {d : Display} (l : CheckedLink p w d) :=
  (unitsOf l.linked).filter fun u => !u.stmt.inert

theorem unique {p : Program} {d : Display} (l r : CheckedLink p w d) : l = r := by
  obtain ⟨a, s, hl⟩ := l
  obtain ⟨b, t, hr⟩ := r
  obtain ⟨rfl, rfl⟩ := Res.ok.inj (hl.symm.trans hr)
  rfl

/-- At one tick a statement may already have inspected the world. Require
a pure first transition before claiming equality below the inert-row bound.
Inspect the original schedules: a filtered-out function still costs a tick. -/
def pureStart : List LinkedUnit → Bool
  | [] => true
  | (_, stmt, _) :: _ => match stmt with
    | .decl .. | .varDecl .. | .funDecl .. | .throw .. | .bind .. => true
    | _ => false

private theorem tiny {us : List LinkedUnit} (safe : pureStart us = true)
    (n : Nat) (small : n < 2) (s : State w) :
    Machine.runUnits true n us s = if us.isEmpty then .ok () s else .fuel := by
  match us with
  | [] => rfl
  | (_, stmt, _) :: _ =>
    match n with
    | 0 => rfl
    | 1 => cases stmt <;> first | rfl | contradiction
    | _ + 2 => omega

/-- Strength is computed from machine evidence, independently of any
recursive-evaluator guarantees carried by the layout. -/
def level {p q : Program} {d : Display} (l : CheckedLink p w d) (r : CheckedLink q w d) : Strength :=
  if pureStart (unitsOf l.linked) && pureStart (unitsOf r.linked) then .allOutcomes else .upToStop

/-- Preserve the queue before jobs as well as the equivalence after draining.
The former is needed for startup staging and cannot be recovered from the latter. -/
structure Evidence (p q : Program) (strength : Strength) : Prop where
  units : ∀ {world : World} {display : Display} (left : CheckedLink p world display)
    (right : CheckedLink q world display) (n : Nat),
    Machine.runUnits true (n+2) (unitsOf left.linked) left.ready =
      Machine.runUnits true (n+2) (unitsOf right.linked) right.ready
  equivalent : Machine.Suspending.Equivalent strength (fun _ => True) p q

/-- The probe fixes the actual linked scopes and hoisted captures for all
worlds and displays. Only the two smallest bounds need a separate check. -/
theorem evidence {p q : Program} {d : Display} (proof : OrderedLinks p q)
    (l : CheckedLink p w d) (r : CheckedLink q w d)
    (ok : compatible (active l) (active r) = true) : Evidence p q (level l r) := by
  obtain ⟨pair, ready, root, empty, same, _⟩ := proof
  rw [unique l (pair.before.forWorld w d), unique r (pair.after.forWorld w d)] at ok ⊢
  have units (world : World) (display : Display) (n : Nat) :
      Machine.runUnits true (n+2) (unitsOf pair.before.linked) (linkState world display pair.before.ready) =
      Machine.runUnits true (n+2) (unitsOf pair.after.linked) (linkState world display pair.after.ready) := by
    rw [← ready, filter_inert n (unitsOf pair.before.linked) (linkState world display pair.before.ready) root,
      filter_inert n (unitsOf pair.after.linked) (linkState world display pair.before.ready) root, runTwo (w := world) same ok n]
  constructor
  · intro world display left right n
    rw [unique left (pair.before.forWorld world display), unique right (pair.after.forWorld world display)]
    exact units world display n
  · unfold level
    split
    · rename_i safe
      obtain ⟨a, b⟩ := Bool.and_eq_true_iff.mp safe
      intro world _ display n
      apply Machine.Suspending.run_eq_of_units (pair.before.forWorld world display) (pair.after.forWorld world display)
      by_cases small : n < 2
      · simp only [CheckedLink.forWorld] at a b ⊢
        rw [tiny a n small, tiny b n small, empty, ready]
      · obtain ⟨k, rfl⟩ : ∃ k, n = k + 2 := ⟨n-2, by omega⟩
        exact units world display k
    · exact Machine.Suspending.Equivalent.of_offset (k := 2) fun world _ display n =>
        Machine.Suspending.run_eq_of_units (pair.before.forWorld world display)
          (pair.after.forWorld world display) (units world display n)

/-- Refuse an unsupported scope change before promising either strength.
The structural link proof already checks active order and captured cells. -/
def certify {p q : Program} {d : Display} (proof : OrderedLinks p q)
    (l : CheckedLink p w d) (r : CheckedLink q w d) : Option (PLift (Evidence p q (level l r))) :=
  if ok : compatible (active l) (active r) = true then some ⟨evidence proof l r ok⟩ else none

theorem beforeDrain {p q : Program} {d : Display} (proof : OrderedLinks p q)
    (l : CheckedLink p w d) (r : CheckedLink q w d)
    (ok : compatible (active l) (active r) = true) (n : Nat) :
    Machine.runUnits true (n+8) (unitsOf l.linked) l.ready =
      Machine.runUnits true (n+8) (unitsOf r.linked) r.ready :=
  (evidence proof l r ok).units l r (n+6)

/-- Exact evidence covers the requested bound directly. With only
up-to-stop equivalence, use the separate pre-drain bound proof. -/
theorem Evidence.run {p q : Program} {d : Display} {strength : Strength}
    (ev : Evidence p q strength) (l : CheckedLink p w d) (r : CheckedLink q w d) (n : Nat) :
    Machine.runProgram true w d (n+8) p = Machine.runProgram true w d (n+8) q := by
  by_cases exactLevel : strength = .allOutcomes
  · subst strength
    exact ev.equivalent w trivial d (n+8)
  · exact Machine.Suspending.run_eq_of_units l r (ev.units l r (n+6))

theorem ordered {p q : Program} {d : Display} (proof : OrderedLinks p q)
    (l : CheckedLink p w d) (r : CheckedLink q w d)
    (ok : compatible (active l) (active r) = true) (n : Nat) :
    Machine.runProgram true w d (n+8) p = Machine.runProgram true w d (n+8) q :=
  (evidence proof l r ok).run l r n

/-- The graph supplies both checked starts, order and the export permutation.
The extra executable check only inspects scopes and syntax. In particular
it never compares executions. Both machines use the final display. -/
theorem stagedEvidence {ps entry input} {state next : GraphState} {ops : List Operation}
    {existing : List String} {levels : Array (Option Level)} {refused : List LogRefusal}
    (initialized : GraphState.init ps entry input = .ok state)
    (runLog : applyKeepGoing (leveled (·.layout.strength) (·.apply · existing)) (state, #[]) ops =
      ((next, levels), refused))
    (inOrder : (next.layout.proof matches .ordered _) = true)
    {actual : Except String Program} (decoded : actual = .ok next.checked.program)
    (l : CheckedLink state.installed w next.startupDisplay)
    (r : CheckedLink next.layout.installed w next.startupDisplay)
    (ok : compatible (active l) (active r) = true) :
    reinstall actual next.templates = .ok next.layout.installed ∧
    l.ready = r.ready ∧ executableUnits l = executableUnits r ∧
    Evidence state.installed next.layout.installed (level l r) ∧
    ∀ m ∈ state.before.modules, ∀ cells, EntryExports.resolve m.name l.linked = .ok cells →
      ∃ published, EntryExports.resolve m.name r.linked = .ok published ∧ cells.Perm published := by
  obtain ⟨installed, before, after, ready, units, exports⟩ :=
    GraphState.applyKeepGoing_checkedLayout initialized runLog inOrder w next.startupDisplay
  rw [unique before l, unique after r] at ready units exports
  exact ⟨by rw [decoded]; exact installed, ready, units,
    evidence (GraphState.applyKeepGoing_orderedLinks runLog inOrder) l r ok, exports⟩

/-- Specialize the certified layout to the caller's startup bound. -/
theorem staged {ps entry input} {state next : GraphState} {ops : List Operation}
    {existing : List String} {levels : Array (Option Level)} {refused : List LogRefusal}
    (initialized : GraphState.init ps entry input = .ok state)
    (runLog : applyKeepGoing (leveled (·.layout.strength) (·.apply · existing)) (state, #[]) ops =
      ((next, levels), refused))
    (inOrder : (next.layout.proof matches .ordered _) = true)
    {actual : Except String Program} (decoded : actual = .ok next.checked.program)
    (l : CheckedLink state.installed w next.startupDisplay)
    (r : CheckedLink next.layout.installed w next.startupDisplay)
    (ok : compatible (active l) (active r) = true) (n : Nat) :
    reinstall actual next.templates = .ok next.layout.installed ∧
    l.ready = r.ready ∧ executableUnits l = executableUnits r ∧
    Machine.runProgram true w next.startupDisplay (n+8) state.installed =
      Machine.runProgram true w next.startupDisplay (n+8) next.layout.installed ∧
    ∀ m ∈ state.before.modules, ∀ cells, EntryExports.resolve m.name l.linked = .ok cells →
      ∃ published, EntryExports.resolve m.name r.linked = .ok published ∧ cells.Perm published := by
  obtain ⟨installed, ready, units, ev, exports⟩ :=
    stagedEvidence initialized runLog inOrder decoded l r ok
  exact ⟨installed, ready, units, ev.run l r n, exports⟩

/-- A normal machine result, a live read at the requested export and
settlement of the promise identified before draining. A stopped machine
has no observation, even if both sides stopped alike. -/
def observed (cells : EntryExports.Bindings) (live result promise : Addr)
    (value answer : Val) : Res w Unit → Bool
  | .ok () final =>
    cells.lookup "live" == some live && cells.lookup "result" == some result &&
    (final.cellAt live).bind Binding.value == some value &&
    (final.cellAt result).bind Binding.value == some (.obj promise) &&
    (final.objAt promise).bind Obj.promise == some (.fulfilled answer)
  | _ => false

private theorem read_at {s : State w} {a : Addr} {v : Val}
    (h : (s.cellAt a).bind Binding.value = some v) : readCell a s = .ok v s := by
  cases cell : s.cellAt a with
  | none => simp [cell] at h
  | some b =>
    obtain ⟨value, flag⟩ := b
    simp [cell] at h
    subst value
    simp only [readCell, M.bind_apply, getState, cell]
    rfl

theorem observed_success {cells : EntryExports.Bindings} {live result promise : Addr}
    {value answer : Val} {out : Res w Unit}
    (ok : observed cells live result promise value answer out = true) :
    cells.lookup "live" = some live ∧ cells.lookup "result" = some result ∧
    ∃ final, out = .ok () final ∧ readCell live final = .ok value final ∧
      readCell result final = .ok (.obj promise) final ∧
      (final.objAt promise).bind Obj.promise = some (.fulfilled answer) := by
  cases out with
  | ok unit final =>
    cases unit
    simp only [observed, Bool.and_eq_true, beq_iff_eq] at ok
    obtain ⟨⟨⟨⟨named, exported⟩, read⟩, identity⟩, settled⟩ := ok
    exact ⟨named, exported, final, rfl, read_at read, read_at identity, settled⟩
  | _ => simp [observed] at ok

end EsmSplit.Approaches.Operations.OrderedMachine

end
