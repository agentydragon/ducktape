module

public import EsmSplit.CoreJS.CalleeReadPrefix
public import EsmSplit.CoreJS.CellFootprint
public import EsmSplit.CoreJS.IndepSwap
public import EsmSplit.CoreJS.LinkedPivotReads
public import EsmSplit.CoreJS.LinkWorld

public section

namespace CoreJS.ConstantCallSwap

open LinkedBehavior IndepSwap

variable {w : World}

/-- The actual object, including the proxy check, determines dispatch.
The body uses no parameters, implicit arguments, locals or captured values. -/
theorem callResult {s : State w} {a : Addr} {o : Obj} {name : DisplayName} {site : Option (Nat × Nat)}
    {self : Bool} {value : Float} {closed : Env}
    (found : s.objAt a = some o) (plain : o.proxy = none)
    (code : o.code = some (.closure (.mk name .normal self [] [.ret (.num value)] site) closed []))
    (n : Nat) :
    callFn n (.obj a) .undef [] s = if n < 4 then .fuel else .ok (.num value) s := by
  cases n with
  | zero => rfl
  | succ n =>
    simp only [callFn, dispatchCall, dispatchCallWithDeferred, proxyCallTarget, inspectProxy,
      State.proxyOf, found, Option.bind_some, plain, M.bind_apply, pure, getNonProxyObj,
      Option.isSome_none, Bool.false_eq_true, ↓reduceIte, code]
    match n with
    | 0 | 1 | 2 | _ + 3 => rfl

private def put (s : State w) (a : Addr) (v : Val) : State w :=
  { s.assign a v with region := 0 }

private def Writes (P : State w → Prop) (n : Nat) (u : LinkedUnit) (dst : Addr) (v : Val) (cost : Nat) : Prop :=
  ∀ s, P s → unitStep n u s = if n < cost then .fuel else .ok .normal (put s dst v)

private theorem callWrites {id : Nat} {env : Env} {x f : Name} {dst src a : Addr}
    {writable : Bool} {o : Obj} {name : DisplayName} {site : Option (Nat × Nat)}
    {self : Bool} {value : Float} {closed : Env}
    (linked : env.vars.lookup f = some src) (target : env.vars.lookup x = some dst)
    (plain : o.proxy = none)
    (code : o.code = some (.closure (.mk name .normal self [] [.ret (.num value)] site) closed []))
    (n : Nat) :
    Writes (fun s : State w => s.cellAt src = some ⟨some (.obj a), writable⟩ ∧ s.objAt a = some o)
      n (id, .decl .const x (.call (.var f) []), env) dst (.num value) 6 := by
  rintro s ⟨binding, obj⟩
  match n with
  | 0 | 1 | 2 => rfl
  | n + 3 =>
    let active : State w := { s with region := id + 1 }
    have read : readVar env f active = .ok (.obj a) active := by
      simp only [readVar, linked, M.bind_apply, getState, show active.cellAt src = _ from binding]
      rfl
    have called := callResult (s := active) obj plain code (n + 1)
    dsimp only [active] at read called
    simp only [unitStep, LinkedUnit.id, LinkedUnit.env, runUnit, inRegion, execStmt, evalExpr, directExprCall, evalArgs,
      M.bind_apply, modifyState, read, pure_bind, called, initVar, target]
    match n with
    | 0 | 1 | 2 | _ + 3 => rfl

variable {P : State w → Prop} {n : Nat} {u v : LinkedUnit} {a b : Addr}
  {x y : Val} {k l : Nat}

private theorem Writes.total (hu : Writes P n u a x k) : OkOrFuel P (unitStep n u) := by
  intro s hs
  rw [hu s hs]
  split
  · exact .inr rfl
  · exact .inl ⟨_, _, rfl⟩

private theorem Writes.keeps (hu : Writes P n u a x k)
    (pres : ∀ s, P s → P (put s a x)) : Keeps P (unitStep n u) := by
  intro s f t hs h
  rw [hu s hs] at h
  split at h <;> cases h
  exact pres s hs

