module

public import EsmSplit.CoreJS.CalleeReadPrefix
public import EsmSplit.CoreJS.EvaluatorFrame
public import EsmSplit.CoreJS.ExactProjectedSwap
public import EsmSplit.CoreJS.FunctionEntry
public import EsmSplit.CoreJS.HostPromise
public import EsmSplit.CoreJS.LinkedCells
public import EsmSplit.CoreJS.LinkWorld
public import EsmSplit.CoreJS.OpaqueFrame
public import EsmSplit.CoreJS.ReadyCompletion
public import EsmSplit.CoreJS.StableIntrinsic

public section

namespace CoreJS.RegExpFactory

open LinkedBehavior

variable {w : World}

@[expose] def body (p : Name) : Expr :=
  .new (.prim (.globalRef "RegExp") []) [.var p]

@[expose] def factory (label : DisplayName) (self : Bool) (p : Name) (site : Option (Nat × Nat)) : Func :=
  .mk label .normal self [p] [.ret (body p)] site

theorem enter (closed : Env) (label : DisplayName) (self : Bool) (p : Name)
    (site : Option (Nat × Nat)) (text : JSString)
    (noArgs : "arguments" ∉ freeStmts [.ret (body p)])
    (noTarget : newTargetName ∉ freeStmts [.ret (body p)]) :
    enterFunction (W := w) (factory label self p site) closed .undef [.str text] =
      (newCell { value := some (.str text), mutable := true } >>= fun c =>
        pure { closed with this := .undef, vars := (p, c) :: closed.vars }) := by
  simpa [factory] using FunctionEntry.simpleParameter label self p [.ret (body p)] site closed (.str text)
    (by simpa only [List.contains_eq_mem, decide_eq_false_iff_not] using noArgs)
    (by simpa only [List.contains_eq_mem, decide_eq_false_iff_not] using noTarget)
    (by simp [body, varNamesOf, Stmt.varNames]) (by simp [body, lexDecls])
    (by simp [body, funDecls])

theorem body_eval {s : State w} {env : Env} {p : Name} {cell : Addr}
    {text : JSString} {data : RegExpData}
    (read : w.StableRead (.binding "RegExp") (.identity IntrinsicName.regExp))
    (valid : regexpConstructorData [.str text] = .ok data)
    (address : env.vars.lookup p = some cell)
    (value : s.cellAt cell = some ⟨some (.str text), true⟩) (n : Nat) :
    evalExpr (n + 3) env (body p) s =
      (alloc (regexpObject data) >>= fun a => pure (Val.obj a)) s := by
  have arg : readVar env p s = .ok (.str text) s := by
    simp [readVar, address, M.bind_apply, getState, value]; rfl
  change (readObservedRef (.binding "RegExp") >>= fun f =>
    evalArgs (n + 2) env [.var p] >>= constructTarget (n + 2) f f) s = _
  rw [read.readObservedRef_eq_pure (by decide), pure_bind]
  have args : evalArgs (n + 2) env [.var p] s = .ok [.str text] s := by
    simp only [evalArgs, Expr.argument, evalExpr, M.bind_apply, arg, Bool.false_eq_true, ↓reduceIte]
    rfl
  rw [bind_of_ok args]
  change constructRegExp [.str text] s = _
  unfold constructRegExp
  rw [valid]
  rfl

@[expose] def allocate (text : JSString) (data : RegExpData) : M w Val := do
  let _ ← newCell { value := some (.str text), mutable := true }
  let a ← alloc (regexpObject data)
  pure (.obj a)

