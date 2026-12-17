module

public import EsmSplit.CoreJS.CalleeReadPrefix
public import EsmSplit.CoreJS.CellFootprint
public import EsmSplit.CoreJS.EvalLiteralValue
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
    rw [callFn_local found plain code rfl rfl]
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


private theorem markerWrites {id : Nat} {env : Env} {name : Name} {dst : Addr} {rhs : Expr} {marker : Val}
    (target : env.vars.lookup name = some dst) (literal : rhs.literalValue? = some marker) (n : Nat) :
    Writes P n (id, .decl .const name rhs, env) dst marker 2 := by
  intro s _
  match n with
  | 0 | 1 => rfl
  | k + 2 =>
    simp only [unitStep, LinkedUnit.env, runUnit, inRegion, execStmt, evalExpr_literalValue literal, initVar, target, pure_bind]
    rfl

/-- The only reads are of the linked callee cell and its non-proxy closure.
Neither result store can change either lookup, including on a second step. -/
theorem independent {id j : Nat} {env other : Env} {name : DisplayName} {site : Option (Nat × Nat)}
    {self writable : Bool} {value : Float} {closed : Env} {o : Obj} {fn src dst mark : Addr}
    {f result label : Name} {rhs : Expr} {marker : Val}
    (linked : env.vars.lookup f = some src) (target : env.vars.lookup result = some dst)
    (binding : other.vars.lookup label = some mark) (literal : rhs.literalValue? = some marker)
    (plain : o.proxy = none)
    (code : o.code = some (.closure (.mk name .normal self [] [.ret (.num value)] site) closed []))
    (sep : src ≠ dst ∧ src ≠ mark ∧ dst ≠ mark) (n : Nat) :
    Indep (fun s : State w => s.cellAt src = some ⟨some (.obj fn), writable⟩ ∧ s.objAt fn = some o)
      n (id, .decl .const result (.call (.var f) []), env) (j, .decl .const label rhs, other) := by
  let held := fun s : State w => s.cellAt src = some ⟨some (.obj fn), writable⟩ ∧ s.objAt fn = some o
  have first := callWrites (w := w) (writable := writable) (a := fn) (id := id) linked target plain code n
  have second := markerWrites (P := held) (id := j) (marker := marker) binding literal n
  have keep (a : Addr) (v : Val) (hne : src ≠ a) (s : State w) (h : held s) : held (put s a v) :=
    ⟨(s.cellAt_assign_other a v src hne).trans h.1, h.2⟩
  have ca := keep dst (.num value) sep.1
  have cb := keep mark marker sep.2.1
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
    (supplier : CalleeReadPrefix.checkPrefix src fn before = true)
    (empty : CalleeReadPrefix.checkPrefix dst fn before = true)
    (kept : CalleeReadPrefix.checkPrefix dst fn after = true)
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

/-- Keep the route to the actual callee, including the linked save when
the source starts uninitialized. -/
inductive Callee (ready : State World.probe) (pre : List LinkedUnit) (src fn : Addr) : Bool → Prop where
  | framed {writable} (binding : ready.cellAt src = some ⟨some (.obj fn), writable⟩)
      (safe : CalleeReadPrefix.checkPrefix src fn pre = true) : Callee ready pre src fn writable
  | isolated {writable} (binding : ready.cellAt src = some ⟨some (.obj fn), writable⟩)
      (same : fn.region = src.region) (nonzero : src.region ≠ 0)
      (access : Access [] (Outside src.region) ready)
      (safe : ∀ u ∈ pre, IsolatedUnit src.region u) : Callee ready pre src fn writable
  | saved {id : Nat} {env : Env} {x f : Name} {before after : List LinkedUnit}
      {supplier : Addr} {writable : Bool}
      (cut : pre = before ++ (id, .decl .const x (.var f), env) :: after)
      (source : env.vars.lookup f = some supplier) (target : env.vars.lookup x = some src)
      (found : ready.cellAt supplier = some ⟨some (.obj fn), writable⟩)
      (pending : ready.cellAt src = some ⟨none, false⟩)
      (supplierSafe : CalleeReadPrefix.checkPrefix supplier fn before = true)
      (empty : CalleeReadPrefix.checkPrefix src fn before = true)
      (kept : CalleeReadPrefix.checkPrefix src fn after = true) : Callee ready pre src fn false

theorem Callee.reached {ready pre src fn writable}
    (callee : Callee ready pre src fn writable) (w : World) (d : Display) (n : Nat) (t : State w)
    (run : runUnits n pre (linkState w d ready) = .ok () t) :
    t.cellAt src = some ⟨some (.obj fn), writable⟩ ∧ t.objAt fn = ready.objAt fn := by
  cases callee with
  | framed binding safe =>
    obtain ⟨cell, obj⟩ := CalleeReadPrefix.preserves safe run
    exact ⟨cell.trans binding, obj⟩
  | isolated binding same nonzero access safe =>
    obtain ⟨cell, obj⟩ := calleeAfterPrefix same nonzero (CoreJS.LinkedBehavior.Access.linkState access) safe run
    exact ⟨cell.trans binding, obj⟩
  | saved cut source target found pending supplierSafe empty kept =>
    rw [cut] at run
    exact savedAfterPrefix source target found pending supplierSafe empty kept w d n t run

