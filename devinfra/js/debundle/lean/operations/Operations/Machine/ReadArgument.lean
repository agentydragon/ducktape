module

import Operations.Machine.Initializer
public import Operations.Machine.Scope.Check
public import Operations.Machine.Sites
public import EsmSplit.CoreJS.Machine.MachineArgumentRead
public import EsmSplit.CoreJS.Equivalence.StateMatch

@[expose] public section

namespace EsmSplit.Approaches.Operations.MachineReadArgument

open CoreJS CoreJS.Machine MachineScope

variable {w : World} {env closed : Env} {fn x : Name} {tail : List Expr}
  {r : Nat} {source : Addr} {s : State w}

/-- The tail runs with the exact budget left by the reads. Even an
exception sees the original continuation and the state of its last effect. -/
theorem arguments (args : Args tail) (agree : Agree (freeExprs tail) closed env)
    (k : List Frame) (n : Nat) :
    (Machine.run n (.args env tail, k) : M w Ret) = Machine.run n (.args closed tail, k) :=
  (args.eval agree (k := k) (l := k) ⟨fun _ _ => rfl, fun _ _ => rfl⟩ n).symm

/-- Three steps resolve the callee and three more save the first value.
With fewer steps both reads are live and no tail effect has started.
Truncated subtraction then gives the residual machine zero steps. -/
theorem enterFuel {f v : Val} (callee : readVar env fn s = .ok f s)
    (first : readVar env x s = .ok v s) (args : Args tail)
    (agree : Agree (freeExprs tail) closed env) (k : List Frame) (fuel : Nat) :
    Machine.run fuel (.expr env (.call (.var fn) (.var x :: tail)), k) s =
      Machine.run (fuel - 6) (.args closed tail, .argTail [v] :: .callArgs f .undef :: k) s := by
  match fuel with
  | 0 | 1 => rfl
  | m+2 =>
    change ((Next.over (.callCallee env (.var x :: tail) :: k) <$>
      guarded (do give (.val (← readVar env fn)))) >>= Machine.run m) s = _
    rw [M.bind_apply, SharedPrefix.value_ok callee]
    match m with
    | 0 | 1 | 2 => rfl
    | 3 =>
      change ((Next.over (.argHead env false tail :: .callArgs f .undef :: k) <$>
        guarded (do give (.val (← readVar env x)))) >>= Machine.run 0) s = _
      rw [M.bind_apply, SharedPrefix.value_ok first] <;> rfl
    | n+4 =>
      change Machine.run (n+3) (.args env (.var x :: tail), .callArgs f .undef :: k) s = _
      rw [Machine.captureArgument first, arguments args agree] <;> rfl

theorem enter {f v : Val} (callee : readVar env fn s = .ok f s)
    (first : readVar env x s = .ok v s) (args : Args tail)
    (agree : Agree (freeExprs tail) closed env) (k : List Frame) (n : Nat) :
    Machine.run (n+6) (.expr env (.call (.var fn) (.var x :: tail)), k) s =
      Machine.run n (.args closed tail, .argTail [v] :: .callArgs f .undef :: k) s :=
  enterFuel callee first args agree k (n+6)

/-- Check both live reads at the reached state and obtain a machine
scope witness for the remaining operands. Await may expose saved frames. -/
structure Checked (s : State w) (r : Nat) (source : Addr) (env : Env)
    (fn x : Name) (tail : List Expr) where
  site : ArgumentSite s r source env fn x tail
  args : Args tail

def check (s : State w) (r : Nat) (source : Addr) (env : Env)
    (fn x : Name) (tail : List Expr) : Option (Checked s r source env fn x tail) := do
  let site ← argumentSite? s r source env fn x tail
  let ⟨args⟩ ← Args.check tail
  return ⟨site, args⟩

variable (hit : Checked s r source env fn x tail)

def Checked.rest (closed : Env) (k : List Frame) (n : Nat) : M w Ret :=
  Machine.run n (.args closed tail, .argTail [hit.site.first] :: .callArgs hit.site.callee .undef :: k)

theorem Checked.run (agree : Agree (freeExprs tail) closed env) (k : List Frame) (n : Nat) :
    Machine.run (n+6) (.expr env (.call (.var fn) (.var x :: tail)), k) s =
      hit.rest closed k n s :=
  enter hit.site.fnRead.live hit.site.firstRead.live hit.args agree k n