private theorem invoke {s : State w} {a : Addr} {o : Obj} {label : DisplayName}
    {self : Bool} {p : Name} {site : Option (Nat × Nat)} {closed : Env}
    {text : JSString} {data : RegExpData}
    (read : w.StableRead (.binding "RegExp") (.identity IntrinsicName.regExp))
    (valid : regexpConstructorData [.str text] = .ok data)
    (noArgs : "arguments" ∉ freeStmts [.ret (body p)])
    (noTarget : newTargetName ∉ freeStmts [.ret (body p)])
    (obj : s.objAt a = some o) (plain : o.proxy = none)
    (code : o.code = some (.closure (factory label self p site) closed []))
    (sized : Sized s) (n : Nat) :
    callFn (n + 1) (.obj a) .undef [.str text] s =
      if n < 5 then .fuel else allocate text data s := by
  rw [callFn_local obj plain code rfl rfl]
  change (enterFunction (factory label self p site) closed .undef [.str text] >>= fun inner =>
    execStmts n inner [.ret (body p)] >>= Flow.functionResult) s = _
  rw [enter _ _ _ _ _ _ noArgs noTarget]
  obtain ⟨cell, t, made, _⟩ := total_newCell {value := some (.str text), mutable := true} s sized
  simp only [allocate, M.bind_apply, made]
  match n with
  | 0 | 1 | 2 | 3 | 4 => rfl
  | n + 5 =>
    let inner := { closed with this := .undef, vars := (p, cell) :: closed.vars }
    have ev := body_eval (env := inner) (p := p) read valid (by simp [inner]) (newCell_value made) n
    change ((continueBody (.ret <$> evalExpr (n + 3) inner (body p))
      (execStmts (n + 4) inner []) >>= Flow.functionResult) t) = _
    change (((evalExpr (n + 3) inner (body p) >>= fun v => pure (Flow.ret v))
      >>= fun flow => (match flow with | .normal => execStmts (n + 4) inner [] | other => pure other))
      >>= Flow.functionResult) t = _
    simp only [M.bind_apply, ev, ite_eq_right (show ¬ n + 5 < 5 by omega)]
    cases alloc (W := w) (regexpObject data) t <;> rfl

private structure ResolvedCall (ready : State World.probe) (pre : List LinkedUnit)
    (env : Env) (f : Name) (text : JSString) (data : RegExpData) : Prop where
  eval : ∀ (w : World), w.StableRead (.binding "RegExp") (.identity IntrinsicName.regExp) →
    ∀ display n (s : State w) r, runUnits n pre (linkState w display ready) = .ok () s →
    Sized { s with region := r } → ∀ fuel,
    evalExpr fuel env (.call (.var f) [.str text]) { s with region := r } =
      if fuel < 7 then .fuel else allocate text data { s with region := r }

private def checkCall (ready : State World.probe) (pre : List LinkedUnit)
    (env : Env) (f : Name) (text : JSString) (data : RegExpData)
    (valid : regexpConstructorData [.str text] = .ok data) :
    Option (PLift (ResolvedCall ready pre env f text data)) := do
  match linked : env.vars.lookup f with
  | some src =>
    match binding : ready.cellAt src with
    | some ⟨some (.obj fn), mutability⟩ =>
      if safe : pre.all (CalleeReadPrefix.checkUnit src fn) then
        match found : ready.objAt fn with
        | some o =>
          match plain : o.proxy, code : o.code with
          | none, some (.closure (.mk label .normal self [p] [.ret
              (.new (.prim (.globalRef "RegExp") []) [.var x])] site) closed []) =>
            if ok : x = p ∧ "arguments" ∉ freeStmts [.ret (body p)] ∧
                newTargetName ∉ freeStmts [.ret (body p)] then
              return ⟨by
                obtain ⟨rfl, noArgs, noTarget⟩ := ok
                constructor
                intro w read display n s r run sized fuel
                obtain ⟨cell, obj⟩ := CalleeReadPrefix.preserves safe run
                let active := { s with region := r }
                have readFn : readVar env f active = .ok (.obj fn) active := by
                  have atCell : active.cellAt src = some ⟨some (.obj fn), mutability⟩ := cell.trans binding
                  simp [readVar, linked, M.bind_apply, getState, atCell]; rfl
                match fuel with
                | 0 | 1 => rfl
                | 2 =>
                  dsimp only [active] at readFn
                  simp only [evalExpr, directExprCall, M.bind_apply, readFn]
                  rfl
                | k + 3 =>
                  change (readVar env f >>= fun fn =>
                    callFn (k + 2) fn .undef [.str text]) active = _
                  rw [bind_of_ok readFn]
                  have called := invoke (s := active) read valid noArgs noTarget
                    (obj.trans found) plain code sized (k + 1)
                  rw [called]
                  split <;> split <;> first | rfl | omega⟩
            else none
          | _, _ => none
        | none => none
      else none
    | _ => none
  | none => none

private def store (env : Env) (x : Name) (text : JSString) (data : RegExpData) : M w Flow := do
  let v ← allocate text data
  writeVar env x v
  pure .normal

private def readyVar (ready : State World.probe) (id : Nat) (env : Env) (x : Name) : Prop :=
  id + 1 < ready.heap.size ∧ id + 1 < ready.cells.size ∧
    ∃ a, env.vars.lookup x = some a ∧ a.region = id + 1 ∧ Writable ready a

