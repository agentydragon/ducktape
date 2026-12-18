module

public import EsmSplit.CoreJS.ClassAliasCrossShape
public import EsmSplit.CoreJS.ClassAliasOwnerShape
public import EsmSplit.CoreJS.ClassBindingAccess
public import EsmSplit.CoreJS.ClassMethodFrame
public import EsmSplit.CoreJS.LinkedPivotInit
public import EsmSplit.CoreJS.ThrowPivot

public section

/-! Carry the outer class binding's value and the closed heap that excludes
its cell from module instantiation up to and across the retained field call. -/

namespace CoreJS

private theorem methodsFrame {r source} (nz : r ≠ 0) (env : Env) (safe : Env.Safe (ArgumentEnvelope r source) env)
    (c p : Addr) (hc : ArgumentEnvelope r source (.obj c)) (hp : ArgumentEnvelope r source (.obj p)) :
    ∀ n ms, literalMethods ms = true →
      ReachFrame (fun _ => True) r (· = source) [] (ArgumentEnvelope r source) (fun _ => True)
        (evalMembers n env p c ms : M W _) := by
  intro n
  induction n with
  | zero => intro _ _; exact reachFrame_fuel
  | succ n ih =>
    intro ms hm
    cases ms with
    | nil => exact reachFrame_pure _ _ _ _ _ trivial
    | cons m ms =>
      cases m <;> try simp only [literalMethods, Bool.false_eq_true] at hm
      case method static k f =>
        cases k <;> simp only [literalMethods, Bool.false_eq_true, Bool.and_eq_true, Bool.not_eq_true'] at hm
        rename_i key
        unfold evalMembers
        have keyFrame : ReachFrame (fun _ => True) r (· = source) [] (ArgumentEnvelope r source) (SafeVal (ArgumentEnvelope r source))
            (evalExpr n env (.str key) : M W Val) := by
          cases n
          · exact reachFrame_fuel
          · exact reachFrame_pure _ _ _ _ _ (by simp [SafeVal, Val.nodes])
        apply keyFrame.bind
        intro v _
        apply classMethodKey_frame nz env safe p c hp hc static v f hm.1
        exact (ih ms hm.2).bind fun keys _ => reachFrame_pure _ _ _ _ keys trivial

/-- From every reachable input satisfying the lexical and heap checks, class
creation returns an admissible object and preserves the closed envelope. -/
theorem classBinding_access {r source} {s t : State W} {v : Val} (nz : r ≠ 0)
    (env : Env) (name : DisplayName) (self : Bool) (ctor : Func) (ms : List ClassMember)
    (hm : literalMethods ms = true) (safe : Env.Safe (ArgumentEnvelope r source) env)
    (access : Access [] (ArgumentEnvelope r source) s) (allocated : (s.cellAt source).isSome) (hr : s.region ≠ r)
    (n : Nat) (run : evalExpr n env (.cls name self ctor ms) s = .ok v t) :
    SafeVal (ArgumentEnvelope r source) v ∧ Access [] (ArgumentEnvelope r source) t := by
  cases n with
  | zero => cases run
  | succ n =>
    exact classBinding_request_access nz (evalExpr n) (evalMembers n) env name self ctor ms hm safe access allocated hr
      (fun e he p c hp hc => methodsFrame nz e he c p hc hp n ms hm) run

/-- The real expression statement's reached-state frame. Both live values and
the captures of the *remaining* arguments must be safe. In particular, a class
method that closes over the protected receiver binding invalidates the envelope.
Callbacks, host calls and abrupt outcomes use the same evaluator as the move checker. -/
theorem readArgumentCall_frame {s : State W} {G : Nat → Prop} {R : Addr → Prop}
    {A : HeapNode → Prop} {r : Nat} (env : Env) (fn x : Name) (tail : List Expr)
    {f v : Val} (callee : ArgumentRead r s env fn f) (receiver : ArgumentRead r s env x v)
    (hf : SafeVal A f) (hv : SafeVal A v) (hs : ∀ node ∈ (env.capture (freeExprs tail)).nodes, A node)
    (away : Away r R A) (fresh : ∀ a : Addr, Runs G r a.region → A (.obj a) ∧ A (.cell a))
    (intrinsic : ∀ i, A (.obj ⟨0, i⟩)) (access : Access [] A s) (runs : Runs G r s.region) (n : Nat) :
    let step := execStmt n env (.expr (.call (.var fn) (.var x :: tail)))
    FramesAt r R step s ∧ (step s).Accessible [] A (FlowSafe A) := by
  match n with
  | 0 | 1 | 2 => exact ⟨⟨fun _ _ => rfl, trivial⟩, trivial⟩
  | 3 =>
    refine ⟨⟨fun H C => ?_, ?_⟩, ?_⟩ <;>
      simp only [execStmt, evalExpr, directExprCall, evalArgs, Expr.argument, M.bind_apply, callee.live, callee.put] <;>
      first | rfl | trivial
  | n + 4 =>
    dsimp only
    let finish : M W Flow := do
      let args ← evalArgs (n + 1) env tail
      let _ ← callFn (n + 2) f .undef (v :: args)
      pure .normal
    have enter (t : State W) (fnRead : readVar env fn t = .ok f t) (firstRead : readVar env x t = .ok v t) :
        execStmt (n + 4) env (.expr (.call (.var fn) (.var x :: tail))) t = finish t := by
      simp only [finish, execStmt, evalExpr, directExprCall, evalArgs, Expr.argument, bind_assoc, pure_bind,
        M.bind_apply, fnRead, firstRead, List.cons_append, List.nil_append]
      simp only [Bool.false_eq_true, ↓reduceIte, M.bind_apply]
      cases evalArgs (W := W) (n + 1) env tail t <;> rfl
    have frame : ReachFrame G r R [] A (FlowSafe A) finish := by
      have argsFrame := (evaluatorFramesIn W away fresh intrinsic (n + 1)).args []
        (env.capture (freeExprs tail)) tail hs
      rw [(same (n + 1)).args _ _ tail (Agree.capture env (freeExprs tail))] at argsFrame
      apply argsFrame.bind
      intro args hargs
      apply ((evaluatorFramesIn W away fresh intrinsic (n + 2)).call [] f .undef (v :: args) hf
        (by simp [SafeVal, Val.nodes]) (by simpa only [List.forall_mem_cons] using And.intro hv hargs)).bind
      intro _ _
      exact reachFrame_pure r R [] A Flow.normal (P := FlowSafe A) (FlowSafe.normal A)
    have orig := enter s callee.live receiver.live
    refine ⟨⟨fun H C => ?_, ?_⟩, ?_⟩
    · rw [orig, enter _ (callee.put H C) (receiver.put H C)]
      exact (frame.framesAt s access runs).replace H C
    · rw [orig]
      exact (frame.framesAt s access runs).preserves
    · rw [orig]
      exact frame.accessible s access runs

end CoreJS

namespace CoreJS.LinkedBehavior

private def Holds (r : Nat) (src : Addr) (s : State W) : Prop :=
  Access [] (ArgumentEnvelope r src) s ∧ CellHolds (SafeVal (ArgumentEnvelope r src)) s src

private theorem Holds.withRegion {r src} {s : State W} (h : Holds r src s) (g : Nat) :
    Holds r src { s with region := g } := ⟨Access.withRegion h.1 _, h.2⟩

private def Cross (r : Nat) (src : Addr) (u : LinkedUnit) : Prop :=
  ∀ (w : World) n (s : State w), Holds r src s →
    let step := execStmt n u.env u.stmt
    let start := { s with region := u.id + 1 }
    FramesAt r (· = src) step start ∧ (step start).Accessible [] (ArgumentEnvelope r src) (FlowSafe (ArgumentEnvelope r src))

private def Keep (r : Nat) (src : Addr) (u : LinkedUnit) : Prop :=
  ∀ (w : World) n (s t : State w) f, Holds r src s → unitStep n u s = .ok f t → Holds r src t

private theorem Cross.keep {r src u} (h : Cross r src u) : Keep r src u := by
  intro w n s t f hs run
  obtain ⟨mid, hr, rfl⟩ := runUnit_ok run
  obtain ⟨frame, acc⟩ := h w n s hs
  have keep := frame.preserves
  rw [hr] at keep acc
  obtain ⟨b, v, hc, hv, hk⟩ := hs.2
  exact ⟨Access.withRegion acc.2 _, b, v, (keep.reads _ rfl).trans hc, hv, hk⟩

private theorem ordinary {r src} (nz : r ≠ 0) (u : PreparedUnit)
    (runs : Runs (· ≠ src.region) r (u.unit.id + 1))
    (safe : u.nodes.get.all (readArgumentAllowed r src) = true) : Cross r src u.unit := by
  intro w n s hs
  let frames := evaluatorFramesIn w (ArgumentEnvelope.away (r := r) (source := src)) (ArgumentEnvelope.fresh r src) (ArgumentEnvelope.intrinsic src nz) n
  have frame := frames.stmt [] (u.unit.env.capture u.unit.stmt.free) u.unit.stmt
    (fun node hn => List.all_eq_true.mp safe node ((u.exactNodes node).2 hn))
  rw [capture_faithful n u.unit.env u.unit.stmt u.unit.stmt.free (fun _ h => h)] at frame
  have input := Access.withRegion hs.1 (u.unit.id + 1)
  exact ⟨⟨fun H C => frame.replace _ H C input runs, frame.preserves _ input runs⟩,
    frame.accessible _ input runs⟩

private theorem failedCallee {r src} (env : Env) (fn x : Name) (tail : List Expr) {s : State W} {a : Addr}
    (addr : env.vars.lookup fn = some a) (allowed : ArgumentEnvelope r src (.cell a)) (dead : (s.cellAt a).bind Binding.value = none)
    (hs : Access [] (ArgumentEnvelope r src) s) (nz : r ≠ 0) (runs : Runs (· ≠ src.region) r s.region) (n : Nat) :
    let step := execStmt n env (.expr (.call (.var fn) (.var x :: tail)))
    FramesAt r (· = src) step s ∧ (step s).Accessible [] (ArgumentEnvelope r src) (FlowSafe (ArgumentEnvelope r src)) := by
  let stop : M W Flow := readVar env fn >>= fun _ => pure .normal
  have frame : ReachFrame (· ≠ src.region) r (· = src) [] (ArgumentEnvelope r src)
      (FlowSafe (ArgumentEnvelope r src)) stop :=
    (reachFrame_resolvedReadVar ArgumentEnvelope.away
      (nativeErrorsFramed (fun a h => (ArgumentEnvelope.fresh r src a h).1) (ArgumentEnvelope.intrinsic src nz))
      addr allowed).bind fun _ _ => reachFrame_pure _ _ _ _ _ (FlowSafe.normal _)
  have run (t : State W) (same : t.cellAt a = s.cellAt a) (k : Nat) :
      execStmt (k + 3) env (.expr (.call (.var fn) (.var x :: tail))) t = stop t := by
    simp only [execStmt, evalExpr, directExprCall, bind_assoc]
    exact readVar_failed_bind addr (same ▸ dead) _ _
  match n with
  | 0 | 1 | 2 => exact ⟨⟨fun _ _ => rfl, trivial⟩, trivial⟩
  | k + 3 =>
    refine ⟨⟨fun H C => ?_, ?_⟩, ?_⟩
    · rw [run s rfl, run _ (by rw [State.cellAt_put, ite_eq_right (show a.region ≠ r from ArgumentEnvelope.away.region _ allowed)])]
      exact frame.replace s H C hs runs
    · rw [run s rfl]
      exact frame.preserves s hs runs
    · rw [run s rfl]
      exact frame.accessible s hs runs

private theorem direct {r src} (nz : r ≠ 0) {id : Nat} (env : Env) (fn x : Name) (tail : List Expr) {a : Addr}
    (runs : Runs (· ≠ src.region) r (id + 1)) (foreign : src.region ≠ r)
    (fnCell : env.vars.lookup fn = some a) (fa : ArgumentEnvelope r src (.cell a))
    (receiver : env.vars.lookup x = some src)
    (tailSafe : (env.capture (freeExprs tail)).nodes.all (readArgumentAllowed r src) = true) :
    Cross r src (id, .expr (.call (.var fn) (.var x :: tail)), env) := by
  intro w n s input
  let t := { s with region := id + 1 }
  have ht : Holds r src t := input.withRegion _
  obtain ⟨bx, v, cell, value, safe⟩ := ht.2
  have outside : a.region ≠ r := (ArgumentEnvelope.away (r := r) (source := src)).region _ fa
  cases live : (t.cellAt a).bind Binding.value with
  | none => exact failedCallee env fn x tail fnCell fa live ht.1 nz runs n
  | some f =>
    obtain ⟨b, hb, hv⟩ := Option.bind_eq_some_iff.mp live
    exact readArgumentCall_frame env fn x tail (ArgumentRead.of_cell fnCell outside hb hv) (ArgumentRead.of_cell receiver foreign cell value)
      (ht.1.value fa hb hv) safe (List.all_eq_true.mp tailSafe) (ArgumentEnvelope.away (r := r) (source := src)) (ArgumentEnvelope.fresh r src)
      (ArgumentEnvelope.intrinsic src nz) ht.1 runs n

private theorem owner {r src u} (nz : r ≠ 0)
    (row : ClassAliasOwner r src u) : Keep r src u := by
  cases row with
  | @mk id env x name self ctor members addr hr hm safe =>
    intro w n s t f hs run
    obtain ⟨mid, hstep, rfl⟩ := runUnit_ok run
    cases n with
    | zero => cases hstep
    | succ n =>
      unfold execStmt at hstep
      obtain ⟨v, vstate, init, rest⟩ := bind_ok hstep
      obtain ⟨_, final, write, done⟩ := bind_ok rest
      cases done
      let e := Expr.cls name self ctor members
      have capture : evalExpr (W := w) n (env.capture e.free) e = evalExpr n env e := by
        exact (same n).expr _ _ e (Agree.capture env e.free)
      change evalExpr n env e _ = .ok v vstate at init
      rw [← capture] at init
      obtain ⟨before, _, hb, _⟩ := hs.2
      have ⟨vsafe, vacc⟩ := classBinding_access nz _ name self ctor members hm (List.all_eq_true.mp safe)
        (Access.withRegion hs.1 _) (by change (s.cellAt src).isSome; simp [hb]) hr n init
      simp only [writeVar, addr, M.bind_apply, getState] at write
      cases hw : vstate.cellAt src with
      | none => simp [hw, throwErr, throwVal] at write
      | some b =>
        obtain ⟨val, writable⟩ := b
        cases val <;> cases writable <;> simp [hw, throwErr, throwVal] at write
        cases write
        exact ⟨Access.withRegion (vacc.assign src v vsafe) _, _, v,
          by change (vstate.assign src v).cellAt src = _; rw [State.cellAt_assign_self, hw]; rfl,
          rfl, vsafe⟩

private theorem crossCall {r src} {u : LinkedUnit} (nz : r ≠ 0) (foreign : src.region ≠ r)
    (runs : Runs (· ≠ src.region) r (u.id + 1)) (call : ClassAliasCall r src u) : Cross r src u := by
  cases call with
  | mk fnCell allowed receiver tailSafe => exact direct nz _ _ _ _ runs foreign fnCell allowed receiver tailSafe

private def cross? (r : Nat) (src : Addr) (nz : r ≠ 0) (foreign : src.region ≠ r) (u : PreparedUnit) :
    Option (PLift (Cross r src u.unit)) := do
  match ← classAliasCross? r src u with
  | .ordinary runs safe => return ⟨ordinary nz u runs safe⟩
  | .direct runs call => return ⟨crossCall nz foreign runs call⟩

private def keep? (r : Nat) (src : Addr) (nz : r ≠ 0) (foreign : src.region ≠ r) (u : PreparedUnit) :
    Option (PLift (Keep r src u.unit)) := do
  if let some ⟨cx⟩ := cross? r src nz foreign u then return ⟨cx.keep⟩
  let ⟨row⟩ ← classAliasOwner? r src u.unit
  return ⟨owner nz row⟩

/-- A reading move carries its state invariant for each world and display. -/
@[expose] def FramedReads (ready : State World.probe) (pre crossed : List LinkedUnit) (pivot : LinkedUnit)
    (reads : List Addr := foreignReads pivot) : Prop :=
  ∀ (w : World) display, ∃ B P,
    ReadWindow (linkState w display ready) pre crossed pivot reads B P ∧
    ∀ n t, runUnits n pre (linkState w display ready) = .ok () t → ∀ a ∈ reads, ReadReady pivot t a

private theorem checkedUnits {P : LinkedUnit → Prop} {us : List PreparedUnit}
    (check : (u : PreparedUnit) → Option (PLift (P u.unit)))
    (passed : us.all (fun u => (check u).isSome) = true) : ∀ u ∈ us.map (·.unit), P u := by
  intro u hu
  obtain ⟨p, hp, rfl⟩ := List.mem_map.mp hu
  exact ((check p).get (List.all_eq_true.mp passed p hp)).down

private theorem classAliasWindow_sound {ready : State World.probe} {pre crossed : List LinkedUnit}
    {alias : LinkedUnit} {src : Addr} {B : HeapNode → Prop} (kept : KeptPivot ready pre crossed alias B)
    (reads : foreignReads alias = [src]) (keys : keyCells alias = [])
    (hs : Holds (alias.id + 1) src ready)
    (before : ∀ u ∈ pre, Keep (alias.id + 1) src u) (crossing : ∀ u ∈ crossed, Cross (alias.id + 1) src u) :
    FramedReads ready pre crossed alias := by
  intro w display
  let origin := linkState w display ready
  have initial : Holds (alias.id + 1) src origin := ⟨Access.linkState hs.1, hs.2⟩
  have held {n : Nat} {t : State w} (run : runUnits n pre origin = .ok () t) : Holds (alias.id + 1) src t :=
    runUnits_preserve n pre (fun u hu => before u hu w n) initial run
  let own := kept.forWorld w display
  refine ⟨B, fun s => Access [] B s ∧ Holds (alias.id + 1) src s, ?_, ?_⟩
  · refine ⟨own, fun _ h => h.1, ?_, ?_, ?_⟩
    · intro n t run
      exact ⟨(own.prefix _ (fun u hu => List.mem_append_left _ hu) origin t own.access run).1,
        held run⟩
    · intro n u hu t t' f h run
      exact ⟨(own.step (List.mem_append_right _ hu) h.1 run).1,
        (crossing u hu).keep w n t t' f h.2 run⟩
    · intro n u hu s h
      simpa only [reads, List.mem_singleton] using ((crossing u hu) w n s h.2).1
  · intro n t run a ha
    rw [reads, List.mem_singleton] at ha
    subst a
    obtain ⟨b, val, hc, hv, _⟩ := (held run).2
    exact ⟨⟨b, val, hc, hv⟩, by simp [keys]⟩

/-- Validate the linked initial heap and every prefix step. The class and
field effects still execute at their original positions. -/
def classAliasWindow? (ready : State World.probe) (incoming : Thunk (Option (IncomingRegions ready)))
    (pre crossed : List PreparedUnit) : (pivot : LinkedUnit) →
    Option (PLift (FramedReads ready (pre.map (·.unit)) (crossed.map (·.unit)) pivot))
  | (id, .decl .var y (.var x), env) => do
    let alias : LinkedUnit := (id, .decl .var y (.var x), env)
    let r := id + 1
    have nz : r ≠ 0 := Nat.succ_ne_zero _
    match resolved : env.vars.lookup x with
    | some src =>
      -- Most failed reading pivots do not cross a call with their class as its argument.
      guard (pre.any fun u => u.unit.id + 1 == src.region &&
        (u.unit.stmt matches .decl .var _ (.cls ..)))
      guard (crossed.any fun u => match u.unit.stmt with
        | .expr (.call (.var _) (.var receiver :: _)) => u.unit.env.vars.lookup receiver == some src
        | _ => false)
      if foreign : src.region ≠ r then
        match cell : ready.cellAt src with
        | some ⟨some v, _⟩ =>
          let allowed := readArgumentAllowed r src
          if checked : accessOk ready [] allowed = true ∧ v.nodes.all allowed = true ∧
              pre.all (fun u => (keep? r src nz foreign u).isSome) = true ∧
              crossed.all (fun u => (cross? r src nz foreign u).isSome) = true then
            let ⟨own⟩ ← (checkWindow ready incoming pre crossed alias).toOption
            return ⟨by
              obtain ⟨B, kept⟩ := own
              obtain ⟨access, val, prefixOk, crossedOk⟩ := checked
              have reads : foreignReads alias = [src] := by
                change src.region ≠ id + 1 at foreign
                simp [foreignReads, foreignReadBindings, Expr.readsNow, resolved, foreign, alias]
              exact classAliasWindow_sound kept reads rfl
                ⟨accessOk_sound access, _, v, cell, rfl, List.all_eq_true.mp val⟩
                (checkedUnits (keep? r src nz foreign) prefixOk)
                (checkedUnits (cross? r src nz foreign) crossedOk)⟩
          else none
        | _ => none
      else none
    | none => none
  | _ => none

end CoreJS.LinkedBehavior
