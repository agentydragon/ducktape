module

public import Operations.GraphTrace
public import Operations.OrderedGlobalRead
public import EsmSplit.CoreJS.LiteralValue
public import EsmSplit.CoreJS.Machine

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

private theorem value_step (m : M w Val) (k : List Frame) (n : Nat) :
    ((Next.over k <$> guarded (do give (.val (← m)))) >>= Machine.run true n : M w Ret) =
      (attempt m >>= fun
        | .ok v => Machine.run true n (.ret (.val v), k)
        | .error v => Machine.run true n (.raise v, k)) := by
  funext s
  simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply]
  cases m s <;> rfl

theorem direct_same {env env' : Env} {x f : Name} (h : env.vars.lookup x = env'.vars.lookup x)
    (read : env.vars.lookup f = env'.vars.lookup f) (n : Nat) :
    (Machine.execStmt true (n + 8) env (.decl .const x (.call (.var f) [])) : M w Flow) =
      Machine.execStmt true (n + 8) env' (.decl .const x (.call (.var f) [])) := by
  unfold Machine.execStmt
  apply M.bind_congr _ (fun _ => rfl)
  let stack (e : Env) := [Frame.declStmt e .const x]
  change (Machine.run true (n+6) (.expr env (.var f), .callCallee env [] :: stack env) : M w Ret) =
    Machine.run true (n+6) (.expr env' (.var f), .callCallee env' [] :: stack env')
  have lookup (e : Env) :
      (Machine.run true (n+6) (.expr e (.var f), .callCallee e [] :: stack e) : M w Ret) =
        (attempt (readVar e f) >>= fun
          | .ok v => Machine.run true (n+3) (.ret (.vals []), .callArgs v .undef :: stack e)
          | .error v => Machine.run true (n+3) (.raise v, [])) := by
    exact value_step (readVar e f) (.callCallee e [] :: stack e) (n+5)
  rw [lookup, lookup, readVar_agree read]
  apply M.bind_congr rfl
  intro result
  cases result with
  | error => rfl
  | ok v =>
    have callStep (e : Env) :
        (Machine.run true (n+3) (.ret (.vals []), .callArgs v .undef :: stack e) : M w Ret) =
          (attempt (Machine.call true (n+2) v .undef []) >>= fun
            | .ok a => Machine.run true (n+2) (.ret (.val a), stack e)
            | .error a => Machine.run true (n+2) (.raise a, stack e)) :=
      value_step (Machine.call true (n+2) v .undef []) (stack e) (n+2)
    dsimp only
    rw [callStep, callStep]
    apply M.bind_congr rfl
    intro output
    cases output with
    | error => rfl
    | ok a => exact OrderedGlobalRead.finish h .const (n+2) a

/-- A primitive literal puts its value directly on the declaration frame. -/
theorem literal {e : Expr} {v : Val} (hit : e.literalValue? = some v)
    (env : Env) (kind : DeclKind) (x : Name) (n : Nat) :
    (Machine.execStmt true (n+8) env (.decl kind x e) : M w Flow) =
      (Machine.run true (n+6) (.ret (.val v), [.declStmt env kind x]) >>= Ret.flow?) := by
  cases e <;> simp only [Expr.literalValue?, Option.some.injEq, reduceCtorEq] at hit <;> subst hit <;> rfl

/-- The machine keeps whole environments on its stack. Where an
environment changes, check the small top-level grammar proved below.
Equal environments permit arbitrary statements (e.g. template providers). -/
def supported : Stmt → Bool
  | .decl .const _ (.call (.var _) []) => true
  | .decl kind x e => e.literalValue?.isSome || OrderedGlobalRead.live (.decl kind x e)
  | _ => false

def compatible : List LinkedUnit → List LinkedUnit → Bool
  | [], [] => true
  | u :: us, v :: vs => (decide (u.env = v.env) || supported u.stmt) && compatible us vs
  | _, _ => false

private theorem statement {env env' : Env} {stmt : Stmt}
    (agree : Agree stmt.free env env') (ok : supported stmt = true) (n : Nat) :
    (Machine.execStmt true (n+8) env stmt : M w Flow) = Machine.execStmt true (n+8) env' stmt := by
  unfold supported at ok
  split at ok
  · exact direct_same (agree.vars _ (by simp [Stmt.free, Expr.free]))
      (agree.vars _ (by simp [Stmt.free, Expr.free])) n
  · rename_i kind x e _
    rcases Bool.or_eq_true_iff.mp ok with lit | live
    · obtain ⟨v, hit⟩ := Option.isSome_iff_exists.mp lit
      rw [literal hit, literal hit, OrderedGlobalRead.finish (agree.vars x (by simp [Stmt.free]))]
    · exact OrderedGlobalRead.live_same agree live n
  · contradiction

theorem run_same {us vs : List LinkedUnit} (same : SameUnits us vs)
    (ok : compatible us vs = true) (n : Nat) :
    (Machine.runUnits true (n+8) us : M w Unit) = Machine.runUnits true (n+8) vs := by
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

def active {p : Program} {d : Display} (l : CheckedLink p w d) :=
  (unitsOf l.linked).filter fun u => !u.stmt.inert

theorem unique {p : Program} {d : Display} (l r : CheckedLink p w d) : l = r := by
  obtain ⟨a, s, hl⟩ := l
  obtain ⟨b, t, hr⟩ := r
  obtain ⟨rfl, rfl⟩ := Res.ok.inj (hl.symm.trans hr)
  rfl

theorem beforeDrain {p q : Program} {d : Display} (proof : OrderedLinks p q)
    (l : CheckedLink p w d) (r : CheckedLink q w d)
    (ok : compatible (active l) (active r) = true) (n : Nat) :
    Machine.runUnits true (n+8) (unitsOf l.linked) l.ready =
      Machine.runUnits true (n+8) (unitsOf r.linked) r.ready := by
  obtain ⟨pair, ready, root, _, same, _⟩ := proof
  rw [unique l (pair.before.forWorld w d), unique r (pair.after.forWorld w d)] at ok ⊢
  have units := run_same (w := w) same ok n
  simp only [CheckedLink.forWorld]
  rw [← ready, filter_inert (n+6) (unitsOf pair.before.linked) (linkState w d pair.before.ready) root,
    filter_inert (n+6) (unitsOf pair.after.linked) (linkState w d pair.before.ready) root, units]

theorem ordered {p q : Program} {d : Display} (proof : OrderedLinks p q)
    (l : CheckedLink p w d) (r : CheckedLink q w d)
    (ok : compatible (active l) (active r) = true) (n : Nat) :
    Machine.runProgram true w d (n+8) p = Machine.runProgram true w d (n+8) q := by
  have hit := beforeDrain proof l r ok n
  simp only [Machine.runProgram, M.bind_apply, l.equation, r.equation, hit]

/-- The graph supplies both checked starts, order and the export permutation.
The extra executable check only inspects scopes and syntax. In particular
it never compares executions. Both machines use the final display. -/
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
    (actual >>= (LinkedInput.installTemplates · next.templates)) = .ok next.layout.installed ∧
    l.ready = r.ready ∧ executableUnits l = executableUnits r ∧
    Machine.runProgram true w next.startupDisplay (n+8) state.installed =
      Machine.runProgram true w next.startupDisplay (n+8) next.layout.installed ∧
    ∀ m ∈ state.before.modules, ∀ cells, EntryExports.resolve m.name l.linked = .ok cells →
      ∃ published, EntryExports.resolve m.name r.linked = .ok published ∧ cells.Perm published := by
  obtain ⟨installed, before, after, ready, units, exports⟩ :=
    GraphState.applyKeepGoing_checkedLayout initialized runLog inOrder w next.startupDisplay
  rw [unique before l, unique after r] at ready units exports
  exact ⟨by rw [decoded]; exact installed, ready, units,
    ordered (GraphState.applyKeepGoing_orderedLinks runLog inOrder) l r ok n, exports⟩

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