theorem Checked.raised (agree : Agree (freeExprs tail) closed env) (k : List Frame) (n : Nat)
    {err : Val} {t : State w} (raised : hit.rest closed k n s = .throw err t) :
    Machine.run (n+6) (.expr env (.call (.var fn) (.var x :: tail)), k) s = .throw err t :=
  (hit.run agree k n).trans raised

private theorem Checked.frameFuel (agree : Agree (freeExprs tail) closed env) (k : List Frame) (fuel : Nat)
    (rest : FramesAt r (· = source) (hit.rest closed k (fuel - 6)) s) :
    FramesAt r (· = source)
      (Machine.run fuel (.expr env (.call (.var fn) (.var x :: tail)), k)) s := by
  constructor
  · intro H C
    rw [enterFuel (hit.site.fnRead.put H C) (hit.site.firstRead.put H C) hit.args agree,
      enterFuel hit.site.fnRead.live hit.site.firstRead.live hit.args agree]
    exact rest.replace H C
  · rw [enterFuel hit.site.fnRead.live hit.site.firstRead.live hit.args agree]
    exact rest.preserves

theorem Checked.frame (agree : Agree (freeExprs tail) closed env) (k : List Frame) (n : Nat)
    (rest : FramesAt r (· = source) (hit.rest closed k n) s) :
    FramesAt r (· = source)
      (Machine.run (n+6) (.expr env (.call (.var fn) (.var x :: tail)), k)) s :=
  hit.frameFuel agree k (n+6) rest

/-- Use exactly the tail scope certified at the call site. Neither saved
value needs to be looked up again. -/
theorem Checked.captured (k : List Frame) (fuel : Nat) :
    Machine.run fuel (.expr env (.call (.var fn) (.var x :: tail)), k) s =
      hit.rest (env.capture (freeExprs tail)) k (fuel - 6) s :=
  enterFuel hit.site.fnRead.live hit.site.firstRead.live hit.args (Agree.capture env _) k fuel

theorem Checked.captured_frame (k : List Frame) (fuel : Nat)
    (rest : FramesAt r (· = source) (hit.rest (env.capture (freeExprs tail)) k (fuel - 6)) s) :
    FramesAt r (· = source)
      (Machine.run fuel (.expr env (.call (.var fn) (.var x :: tail)), k)) s :=
  hit.frameFuel (Agree.capture env _) k fuel rest

/-- Entering the statement pushes the discard frame before the six read
steps. Even at zero fuel the residual computation has the same result. -/
theorem Checked.statement (fuel : Nat) :
    Machine.execStmt fuel env (.expr (.call (.var fn) (.var x :: tail))) s =
      (hit.rest (env.capture (freeExprs tail)) [.exprStmt] (fuel - 7) >>= Ret.flow?) s := by
  cases fuel with
  | zero => rfl
  | succ n =>
    change (Machine.run n (.expr env (.call (.var fn) (.var x :: tail)), [.exprStmt]) >>= Ret.flow?) s = _
    rw [M.bind_apply, hit.captured, M.bind_apply] <;> rfl

theorem Checked.statement_frame (fuel : Nat)
    (rest : FramesAt r (· = source) (hit.rest (env.capture (freeExprs tail)) [.exprStmt] (fuel - 7)) s) :
    FramesAt r (· = source) (Machine.execStmt fuel env (.expr (.call (.var fn) (.var x :: tail)))) s := by
  cases fuel with
  | zero => exact ⟨fun _ _ => rfl, trivial⟩
  | succ n =>
    let step : M w Ret := Machine.run n (.expr env (.call (.var fn) (.var x :: tail)), [.exprStmt])
    have frame : FramesAt r (· = source) step s := hit.captured_frame [.exprStmt] n rest
    change FramesAt r (· = source) (step >>= Ret.flow?) s
    constructor
    · intro H C
      rw [M.bind_apply, M.bind_apply, frame.replace]
      cases step s with
      | ok ret _ => cases ret <;> rfl
      | _ => rfl
    · apply Res.Preserves.bind frame.preserves
      intro ret t _ _
      cases ret <;> exact Preserves.refl _ _ _

