module

public import EsmSplit.CoreJS.ClassBindingAccess
public import EsmSplit.CoreJS.LinkedPivotInit
public import EsmSplit.CoreJS.ReadArgumentFrame
public import EsmSplit.CoreJS.ThrowPivot

public section

/-! Carry the outer class binding's value and the closed heap that excludes
its cell from module instantiation up to and across the retained field call. -/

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
    (addr : env.vars.lookup fn = some a) (outside : a.region ≠ r) (dead : (s.cellAt a).bind Binding.value = none)
    (hs : Access [] (ArgumentEnvelope r src) s) (nz : r ≠ 0) (runs : Runs (· ≠ src.region) r s.region) (n : Nat) :
    let step := execStmt n env (.expr (.call (.var fn) (.var x :: tail)))
    FramesAt r (· = src) step s ∧ (step s).Accessible [] (ArgumentEnvelope r src) (FlowSafe (ArgumentEnvelope r src)) := by
  let msg := s!"cannot access '{fn}' before initialization"
  let stop : M W Flow :=
    match s.cellAt a with
    | none =>
      match W.errorRealm with
      | none => throwErr .reference msg
      | some _ => unknown "model: missing binding cell"
    | some _ => Error.raiseNative .reference msg
  have frame : ReachFrame (· ≠ src.region) r (· = src) [] (ArgumentEnvelope r src)
      (FlowSafe (ArgumentEnvelope r src)) stop := by
    unfold stop
    cases s.cellAt a with
    | none =>
      cases W.errorRealm
      · exact reachFrame_errorValue (.error .reference msg) (fun _ h => by cases h)
      · exact reachFrame_unknown _ _ _ _ _ _
    | some =>
      exact nativeErrorsFramed (fun a h => (ArgumentEnvelope.fresh r src a h).1)
        (ArgumentEnvelope.intrinsic src nz) .reference msg
  have run (t : State W) (same : t.cellAt a = s.cellAt a) (k : Nat) :
      execStmt (k + 3) env (.expr (.call (.var fn) (.var x :: tail))) t = stop t := by
    simp only [execStmt, evalExpr, directExprCall, readVar, addr, M.bind_apply, getState, same, stop]
    cases cell : s.cellAt a with
    | none => cases W.errorRealm <;> rfl
    | some b =>
      obtain ⟨val, writable⟩ := b
      simp [cell] at dead
      subst val
      cases hp : Error.prototype? W.errorRealm (some .reference) <;> cases row : t.heap[t.region]? <;>
        simp only [Error.raiseNative, hp, M.bind_apply, alloc, row, throwErr, throwVal, msg]
  match n with
  | 0 | 1 | 2 => exact ⟨⟨fun _ _ => rfl, trivial⟩, trivial⟩
  | k + 3 =>
    refine ⟨⟨fun H C => ?_, ?_⟩, ?_⟩
    · rw [run s rfl, run _ (by rw [State.cellAt_put, ite_eq_right outside])]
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
  | none => exact failedCallee env fn x tail fnCell outside live ht.1 nz runs n
  | some f =>
    obtain ⟨b, hb, hv⟩ := Option.bind_eq_some_iff.mp live
    exact readArgumentCall_frame env fn x tail (ArgumentRead.of_cell fnCell outside hb hv) (ArgumentRead.of_cell receiver foreign cell value)
      (ht.1.value fa hb hv) safe (List.all_eq_true.mp tailSafe) (ArgumentEnvelope.away (r := r) (source := src)) (ArgumentEnvelope.fresh r src)
      (ArgumentEnvelope.intrinsic src nz) ht.1 runs n

private theorem owner {r src} (nz : r ≠ 0) {id : Nat} (env : Env) (x : Name)
    (name : DisplayName) (self : Bool) (ctor : Func) (members : List ClassMember)
    (addr : env.vars.lookup x = some src) (hr : id + 1 ≠ r) (hm : literalMethods members = true)
    (safe : (env.capture (Expr.cls name self ctor members).free).nodes.all (readArgumentAllowed r src) = true) :
    Keep r src (id, .decl .var x (.cls name self ctor members), env) := by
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
      apply (same n).expr
      refine ⟨rfl, rfl, fun z hz => ?_⟩
      simp only [Env.capture, lookup_filterMap, List.mem_eraseDups, hz, ite_true]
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

private def cross? (r : Nat) (src : Addr) (nz : r ≠ 0) (foreign : src.region ≠ r) (u : PreparedUnit) :
    Option (PLift (Cross r src u.unit)) := do
  if runs : u.unit.id + 1 ≠ r ∧ u.unit.id + 1 ≠ src.region then
    if safe : u.nodes.get.all (readArgumentAllowed r src) = true then
      return ⟨ordinary nz u runs safe⟩
    else
      match shape : u.unit with
      | (id, .expr (.call (.var fn) (.var x :: tail)), env) =>
        match fnCell : env.vars.lookup fn with
        | some a =>
          if h : ArgumentEnvelope r src (.cell a) ∧ env.vars.lookup x = some src ∧
            (env.capture (freeExprs tail)).nodes.all (readArgumentAllowed r src) = true then
            return ⟨by
              rw [shape] at runs ⊢
              exact direct nz env fn x tail runs foreign fnCell h.1 h.2.1 h.2.2⟩
          else none
        | none => none
      | _ => none
  else none

private def keep? (r : Nat) (src : Addr) (nz : r ≠ 0) (foreign : src.region ≠ r) (u : PreparedUnit) :
    Option (PLift (Keep r src u.unit)) := do
  if let some ⟨cx⟩ := cross? r src nz foreign u then return ⟨cx.keep⟩
  match shape : u.unit with
  | (id, .decl .var x (.cls name self ctor ms), env) =>
    if h : env.vars.lookup x = some src ∧ id + 1 ≠ r ∧ literalMethods ms = true ∧
        (env.capture (Expr.cls name self ctor ms).free).nodes.all (readArgumentAllowed r src) = true then
      return ⟨by rw [shape]; exact owner nz env x name self ctor ms h.1 h.2.1 h.2.2.1 h.2.2.2⟩
    else none
  | _ => none

private theorem keepPrefix {r src} {n : Nat} {us : List LinkedUnit}
    (h : ∀ u ∈ us, Keep r src u) {s t : State W} (hs : Holds r src s)
    (run : runUnits n us s = .ok () t) : Holds r src t := by
  induction us generalizing s with
  | nil => cases run; exact hs
  | cons u us ih =>
    obtain ⟨f, mid, step, rest⟩ := bind_ok run
    exact ih (fun v hv => h v (List.mem_cons_of_mem _ hv)) ((h u List.mem_cons_self) _ n s mid f hs step) rest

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
  let own := kept.forWorld w display
  refine ⟨B, fun s => Access [] B s ∧ Holds (alias.id + 1) src s, ?_, ?_⟩
  · refine ⟨own, fun _ h => h.1, ?_, ?_, ?_⟩
    · intro n t run
      exact ⟨(own.prefix _ (fun u hu => List.mem_append_left _ hu) origin t own.access run).1,
        keepPrefix before initial run⟩
    · intro n u hu t t' f h run
      exact ⟨(own.step (List.mem_append_right _ hu) h.1 run).1,
        (crossing u hu).keep w n t t' f h.2 run⟩
    · intro n u hu s h
      simpa only [reads, List.mem_singleton] using ((crossing u hu) w n s h.2).1
  · intro n t run a ha
    rw [reads, List.mem_singleton] at ha
    subst a
    obtain ⟨b, val, hc, hv, _⟩ := (keepPrefix before initial run).2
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
