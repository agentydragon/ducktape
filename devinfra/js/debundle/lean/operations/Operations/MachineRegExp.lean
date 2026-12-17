module

public import Operations.MachineConstruction
public import Operations.MachineIntrinsicBudget
public import Operations.MachinePrefix
public import Operations.MachineSegments

public section

namespace EsmSplit.Approaches.Operations.MachineRegExp

open CoreJS CoreJS.Machine CoreJS.LinkedBehavior MachineConstruction

variable {w : World} {s t : State w} {a : Addr} {data : RegExpData}

/-- Both forms return the allocated object to the pending declaration.
The constructor first resolves its callee and evaluates one argument. -/
private theorem constructed {text : JSString} (read : Native w)
    (valid : regexpConstructorData [.str text] = .ok data)
    (made : alloc (regexpObject data) s = .ok a t)
    (env : Env) (k : List Frame) (n : Nat) :
    Machine.run (n+12) (.expr env (.new (.prim (.globalRef "RegExp") []) [.str text]), k) s =
      Machine.run (n+1) (.ret (.val (.obj a)), k) t := by
  have args : Arguments s env [.str text] [.str text] (n+7) (n+1) := fun _ => rfl
  rw [evaluateNew read (by decide) args (regexpConstruct valid n)]
  simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, made]
  rfl

private theorem literal (made : alloc (regexpObject data) s = .ok a t)
    (env : Env) (k : List Frame) (n : Nat) :
    Machine.run (n+2) (.expr env (.regexp data), k) s =
      Machine.run (n+1) (.ret (.val (.obj a)), k) t := by
  change ((Next.over k <$> guarded (do give (.val (.obj (← alloc (regexpObject data)))))) >>=
    Machine.run (n+1)) s = _
  simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, made]
  rfl

/-- The last write needs a live mutable cell in the allocated state.
At the immediately smaller budget it writes but cannot finish the return. -/
private theorem boundary {env : Env} {x : Name} {e : Expr} {dest : Addr} {old : Val}
    (bound : env.vars.lookup x = some dest) (live : t.cellAt dest = some ⟨some old, true⟩)
    (v : Val) (cost n : Nat)
    (step : ∀ k, Machine.run (n+cost) (.expr env e, k) s =
      Machine.run (n+1) (.ret (.val v), k) t) :
    Machine.execStmt (n+cost+1) env (.decl .var x e) s =
      if n = 0 then .fuel else .ok .normal (t.assign dest v) := by
  have write : writeVar env x v t = .ok () (t.assign dest v) := by
    simp only [writeVar, bound, M.bind_apply, getState, live]
    rfl
  change (Machine.run (n+cost) (.expr env e, [.declStmt env .var x]) >>= Ret.flow?) s = _
  rw [M.bind_apply, step, ← M.bind_apply]
  change ((Next.over [] <$> guarded (do writeVar env x v; give (.flow .normal))) >>=
    Machine.run n >>= Ret.flow?) t = _
  simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, write]
  cases n <;> rfl

private def allocation? (ps : List HostPromise) (s : State World.probe) (id : Nat)
    (env : Env) (x : Name) (e : Expr) (data : RegExpData) (cost : Nat)
    (step : ∀ {w : World}, HostPromise.Worlds ps w → ∀ {r t : State w} {a : Addr},
      alloc (regexpObject data) r = .ok a t → ∀ k n,
        Machine.run (n+cost) (.expr env e, k) r = Machine.run (n+1) (.ret (.val (.obj a)), k) t) :
    Option (MachineDeclaration.BudgetFor (HostPromise.Worlds ps) s (id, .decl .var x e, env)) := do
  let some dest := (env.vars.lookup x).attach | none
  match made : alloc (regexpObject data) {s with region := id+1} with
  | .ok a t =>
    match live : t.cellAt dest.val with
    | some ⟨some old, true⟩ =>
      return ⟨cost+2, {t.assign dest.val (.obj a) with region := 0}, by
        intro fuel w hw d
        have linked := wi_alloc (display := d) w (regexpObject data) {s with region := id+1}
        rw [made, transportResult] at linked
        have run (n : Nat) : CoreJS.inRegion id (Machine.execStmt (n+cost+1) env (.decl .var x e))
            (linkState w d s) = if n = 0 then .fuel
              else .ok .normal (linkState w d {t.assign dest.val (.obj a) with region := 0}) := by
          have one := boundary (s := {linkState w d s with region := id+1})
            (t := linkState w d t) (old := old) (e := e)
            dest.property (by exact live) (.obj a) cost n (fun k => step hw linked k n)
          simp only [CoreJS.inRegion, modifyState, M.bind_apply, one]
          cases n <;> rfl
        simp only [LinkedUnit.id, LinkedUnit.env, LinkedUnit.stmt]
        by_cases low : fuel < cost+2
        · rw [ite_eq_left low]
          have small := run 0
          rw [ite_eq_left rfl] at small
          exact Machine.Suspending.unitStep_fuel_of_le (by omega) small
        · rw [ite_eq_right low, show fuel = fuel - (cost+1) + cost + 1 by omega, run,
            ite_eq_right (by omega)]⟩
    | _ => none
  | _ => none