private def callee? (ready : State World.probe) (pre : List LinkedUnit) (src : Addr) :
    Option (Σ fn : Addr, Σ writable : Bool, PLift (Callee ready pre src fn writable)) := do
  match binding : ready.cellAt src with
  | some ⟨some (.obj fn), writable⟩ =>
    if framed : CalleeReadPrefix.checkPrefix src fn pre then
      return ⟨fn, writable, ⟨.framed binding framed⟩⟩
    if same : fn.region = src.region then
      let ⟨nonzero, access, safe⟩ ← checkIsolated? ready src.region (PreparedUnit.ofUnits pre)
      have isolated : ∀ u ∈ pre, IsolatedUnit src.region u := by
        rwa [PreparedUnit.ofUnits_units] at safe
      return ⟨fn, writable, ⟨.isolated binding same nonzero access isolated⟩⟩
    else none
  | some ⟨none, false⟩ =>
    -- Locate the save by linked destination, not by spelling.
    let i := pre.findIdx fun u => match u.stmt with
      | .decl .const x (.var _) => u.env.vars.lookup x == some src
      | _ => false
    match rest : pre.drop i with
    | (id, .decl .const x (.var f), env) :: after =>
      let ⟨supplier, supplierLookup⟩ ← (env.vars.lookup f).attach
      if saveDest : env.vars.lookup x = some src then
        match found : ready.cellAt supplier with
        | some ⟨some (.obj fn), _⟩ =>
          if safe : CalleeReadPrefix.checkPrefix supplier fn (pre.take i) = true ∧
              CalleeReadPrefix.checkPrefix src fn (pre.take i) = true ∧
              CalleeReadPrefix.checkPrefix src fn after = true then
            have cut : pre = pre.take i ++ (id, .decl .const x (.var f), env) :: after := by
              rw [← rest, List.take_append_drop]
            return ⟨fn, false, ⟨.saved cut supplierLookup saveDest found binding safe.1 safe.2.1 safe.2.2⟩⟩
          else none
        | _ => none
      else none
    | _ => none
  | _ => none

/-- Both declarations, their actual destinations and the callable object
are checked before the exchange can enter a replay trace. -/
inductive Certificate (ready : State World.probe) (pre : List LinkedUnit) :
    LinkedUnit → LinkedUnit → Prop where
  | call {i j : Nat} {env other closed : Env} {f result label : Name} {marker : JSString}
      {src dst mark a : Addr} {writable self : Bool} {o : Obj} {name : DisplayName}
      {value : Float} {site : Option (Nat × Nat)}
      (linked : env.vars.lookup f = some src) (target : env.vars.lookup result = some dst)
      (binding : other.vars.lookup label = some mark)
      (distinct : src ≠ dst ∧ src ≠ mark ∧ dst ≠ mark)
      (callee : Callee ready pre src a writable) (obj : ready.objAt a = some o)
      (plain : o.proxy = none)
      (code : o.code = some (.closure (.mk name .normal self [] [.ret (.num value)] site) closed [])) :
      Certificate ready pre (i, .decl .const result (.call (.var f) []), env)
        (j, .decl .const label (.str marker), other)

def certificate? (ready : State World.probe) : (pre : List LinkedUnit) → (u v : LinkedUnit) →
    Option (PLift (Certificate ready pre u v))
  | pre, (i, .decl .const result (.call (.var f) []), env),
      (j, .decl .const label (.str marker), other) => do
    let ⟨src, srcLookup⟩ ← (env.vars.lookup f).attach
    let ⟨dst, dstLookup⟩ ← (env.vars.lookup result).attach
    let ⟨mark, markLookup⟩ ← (other.vars.lookup label).attach
    if distinct : src ≠ dst ∧ src ≠ mark ∧ dst ≠ mark then
      let ⟨a, _, ⟨callee⟩⟩ ← callee? ready pre src
      match obj : ready.objAt a with
      | some o =>
        match plain : o.proxy, code : o.code with
        | none, some (.closure (.mk _ .normal _ [] [.ret (.num _)] _) _ []) =>
          return ⟨.call srcLookup dstLookup markLookup distinct callee obj plain code⟩
        | _, _ => none
      | none => none
    else none
  | _, _, _ => none

theorem Certificate.runs {ready pre u v} (cert : Certificate ready pre u v) :
    ∀ w display n, runUnits n (pre ++ [u, v]) (linkState w display ready) =
      runUnits n (pre ++ [v, u]) (linkState w display ready) := by
  cases cert with
  | @call i j env other closed f result label marker src dst mark a writable self o name value site
      linked target binding distinct callee obj plain code =>
    intro w display n
    have h := independent (w := w) (id := i) (j := j) (fn := a) (site := site)
      (writable := writable) (rhs := .str marker) linked target binding rfl plain code distinct n
    simp only [runUnits_append, M.bind_apply]
    cases run : runUnits n pre (linkState w display ready) with
    | ok _ t =>
      obtain ⟨cell, closure⟩ := callee.reached w display n t run
      exact h.swap [] t ⟨cell, closure.trans obj⟩
    | _ => rfl

def check? (ready : State World.probe) (pre : List LinkedUnit) (u v : LinkedUnit) :
    Option (PLift (∀ w display n, runUnits n (pre ++ [u, v]) (linkState w display ready) =
      runUnits n (pre ++ [v, u]) (linkState w display ready))) :=
  (certificate? ready pre u v).map fun ⟨cert⟩ => ⟨cert.runs⟩

end CoreJS.ConstantCallSwap