/-- A local row can cross the call in either direction on successful
runs. Only the residual machine must frame that row and its source. -/
theorem commute {i j : Nat} {row : M w Flow}
    (site : Checked { s with region := j + 1 } (i + 1) source env fn x tail)
    (localRow : Local (i + 1) (· = source) row) (fuel : Nat)
    (rest : FramesAt (i + 1) (· = source)
      (site.rest (env.capture (freeExprs tail)) [.exprStmt] (fuel - 7)) { s with region := j + 1 }) :
    let call := inRegion j (Machine.execStmt fuel env (.expr (.call (.var fn) (.var x :: tail))) : M w Flow)
    CommuteOn (· = s) call (inRegion i row) ∧ CommuteOn (· = s) (inRegion i row) call := by
  have frame : ∀ t : State w, t = s →
      FramesAt (i + 1) (· = source) (Machine.execStmt fuel env (.expr (.call (.var fn) (.var x :: tail))))
        { t with region := j + 1 } := by
    rintro _ rfl
    exact site.statement_frame fuel rest
  exact ⟨frame_local_inRegion_commuteOn localRow frame, local_frame_inRegion_commuteOn localRow frame⟩

/-- A plain alias reads the protected source but writes only its own row.
An abrupt lookup or binding operation cannot witness local success. -/
theorem alias_local {name y : Name} {kind : DeclKind} (a : ArgumentAlias r env name y) (n : Nat) :
    Local r (· = a.source) (Machine.execStmt (n+8) env (.decl kind name (.var y)) : M w Flow) := by
  let store := fun v => if kind == .var then writeVar (W := w) env name v else initVar env name v
  have step : (Machine.execStmt (n+8) env (.decl kind name (.var y)) : M w Flow) =
      (readVar env y >>= fun v => store v >>= fun _ => pure .normal) := by
    funext t
    change ((Next.over [.declStmt env kind name] <$> guarded (do give (.val (← readVar env y)))) >>=
      Machine.run (n+6) >>= Ret.flow?) t = _
    simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply]
    cases readVar env y t with
    | ok v u =>
      have finish := congrFun (SharedPrefix.finish (w := w) env kind name v (n+3)) u
      simp only [M.bind_apply] at finish
      exact finish
    | _ => rfl
  rw [step]
  have own : ∀ c, env.vars.lookup name = some c → c.region = r := fun c hc =>
    (congrArg Addr.region (Option.some.inj (hc.symm.trans a.write))).trans a.own
  apply Local.bind' (local_readVar (fun _ h => Or.inl (Option.some.inj (h.symm.trans a.read))))
  intro v
  apply Local.seq _ (local_pure _)
  unfold store
  split
  · exact local_writeVar own v
  · exact local_initVar own v

/-- Cross a checked call with the declaration of an alias for its first
argument. The two scopes need only share the source address. -/
theorem alias_commute {i j : Nat} {other : Env} {name y : Name} (kind : DeclKind)
    (a : ArgumentAlias (i + 1) other name y)
    (site : Checked { s with region := j + 1 } (i + 1) a.source env fn x tail)
    (n : Nat) (rest : FramesAt (i + 1) (· = a.source)
      (site.rest (env.capture (freeExprs tail)) [.exprStmt] (n+1)) { s with region := j + 1 }) :
    let call := inRegion j (Machine.execStmt (n+8) env (.expr (.call (.var fn) (.var x :: tail))) : M w Flow)
    let row := inRegion i (Machine.execStmt (n+8) other (.decl kind name (.var y)) : M w Flow)
    CommuteOn (· = s) call row ∧ CommuteOn (· = s) row call :=
  commute site (alias_local (kind := kind) a n) (n+8) rest