private theorem readyVar.after {ready : State World.probe} {pre : List LinkedUnit}
    {id n : Nat} {env : Env} {x : Name} {s : State w} {d : Display}
    (ok : readyVar ready id env x)
    (run : runUnits n pre (linkState w d ready) = .ok () s) :
    Sized { s with region := id + 1 } ∧ DeclReady env .var x { s with region := id + 1 } := by
  obtain ⟨heap, cells, a, link, _, writable⟩ := ok
  obtain ⟨hh, hc⟩ := runUnits_preservesRegionCounts run
  exact ⟨⟨by change (s.heap[id + 1]?).isSome; simp [hh, heap, linkState],
    by change (s.cells[id + 1]?).isSome; simp [hc, cells, linkState], Nat.succ_ne_zero _⟩,
    a, link, fun _ => show Writable s a from runUnits_preservesWritable run writable⟩

private theorem resolvedStep {ready : State World.probe} {pre : List LinkedUnit}
    {id : Nat} {env : Env} {x f : Name} {text : JSString} {data : RegExpData}
    (ok : readyVar ready id env x) (resolved : ResolvedCall ready pre env f text data)
    (read : w.StableRead (.binding "RegExp") (.identity IntrinsicName.regExp))
    {d : Display} {n : Nat} {s : State w} (run : runUnits n pre (linkState w d ready) = .ok () s) :
    unitStep n (id, .decl .var x (.call (.var f) [.str text]), env) s =
      if n < 8 then .fuel else CoreJS.inRegion id (store env x text data) s := by
  change runUnit n env id (.decl .var x (.call (.var f) [.str text])) s = _
  obtain ⟨hs, _⟩ := ok.after run
  cases n with
  | zero => rfl
  | succ n =>
    have applyCall := resolved.eval w read d _ s _ run hs n
    by_cases low : n < 7
    · have short : n + 1 < 8 := by omega
      simp only [runUnit, CoreJS.inRegion, execStmt, M.bind_apply, modifyState, applyCall, low, short, ite_true]
    · have enough : ¬ n + 1 < 8 := by omega
      simp only [runUnit, CoreJS.inRegion, execStmt, M.bind_apply, modifyState, applyCall,
        ite_eq_right low, ite_eq_right enough, store]

private theorem store_done {ready : State World.probe} {pre : List LinkedUnit}
    {id : Nat} {env : Env} {x : Name} (text : JSString) (data : RegExpData)
    (ok : readyVar ready id env x) {d : Display} {n : Nat} {s : State w}
    (run : runUnits n pre (linkState w d ready) = .ok () s) :
    ∃ t, CoreJS.inRegion id (store env x text data) s = .ok .normal t := by
  obtain ⟨hs, a, link, writable⟩ := ok.after run
  obtain ⟨old, value⟩ := writable rfl
  obtain ⟨_, t, cell, sized, _⟩ := total_newCell {value := some (.str text), mutable := true} _ hs
  obtain ⟨addr, u, obj, sizedU, _⟩ := total_alloc (regexpObject data) t sized
  have keep := (newCell_ok cell).2.trans (alloc_ok obj).2
  obtain ⟨v, write, _⟩ := writeVar_ok (.obj addr) link ⟨old, keep.cells _ _ value⟩ sizedU
  refine ⟨_, inRegion_of (u := v) ?_⟩
  have allocated : allocate text data { s with region := id + 1 } = .ok (.obj addr) u := by
    simp only [allocate, M.bind_apply, cell, obj]
    rfl
  unfold store
  rw [bind_of_ok allocated, bind_of_ok write]
  rfl