/-- Read the current binding and its actual heap object. A syntactically
matching function declaration alone cannot justify invoking it. -/
private def factory? (ps : List HostPromise) (s : State World.probe) (id : Nat)
    (env : Env) (x f : Name) (text : JSString) (data : RegExpData)
    (valid : regexpConstructorData [.str text] = .ok data)
    (native : ∀ w, HostPromise.Worlds ps w → Native w) :
    Option (MachineDeclaration.BudgetFor (HostPromise.Worlds ps) s
      (id, .decl .var x (.call (.var f) [.str text]), env)) := do
  let some dest := (env.vars.lookup x).attach | none
  let some src := (env.vars.lookup f).attach | none
  match cell : s.cellAt src.val with
  | some ⟨some (.obj a), mutable⟩ =>
    let some obj := (s.objAt a).attach | none
    match plain : obj.val.proxy, code : obj.val.code with
    | none, some (.closure (.mk label .normal self [p] [.ret
        (.new (.prim (.globalRef "RegExp") []) [.var y])] site) closed []) =>
      if safe : y = p ∧ "arguments" ∉ freeStmts [.ret (RegExpFactory.body p)] ∧
          newTargetName ∉ freeStmts [.ret (RegExpFactory.body p)] then
        match made : newCell ⟨some (.str text), true⟩ {s with region := id+1} with
        | .ok arg t =>
          match allocated : alloc (regexpObject data) t with
          | .ok addr u =>
            match live : u.cellAt dest.val with
            | some ⟨some old, true⟩ =>
              return ⟨27, {u.assign dest.val (.obj addr) with region := 0}, by
                intro fuel w hw d
                obtain ⟨rfl, noArgs, noTarget⟩ := safe
                let start := {linkState w d s with region := id+1}
                have entry : readVar env f start = .ok (.obj a) start := by
                  have loaded : start.cellAt src.val = some ⟨some (.obj a), mutable⟩ := cell
                  simp only [readVar, src.property, getState, M.bind_apply, loaded]
                  rfl
                have found : start.objAt a = some obj.val := obj.property
                have bound := wi_newCell (display := d) w ⟨some (.str text), true⟩ {s with region := id+1}
                rw [made, transportResult] at bound
                have built := wi_alloc (display := d) w (regexpObject data) t
                rw [allocated, transportResult] at built
                change newCell ⟨some (.str text), true⟩ start = .ok arg (linkState w d t) at bound
                have writable : (linkState w d u).cellAt dest.val = some ⟨some old, true⟩ := live
                simp only [LinkedUnit.id, LinkedUnit.env, LinkedUnit.stmt]
                by_cases low : fuel < 27
                · rw [ite_eq_left low]
                  have out := callDeclFuel (native w hw) valid noArgs noTarget found plain code
                    entry x bound built
                  have short : CoreJS.inRegion id
                      (Machine.execStmt 26 env (.decl .var x (.call (.var f) [.str text])))
                      (linkState w d s) = .fuel := by
                    unfold start at out
                    simp only [CoreJS.inRegion, modifyState, M.bind_apply, out]
                  exact Machine.Suspending.unitStep_fuel_of_le (by omega) short
                rw [ite_eq_right low]
                obtain ⟨n, rfl⟩ : ∃ n, fuel = n+27 := ⟨fuel-27, by omega⟩
                have done := callDecl (native w hw) valid noArgs noTarget found plain code entry x n
                have result : RegExpFactory.allocate text data start =
                    .ok (.obj addr) (linkState w d u) := by
                  simp only [RegExpFactory.allocate, M.bind_apply, bound, built]
                  rfl
                simp only [store, M.bind_apply, result, SharedPrefix.writeLive dest.property writable] at done
                unfold start at done
                simp only [CoreJS.inRegion, modifyState, M.bind_apply, done]
                rfl⟩
            | _ => none
          | _ => none
        | _ => none
      else none
    | _, _ => none
  | _ => none

