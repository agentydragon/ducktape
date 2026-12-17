module

public import Operations.MachineCoercion
public import Operations.RecursiveSource
public import Operations.SourceReadFrame

@[expose] public section

namespace EsmSplit.Approaches.Operations.SourceCallFrame

open CoreJS ModuleFiles SourceReadFrame LiveClosureSource

variable {p : CallableReceiver.Plan} {tree : Readback} {W : World}
    {rows : List Nat} {s t : State W} {r n : Nat}

/-- Constrain writes only on success, so an intervening call need not be total. -/
def Bounded (rows : List Nat) (s : State W) (m : M W α) : Prop :=
  ∀ v t, m s = .ok v t → Kept rows s t

theorem confined {m : M W α} (away : r ∉ rows) (here : s.region = r)
    (frame : Local r (fun _ => True) m) : Bounded rows s m := by
  intro v t ran
  obtain ⟨H, C, rfl, _⟩ := frame _ _ _ _ (Sees.refl here) ran
  have outside (a : Addr) (mem : a.region ∈ rows) : a.region ≠ r := fun eq => away (eq ▸ mem)
  exact ⟨fun a ha => (State.cellAt_put s r H C a).trans (ite_eq_right (outside a ha)),
    fun a ha => (State.objAt_put s r H C a).trans (ite_eq_right (outside a ha)), rfl⟩

theorem chain (first : Kept rows s t) {u : State W} (rest : Kept rows t u) : Kept rows s u :=
  ⟨fun a h => (rest.cell a h).trans (first.cell a h),
   fun a h => (rest.obj a h).trans (first.obj a h), rest.display.trans first.display⟩

/-- A single return has no block declarations. Even implicit arguments and
new.target bindings stay in the caller's allocation region. -/
theorem entry_local (name : DisplayName) (params : List Name) (e : Expr)
    (site : Option (Nat × Nat)) (closed : Env) (args : List Val) :
    Local r (fun _ => True) (enterFunction (.mk name .normal false params [.ret e] site)
      closed .undef args : M W Env) := by
  unfold enterFunction strictArgumentsBindings
  have implicit : Local r (fun _ => True)
      ((if !FuncKind.normal.isArrow && (freeStmts [.ret e]).contains "arguments" then do
        let a ← alloc (strictArgumentsObject args)
        pure [("arguments", { value := some (.obj a), mutable := true : CoreJS.Binding })]
      else pure []) : M W (List (Name × CoreJS.Binding))) := by
    split
    · exact (local_alloc _).bind' fun _ => local_pure _
    · exact local_pure _
  refine implicit.bind' fun supplied => ?_
  change Local r (fun _ => True)
    ((pure (fixedParameterBindings params args) >>= fun ps =>
      declare { closed with this := .undef }
        (((ps ++ ((varNamesOf [.ret e]).eraseDups.filter (!params.contains ·)).map
          fun x => (x, ({ value := some .undef, mutable := true } : CoreJS.Binding))) ++ supplied) ++
          newTargetBindings (.mk name .normal false params [.ret e] site) .undef) >>= fun env =>
        enterBlock env [.ret e]) : M W Env)
  refine (local_pure _).bind' fun _ => (local_declare _ _).bind' fun env => ?_
  have empty : enterBlock (W := W) env [.ret e] = pure env := by cases env; rfl
  rw [empty]
  exact local_pure _

variable (view : View p tree)

abbrev sourceCall := RecursiveSource.call (W := World.probe) (some view)

/-- A resolved ordinary descriptor supplies the method without running a
getter. This holds for both machine and recursive call dispatch. -/
theorem methodRead {s : State World.probe} {a : Addr} {v : Val} (call : Call World.probe)
    (plain : proxyLookup s a (.str "toString") = none)
    (law : ImplicitSource.Reads a s (.str "toString") v) :
    getProp call (.obj a) (.str "toString") s = .ok v s := by
  change getFrom call a (.obj a) (.str "toString") s = _
  rw [getFrom_of_noProxy call _ plain]
  exact law call