private theorem Writes.commutes (hu : Writes P n u a x k) (hv : Writes P n v b y l)
    (ne : a ≠ b) (first : ∀ s, P s → P (put s a x)) (second : ∀ s, P s → P (put s b y)) :
    SwapOk P (unitStep n u) (unitStep n v) := by
  intro s hs mid last f g left right
  rw [hu s hs] at left
  split at left <;> cases left
  rw [hv _ (first s hs)] at right
  split at right <;> cases right
  refine ⟨put s b y, ?_, ?_⟩
  · rw [hv s hs, ite_eq_right (by assumption)]
  · rw [hu _ (second s hs), ite_eq_right (by assumption)]
    have same := congrArg (fun t : State w => Res.ok Flow.normal { t with region := 0 })
      (s.assign_comm b a y x ne.symm)
    exact same


private theorem markerWrites {id : Nat} {env : Env} {name : Name} {dst : Addr} {marker : JSString}
    (target : env.vars.lookup name = some dst) (n : Nat) :
    Writes P n (id, .decl .const name (.str marker), env) dst (.str marker) 2 := by
  intro s _
  match n with
  | 0 | 1 => rfl
  | _ + 2 =>
    simp only [unitStep, LinkedUnit.env, runUnit, inRegion, execStmt, evalExpr, initVar, target, pure_bind]
    rfl

/-- The only reads are of the linked callee cell and its non-proxy closure.
Neither result store can change either lookup, including on a second step. -/
theorem independent {id j : Nat} {env other : Env} {name : DisplayName} {site : Option (Nat × Nat)}
    {self writable : Bool} {value : Float} {closed : Env} {o : Obj} {fn src dst mark : Addr}
    {f result label : Name} {marker : JSString}
    (linked : env.vars.lookup f = some src) (target : env.vars.lookup result = some dst)
    (binding : other.vars.lookup label = some mark)
    (plain : o.proxy = none)
    (code : o.code = some (.closure (.mk name .normal self [] [.ret (.num value)] site) closed []))
    (sep : src ≠ dst ∧ src ≠ mark ∧ dst ≠ mark) (n : Nat) :
    Indep (fun s : State w => s.cellAt src = some ⟨some (.obj fn), writable⟩ ∧ s.objAt fn = some o)
      n (id, .decl .const result (.call (.var f) []), env) (j, .decl .const label (.str marker), other) := by
  let held := fun s : State w => s.cellAt src = some ⟨some (.obj fn), writable⟩ ∧ s.objAt fn = some o
  have first := callWrites (w := w) (writable := writable) (a := fn) (id := id) linked target plain code n
  have second := markerWrites (P := held) (id := j) (marker := marker) binding n
  have keep (a : Addr) (v : Val) (hne : src ≠ a) (s : State w) (h : held s) : held (put s a v) :=
    ⟨(s.cellAt_assign_other a v src hne).trans h.1, h.2⟩
  have ca := keep dst (.num value) sep.1
  have cb := keep mark (.str marker) sep.2.1
  exact ⟨first.commutes second sep.2.2 ca cb, second.commutes first sep.2.2.symm cb ca,
    first.total, second.total, first.keeps ca, second.keeps cb⟩


/-- The linked binding and the whole closure object survive every successful
path through the prefix. Isolation covers indirect access through captures. -/
theorem calleeAfterPrefix {src fn : Addr} {pre : List LinkedUnit} {n : Nat}
    {s t : State w} (same : fn.region = src.region) (nonzero : src.region ≠ 0)
    (access : Access [] (Outside src.region) s)
    (safe : ∀ u ∈ pre, IsolatedUnit src.region u)
    (run : runUnits n pre s = .ok () t) :
    t.cellAt src = s.cellAt src ∧ t.objAt fn = s.objAt fn := by
  induction pre generalizing s with
  | nil => cases run; exact ⟨rfl, rfl⟩
  | cons u rest ih =>
    obtain ⟨_, mid, step, tail⟩ := bind_ok run
    obtain ⟨next, heap, cells⟩ := isolated_rows nonzero (safe u List.mem_cons_self) access step
    obtain ⟨cell, obj⟩ := ih next (fun v hv => safe v (List.mem_cons_of_mem _ hv)) tail
    rw [cell, obj]
    simp only [State.cellAt, State.objAt, same, cells, heap, and_self]