/-- Require a read guaranteed by the effective promises for the global
constructor. A literal never looks up the global binding. -/
private def row? (ps : List HostPromise) (s : State World.probe) :
    (u : LinkedUnit) → Option (MachineDeclaration.BudgetFor (HostPromise.Worlds ps) s u)
  | (id, .funDecl fn, env) =>
    some ⟨2, {s with region := 0}, by
      intro fuel w _ d
      match fuel with
      | 0 | 1 | _+2 => rfl⟩
  | (id, .decl .var x (.call (.var f) [.str text]), env) => do
    match h : regexpConstructorData [.str text] with
    | .error _ => none
    | .ok data => ps.attach.findSome? fun
      | ⟨.observations _ obs, mem⟩ => do
        let ⟨read⟩ ← HostPromise.readEvidence obs (.binding "RegExp") (.identity IntrinsicName.regExp)
        factory? ps s id env x f text data h (fun w hw => read w (hw _ mem))
      | _ => none
  | (id, .decl .var x (.regexp data), env) =>
    allocation? ps s id env x (.regexp data) data 2 (by
      intro w _ r t a made k n
      exact literal made env k n)
  | (id, .decl .var x (.new (.prim (.globalRef "RegExp") []) [.str text]), env) => do
    match h : regexpConstructorData [.str text] with
    | .error _ => none
    | .ok data => ps.attach.findSome? fun
      | ⟨.observations _ obs, mem⟩ => do
        let ⟨read⟩ ← HostPromise.readEvidence obs (.binding "RegExp") (.identity IntrinsicName.regExp)
        allocation? ps s id env x (.new (.prim (.globalRef "RegExp") []) [.str text]) data 12
          (by
            intro w hw r t a made k n
            exact constructed (read w (hw _ mem)) h made env k n)
      | _ => none
  | _ => none

private structure Budget (ps : List HostPromise) (s : State World.probe) (us : List LinkedUnit) where
  threshold : Nat
  next : State World.probe
  run : ∀ fuel w, HostPromise.Worlds ps w → ∀ d,
    Machine.runUnits fuel us (linkState w d s) =
      if fuel < threshold then .fuel else .ok () (linkState w d next)

private def singleton? (ps : List HostPromise) (s : State World.probe) (u : LinkedUnit) :
    Option (Budget ps s [u]) := do
  if let some first := row? ps s u then
    return ⟨first.threshold, first.next, by
      intro fuel w hw d
      rw [MachinePrefix.runCons u [] (first.run fuel w hw d)]
      rfl⟩
  let ordinary ← MachinePrefix.prefixBudget? s [u] false
  return ⟨ordinary.threshold, ordinary.next, fun fuel w _ => ordinary.run fuel w⟩

/-- Other initializers still need the ordinary budget proof at the
reached state. No array iterator assumption is introduced here. -/
private def budget? (ps : List HostPromise) (s : State World.probe) :
    (us : List LinkedUnit) → Option (Budget ps s us)
  | [] => some ⟨0, s, by intro fuel w _ d; rw [ite_eq_right (Nat.not_lt_zero fuel)]; rfl⟩
  | u :: us => do
    let first ← singleton? ps s u
    let rest ← budget? ps first.next us
    return ⟨max first.threshold rest.threshold, rest.next, by
      intro fuel w hw d
      rw [← List.singleton_append, MachineExchange.append, M.bind_apply, first.run fuel w hw d]
      by_cases h : fuel < first.threshold
      · rw [ite_eq_left h, ite_eq_left (show fuel < max first.threshold rest.threshold by omega)]
      rw [ite_eq_right h]
      simp only [show (fuel < max first.threshold rest.threshold) ↔ fuel < rest.threshold by omega]
      exact rest.run fuel w hw d⟩

def compare? (ps : List HostPromise) (s : State World.probe) (us vs : List LinkedUnit) :
    Option (PLift (∀ w, HostPromise.Worlds ps w → ∀ d n,
      Machine.runUnits (n+2) us (linkState w d s) = Machine.runUnits (n+2) vs (linkState w d s))) := do
  guard (us.any fun u => match u.stmt with
    | .decl .var _ (.call (.var _) [.str _]) => true
    | .decl .var _ (.new (.prim (.globalRef "RegExp") []) [.str _]) => true
    | _ => false)
  let left ← budget? ps s us
  let right ← budget? ps s vs
  let .isTrue cost := (inferInstance : Decidable (left.threshold = right.threshold)) | none
  let ⟨same⟩ ← StateMatch.probe left.next right.next
  return ⟨by
    intro w hw d n
    rw [left.run _ w hw d, right.run _ w hw d, cost, same]⟩

end EsmSplit.Approaches.Operations.MachineRegExp

end