private theorem swap {ready : State World.probe} {pre : List LinkedUnit} {b : LinkedUnit}
    {i : Nat} {env : Env} {x f : Name} {text : JSString} {data : RegExpData}
    (different : i ≠ b.id) (localOk : localPivotOk b = true) (first : readyVar ready i env x)
    (before : ResolvedCall ready pre env f text data)
    (after : ResolvedCall ready (pre ++ [b]) env f text data)
    (read : w.StableRead (.binding "RegExp") (.identity IntrinsicName.regExp)) (d : Display) (n : Nat)
    (settles : ∀ prior (s : State w), runUnits n prior (linkState w d ready) = .ok () s →
      (∃ g t, unitStep n b s = .ok g t) ∨ unitStep n b s = .fuel) :
    let a : LinkedUnit := (i, .decl .var x (.call (.var f) [.str text]), env)
    runUnits n (pre ++ [a,b]) (linkState w d ready) =
      runUnits n (pre ++ [b,a]) (linkState w d ready) := by
  intro a
  simp only [runUnits_append, M.bind_apply]
  cases run : runUnits n pre (linkState w d ready) with
  | throw | unknown | fuel | violated => rfl
  | ok _ s =>
    have left := resolvedStep first before read run
    have localA : Local (i + 1) (fun _ => False) (store (w := w) env x text data) := by
      obtain ⟨_, _, src, link, region, _⟩ := first
      exact ((local_newCell _).bind' fun _ => (local_alloc _).bind' fun _ => local_pure _).bind'
        fun v => (local_writeVar (fun _ h => (congrArg Addr.region (Option.some.inj (h.symm.trans link))).trans region) v).bind'
          fun _ => local_pure _
    have localB := localPivotOk_sound (W := w) localOk n
    change runUnits n [a,b] s = runUnits n [b,a] s
    rw [runUnits_cons_apply _ a [b], runUnits_cons_apply _ b [a]]
    rcases settles pre s run with ⟨g, t, step⟩ | stop
    · have tail : runUnits n (pre ++ [b]) (linkState w d ready) = .ok () t := by
        simp only [runUnits_append, M.bind_apply, run, runUnits_cons_apply, step]
        rfl
      have right := resolvedStep first after read tail
      obtain ⟨u, done⟩ := store_done text data first tail
      obtain ⟨mid, firstStep, secondStep⟩ := local_inRegion_commute different.symm localB localA
        nofun nofun s t u _ _ step done
      have finalStep : unitStep n b mid = .ok g u := secondStep
      by_cases low : n < 8 <;> simp only [a, step, left, runUnits_cons_apply, right,
        low, ↓reduceIte, firstStep, done, finalStep]
    · rw [stop, left]
      by_cases low : n < 8
      · simp only [low, ite_true]
      obtain ⟨t, done⟩ := store_done text data first run
      have tail : runUnits n (pre ++ [a]) (linkState w d ready) = .ok () t := by
        simp only [a, runUnits_append, M.bind_apply, run, runUnits_cons_apply, left, ite_eq_right low, done]
        rfl
      rcases settles _ _ tail with ⟨g, u, step⟩ | exhausted
      · obtain ⟨_, impossible, _⟩ := local_inRegion_commute different localA localB
          nofun nofun s t u _ _ done step
        change unitStep n b s = _ at impossible
        rw [stop] at impossible
        contradiction
      · simp only [ite_eq_right low, done, runUnits_cons_apply, exhausted]

/-- Check the actual linked factory and its prefix in both orders. Only a
direct global constructor with one modeled primitive string is eligible. -/
def check? (ps : List HostPromise) : ExactProjectedSwap.RuleFor (HostPromise.Worlds ps)
  | ready, pre, (i, .decl .var x (.call (.var f) [.str text]), env), b => do
    let some dst := env.vars.lookup x | none
    if ok : i ≠ b.id ∧ localPivotOk b = true ∧ env.vars.lookup x = some dst ∧
        dst.region = i + 1 ∧ writableAt ready dst = true ∧
        i + 1 < ready.heap.size ∧ i + 1 < ready.cells.size then
      have first : readyVar ready i env x := by
        obtain ⟨_, _, link, region, writable, heap, cells⟩ := ok
        exact ⟨heap, cells, dst, link, region, writable_of_writableAt writable⟩
      let ⟨settles⟩ ← ExactProjectedSwap.settlesAfter? ready b
      match valid : regexpConstructorData [.str text] with
      | .error _ => none
      | .ok data =>
        let ⟨before⟩ ← checkCall ready pre env f text data valid
        let ⟨after⟩ ← checkCall ready (pre ++ [b]) env f text data valid
        ps.attach.findSome? fun
          | ⟨.observations _ obs, mem⟩ => do
            let ⟨read⟩ ← HostPromise.readEvidence obs (.binding "RegExp") (.identity IntrinsicName.regExp)
            return ⟨fun w hw d n => swap ok.1 ok.2.1 first before after
              (read w (hw _ mem)) d n (settles w n d)⟩
          | _ => none
    else none
  | _, _, _, _ => none

end CoreJS.RegExpFactory

end