/-- Running the declaration copies the linked supplier into the previously
empty cell. In particular a missing target cannot serve as an alias. -/
theorem save {src dst fn : Addr} {env : Env} {x f : Name} {id n : Nat}
    {s t : State w} {writable : Bool} {flow : Flow}
    (source : env.vars.lookup f = some src) (target : env.vars.lookup x = some dst)
    (binding : s.cellAt src = some ⟨some (.obj fn), writable⟩)
    (pending : s.cellAt dst = some ⟨none, false⟩)
    (run : runUnit n env id (.decl .const x (.var f)) s = .ok flow t) :
    t.cellAt dst = some ⟨some (.obj fn), false⟩ ∧ t.objAt fn = s.objAt fn := by
  match n with
  | 0 | 1 => contradiction
  | n + 2 =>
    let active : State w := { s with region := id + 1 }
    have read : readVar env f active = .ok (.obj fn) active := by
      simp only [readVar, source, M.bind_apply, getState, show active.cellAt src = _ from binding]
      rfl
    have write : runUnit (n + 2) env id (.decl .const x (.var f)) s =
        .ok .normal (put s dst (.obj fn)) := by
      dsimp only [active] at read
      simp only [runUnit, inRegion, execStmt, evalExpr, M.bind_apply, modifyState, read, initVar, target]
      rfl
    rw [write] at run
    cases run
    refine ⟨?_, rfl⟩
    exact (s.cellAt_assign_self dst (.obj fn)).trans (by rw [pending]; rfl)

/-- Before the save, protect the supplier, uninitialized destination and
closure. After the save, only the copy and the closure need protection. -/
theorem savedAfterPrefix {src dst fn : Addr} {env : Env} {x f : Name} {id : Nat}
    {before after : List LinkedUnit} {ready : State World.probe} {writable : Bool}
    (source : env.vars.lookup f = some src) (target : env.vars.lookup x = some dst)
    (binding : ready.cellAt src = some ⟨some (.obj fn), writable⟩)
    (pending : ready.cellAt dst = some ⟨none, false⟩)
    (supplier : before.all (CalleeReadPrefix.checkUnit src fn) = true)
    (empty : before.all (CalleeReadPrefix.checkUnit dst fn) = true)
    (kept : after.all (CalleeReadPrefix.checkUnit dst fn) = true)
    (w : World) (display : Display) (n : Nat) (t : State w)
    (run : runUnits n (before ++ (id, .decl .const x (.var f), env) :: after)
      (linkState w display ready) = .ok () t) :
    t.cellAt dst = some ⟨some (.obj fn), false⟩ ∧ t.objAt fn = ready.objAt fn := by
  rw [runUnits_append] at run
  obtain ⟨_, _, pre, rest⟩ := bind_ok run
  obtain ⟨_, _, copy, tail⟩ := bind_ok rest
  obtain ⟨cell, obj⟩ := CalleeReadPrefix.preserves supplier pre
  have fresh := (CalleeReadPrefix.preserves empty pre).1
  obtain ⟨saved, same⟩ := save source target (cell.trans binding) (fresh.trans pending) copy
  obtain ⟨live, closure⟩ := CalleeReadPrefix.preserves kept tail
  exact ⟨live.trans saved, closure.trans (same.trans obj)⟩

private def stable? (ready : State World.probe) (pre : List LinkedUnit) (src fn : Addr) :
    Option (PLift (∀ w display n t, runUnits n pre (linkState w display ready) = .ok () t →
      t.cellAt src = ready.cellAt src ∧ t.objAt fn = ready.objAt fn)) := do
  if framed : pre.all (CalleeReadPrefix.checkUnit src fn) then
    return ⟨fun _ _ _ _ run => CalleeReadPrefix.preserves framed run⟩
  if same : fn.region = src.region then
    let ⟨nonzero, access, safe⟩ ← checkIsolated? ready src.region (PreparedUnit.ofUnits pre)
    have isolated : ∀ u ∈ pre, IsolatedUnit src.region u := by
      rwa [PreparedUnit.ofUnits_units] at safe
    return ⟨fun _ _ _ _ run =>
      calleeAfterPrefix same nonzero (CoreJS.LinkedBehavior.Access.linkState access) isolated run⟩
  else none