/-- Both callers can use an ordinary lookup for any dispatcher. Only
startup can fall back to checking an actual getter or proxy execution. -/
def ordinaryMethod? (s : State World.probe) (a : Addr) :
    Option {v // ∀ call : Call World.probe, getProp call (.obj a) (.str "toString") s = .ok v s} := do
  match plain : proxyLookup s a (.str "toString") with
  | none =>
    let ⟨v, law⟩ ← ImplicitSource.read? a s (.str "toString")
    return ⟨v, fun call => methodRead call plain law⟩
  | some _ => none

/-- A call frame requires the actual intrinsic, without a fallback. -/
def method? (s : State World.probe) (addr : Addr) :
    Option (PLift (∀ n, getProp (callFn n) (.obj addr) (.str "toString") s =
      .ok (.obj functionToString) s)) := do
  let ⟨.obj a, law⟩ ← ordinaryMethod? s addr | none
  let ⟨eq⟩ ← SyntaxMatch.scalarEq a functionToString
  return ⟨fun n => eq ▸ law (callFn n)⟩

/-- Certify the actual returned expression. A data lookup to the intrinsic
uses authenticated dispatch; its successful result preserves the state. -/
def site? (rows : List Nat) (s : State World.probe) (env : Env) (e : Expr) (n : Nat) :
    Option (PLift (Bounded rows s (callSite (sourceCall view (n + 1)) (n + 1) env e))) := do
  if only : e.allocOnly then
    if away : s.region ∉ rows then
      return ⟨by
        have eq : callSite (sourceCall view (n + 1)) (n + 1) env e =
            evalExpr (n + 2) env e := by cases e <;> first | rfl | cases only
        rw [eq]
        exact confined away rfl ((allocOnly_local _ _ _).1 env e only (fun _ _ _ _ => Or.inl trivial))⟩
    else none
  else
    let .callMethod (.var x) _ [] := e | none
    let ⟨shape⟩ ← SyntaxMatch.exprEq e (.callMethod (.var x) (.str "toString") [])
    match base : readVar env x s with
    | .ok (.obj addr) _ =>
      let ⟨method⟩ ← method? s addr
      return ⟨by
        intro v t ran
        rw [readVar_success_state base] at base
        simp only [shape, callSite, evalExpr, evalArgs, M.bind_apply, pure_bind, base, method,
          sourceCall, RecursiveSource.intrinsic] at ran
        have same := (dispatch_exact view ran).1
        subst t
        exact ⟨fun _ _ => rfl, fun _ _ => rfl, rfl⟩⟩
    | _ => none

def argument? (s : State World.probe) (env : Env) (e : Expr) (n : Nat) :
    Option {v // evalArgs (n + 5) env [e] s = .ok [v] s} := do
  match shape : e with
  | .num x => return ⟨.num x, by rw [shape]; rfl⟩
  | .var x =>
    match read : readVar env x s with
    | .ok v _ =>
      return ⟨v, by
        rw [readVar_success_state read] at read
        rw [shape]
        change (readVar env x >>= fun y => pure [y]) s = _
        rw [M.bind_apply, read]
        rfl⟩
    | _ => none
  | _ => none

/-- Inspect the reached ordinary callee and its single returned expression.
Entry is executed to obtain the real scope; its writes are bounded by entry_local. -/
def call? (rows : List Nat) (s : State World.probe) (env : Env) (x : Name) (arg : Expr) (n : Nat) :
    Option (PLift (Bounded rows s (rhs (sourceCall view) (n + 6) env (.call (.var x) [arg])))) := do
  if away : s.region ∉ rows then
    match read : readVar env x s with
    | .ok (.obj addr) _ =>
      let ⟨v, supplied⟩ ← argument? s env arg n
      match found : s.objAt addr with
      | some o =>
        if plain : o.proxy = none then
          match code : o.code with
          | some (.closure (.mk name .normal false params [.ret e] site) closed []) =>
            match entered : enterFunction (.mk name .normal false params [.ret e] site)
                closed .undef [v] .undef s with
            | .ok inner u =>
              let ⟨body⟩ ← site? view rows u inner e n
              return ⟨by
                intro result t ran
                rw [readVar_success_state read] at read
                simp only [rhs, callSite, directExprCall, evalExpr, M.bind_apply, read, supplied] at ran
                rw [sourceCall, RecursiveSource.call,
                  RecursiveSource.call_return callSite (some view) found plain code [v] (n + 1),
                  M.bind_apply, entered] at ran
                exact chain (confined away rfl (entry_local _ _ _ _ _ _) _ _ entered)
                  (body result t ran)⟩
            | _ => none
          | _ => none
        else none
      | none => none
    | _ => none
  else none

private theorem init_kept {env : Env} {x : Name} {dest : Addr} {v : Val}
    (slot : env.vars.lookup x = some dest) (away : dest.region ∉ rows)
    (ran : initVar env x v s = .ok () t) : Kept rows s t := by
  simp only [initVar, slot, setCell] at ran
  cases ran
  refine ⟨?_, fun _ _ => rfl, rfl⟩
  intro a ha
  have diff : a.region ≠ dest.region := fun eq => away (eq ▸ ha)
  simp [State.cellAt, Array.getElem?_modify, Ne.symm diff]

/-- The only other write is the const declaration's own store. -/
def step? (rows : List Nat) (s : State World.probe) (u : LinkedUnit) (n : Nat) :
    Option (PLift (Bounded rows s (inRegion u.id (step (sourceCall view) (n + 7) u.env u.stmt)))) := do
  if ok : independent rows u then
    return ⟨by
      intro flow t ran
      exact single (sourceCall view) ok ran⟩
  else
    match shape : u.stmt with
    | .decl .const x (.call (.var f) [arg]) =>
      match slot : u.env.vars.lookup x with
      | some dest =>
        if away : dest.region ∉ rows then
          let ⟨call⟩ ← call? view rows { s with region := u.id + 1 } u.env f arg n
          return ⟨by
            intro flow t ran
            obtain ⟨_, exec, rfl⟩ := inRegion_ok_state ran
            rw [shape, step] at exec
            obtain ⟨v, mid, called, rest⟩ := bind_ok exec
            obtain ⟨_, _, store, done⟩ := bind_ok rest
            cases done
            have frame := chain (call v mid called) (init_kept slot away store)
            exact ⟨frame.cell, frame.obj, frame.display⟩⟩
        else none
      | none => none
    | _ => none

/-- Each proof uses the actual state reached by the preceding units.
No endpoint comparison is used to establish preservation. -/
def prefix? (rows : List Nat) (n : Nat) (s : State World.probe) (xs : List LinkedUnit) :
    Option (PLift (Bounded rows s (units (sourceCall view) (n + 7) xs))) := do
  match shape : xs with
  | [] => return ⟨by intro v t ran; rw [shape] at ran; cases ran; exact ⟨fun _ _ => rfl, fun _ _ => rfl, rfl⟩⟩
  | u :: us =>
    let ⟨head⟩ ← step? view rows s u n
    match ran : inRegion u.id (step (sourceCall view) (n + 7) u.env u.stmt) s with
    | .ok flow mid =>
      let ⟨tail⟩ ← prefix? rows n mid us
      return ⟨by
        intro v t ok
        rw [shape] at ok
        change (inRegion u.id (step (sourceCall view) (n + 7) u.env u.stmt) >>=
          fun _ => units (sourceCall view) (n + 7) us) s = _ at ok
        rw [M.bind_apply, ran] at ok
        exact chain (head flow mid ran) (tail v t ok)⟩
    | _ => none

end EsmSplit.Approaches.Operations.SourceCallFrame

end