/-- For a concrete successful call it suffices to check the one replacement
made by the alias. The suffix may read the copied value immediately. -/
theorem alias_replay {i : Nat} {other : Env} {name y : Name} (kind : DeclKind)
    (a : ArgumentAlias (i + 1) other name y) (n : Nat) (call : LinkedUnit)
    {u t : State w} {v f : Flow}
    (init : inRegion i (Machine.execStmt (n+8) other (.decl kind name (.var y))) s = .ok v u)
    (run : inRegion call.id (Machine.execStmt (n+8) call.env call.stmt) s = .ok f t)
    (view : Sees (i + 1) (· = a.source) { s with region := i+1 } { t with region := i+1 })
    (replay : ∃ H C, u = { s.put (i+1) H C with region := 0 } ∧
      inRegion call.id (Machine.execStmt (n+8) call.env call.stmt) u = .ok f (t.put (i+1) H C))
    (suffix : List LinkedUnit) :
    let alias : LinkedUnit := (i, .decl kind name (.var y), other)
    Machine.runUnits (n+8) (alias :: call :: suffix) s =
      Machine.runUnits (n+8) (call :: alias :: suffix) s := by
  obtain ⟨j, stmt, env⟩ := call
  obtain ⟨H, C, row, after⟩ := replay
  obtain ⟨u', ok, root⟩ := inRegion_ok_state init
  obtain ⟨H', C', value, copied⟩ := alias_local (kind := kind) a n _ _ _ _ view ok
  have same : { s.put (i+1) H C with region := 0 } =
      { s.put (i+1) H' C' with region := 0 } := by
    rw [← row, root, value] <;> rfl
  have eq : { t.put (i+1) H C with region := 0 } =
      { t.put (i+1) H' C' with region := 0 } :=
    State.put_congr_view (s := { s with region := 0 }) (t := { t with region := 0 })
      (H := H) (C := C) (H' := H') (C' := C') view.heap view.cells same
  have copied' := inRegion_of (s := t) (id := i) copied
  have reset : t = { t with region := 0 } := by
    obtain ⟨_, _, rfl⟩ := inRegion_ok_state run
    rfl
  have finish : inRegion i (Machine.execStmt (n+8) other (.decl kind name (.var y))) t =
      .ok v (t.put (i+1) H C) := by
    exact copied'.trans (congrArg (Res.ok v) (eq.symm.trans
      (congrArg (fun z : State w => z.put (i+1) H C) reset.symm)))
  simp only [LinkedUnit.id, LinkedUnit.env, LinkedUnit.stmt] at run after
  simp only [Machine.runUnits, M.bind_apply, init, run, after, finish] <;> rfl

/-- Check the two orders without running the original prefix or the
suffix twice. The second alias initialization is justified by locality. -/
def checkAliasReplay [DecidableEq w.σ] (s : State w) (n : Nat) (call : LinkedUnit) :
    (alias : LinkedUnit) → Option (PLift (∀ suffix,
      Machine.runUnits (n+8) (alias :: call :: suffix) s =
        Machine.runUnits (n+8) (call :: alias :: suffix) s))
  | (i, .decl kind name (.var y), other) => do
    let a ← argumentAlias? (i+1) other name y
    let step := inRegion call.id (Machine.execStmt (n+8) call.env call.stmt : M w Flow)
    match init : inRegion i (Machine.execStmt (n+8) other (.decl kind name (.var y))) s with
    | .ok _ u =>
      match run : step s with
      | .ok .normal t =>
        let ⟨heap⟩ ← SyntaxMatch.optionEq (StateMatch.arrayMatch StateMatch.objMatch) s.heap[i+1]? t.heap[i+1]?
        let ⟨cells⟩ ← SyntaxMatch.scalarEq s.cells[i+1]? t.cells[i+1]?
        let ⟨read⟩ ← SyntaxMatch.scalarEq (s.cellAt a.source) (t.cellAt a.source)
        have view : Sees (i+1) (· = a.source) {s with region := i+1} {t with region := i+1} :=
          ⟨rfl, rfl, heap, cells, by rintro _ rfl; exact read⟩
        let H ← u.heap[i+1]?
        let C ← u.cells[i+1]?
        let ⟨row⟩ ← StateMatch.state u {s.put (i+1) H C with region := 0}
        match after : step u with
        | .ok .normal v =>
          let ⟨same⟩ ← StateMatch.state v (t.put (i+1) H C)
          return ⟨alias_replay kind a n call init run view
            ⟨H, C, row, after.trans (congrArg (Res.ok Flow.normal) same)⟩⟩
        | _ => none
      | _ => none
    | _ => none
  | _ => none

end EsmSplit.Approaches.Operations.MachineReadArgument

end