/-- Carry the actual address and mutability into the existing call proof.
The function object itself must still be the one inspected in ready. -/
private def callee? (ready : State World.probe) (pre : List LinkedUnit) (src : Addr) :
    Option (Σ fn : Addr, Σ writable : Bool, PLift (∀ w display n t,
      runUnits n pre (linkState w display ready) = .ok () t →
      t.cellAt src = some ⟨some (.obj fn), writable⟩ ∧ t.objAt fn = ready.objAt fn)) := do
  match binding : ready.cellAt src with
  | some ⟨some (.obj fn), writable⟩ =>
    let ⟨stable⟩ ← stable? ready pre src fn
    return ⟨fn, writable, ⟨fun w d n t run => by
      obtain ⟨cell, obj⟩ := stable w d n t run
      exact ⟨cell.trans binding, obj⟩⟩⟩
  | some ⟨none, false⟩ =>
    -- Locate the save by linked destination, not by spelling.
    let i := pre.findIdx fun u => match u.stmt with
      | .decl .const x (.var _) => u.env.vars.lookup x == some src
      | _ => false
    match rest : pre.drop i with
    | (id, .decl .const x (.var f), env) :: after =>
      let some supplier := env.vars.lookup f | none
      if linked : env.vars.lookup f = some supplier ∧ env.vars.lookup x = some src then
        match found : ready.cellAt supplier with
        | some ⟨some (.obj fn), _⟩ =>
          if safe : (pre.take i).all (CalleeReadPrefix.checkUnit supplier fn) = true ∧
              (pre.take i).all (CalleeReadPrefix.checkUnit src fn) = true ∧
              after.all (CalleeReadPrefix.checkUnit src fn) = true then
            return ⟨fn, false, ⟨by
              intro w display n t run
              rw [← List.take_append_drop i pre, rest] at run
              exact savedAfterPrefix linked.1 linked.2 found binding safe.1 safe.2.1 safe.2.2
                w display n t run⟩⟩
          else none
        | _ => none
      else none
    | _ => none
  | _ => none

/-- Reuse the linked closure only with evidence for every state reaching the pair. -/
def check? (ready : State World.probe) : (pre : List LinkedUnit) → (u v : LinkedUnit) →
    Option (PLift (∀ w display n, runUnits n (pre ++ [u, v]) (linkState w display ready) =
      runUnits n (pre ++ [v, u]) (linkState w display ready)))
  | pre, (i, .decl .const result (.call (.var f) []), env),
      (j, .decl .const label (.str marker), other) => do
    let some src := env.vars.lookup f | none
    let some dst := env.vars.lookup result | none
    let some mark := other.vars.lookup label | none
    if linked : env.vars.lookup f = some src ∧ env.vars.lookup result = some dst ∧
        other.vars.lookup label = some mark ∧ src ≠ dst ∧ src ≠ mark ∧ dst ≠ mark then
      let ⟨a, writable, ⟨stable⟩⟩ ← callee? ready pre src
      match obj : ready.objAt a with
      | some o =>
        match plain : o.proxy, code : o.code with
        | none, some (.closure (.mk _ .normal _ [] [.ret (.num _)] site) _ []) =>
          return ⟨by
            intro w display n
            have h := independent (w := w) (id := i) (j := j) (fn := a) (site := site)
              (writable := writable)
              (marker := marker) linked.1 linked.2.1 linked.2.2.1 plain code linked.2.2.2 n
            simp only [runUnits_append, M.bind_apply]
            cases run : runUnits n pre (linkState w display ready) with
            | ok _ t =>
              obtain ⟨cell, closure⟩ := stable w display n t run
              exact h.swap [] t ⟨cell, closure.trans obj⟩
            | _ => rfl⟩
        | _, _ => none
      | none => none
    else none
  | _, _, _ => none

end CoreJS.ConstantCallSwap
