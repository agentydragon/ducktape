module

public import EsmSplit.CoreJS.ExpressionFrame
public import EsmSplit.CoreJS.IteratorFrame
public import EsmSplit.CoreJS.ObjectFrame
public import EsmSplit.CoreJS.OpaqueClosureFrame
public import EsmSplit.CoreJS.Request.Dispatch

@[expose] public section

/-! Prove the reachability frame for the actual mutually recursive CoreJS evaluator by fuel induction. -/

namespace CoreJS

variable {W : World}

structure EvaluatorFrames (W : World) (G : Nat → Prop) (n r : Nat) (R : Addr → Prop)
    (A : HeapNode → Prop) :
    Prop where
  expr :
    ∀ cells env e,
      Env.Safe A env →
        ReachFrame G r R cells A (SafeVal A) (evalExpr n env e : M W Val)
  args :
    ∀ cells env es,
      Env.Safe A env →
        ReachFrame G r R cells A (fun vs => ∀ v ∈ vs, SafeVal A v) (evalArgs n env es : M W _)
  target :
    ∀ cells env t,
      Env.Safe A env →
        ReachFrame G r R cells A (RefSafe A) (evalTarget n env t : M W Ref)
  props :
    ∀ cells env a ps,
      Env.Safe A env →
        A (.obj a) → ReachFrame G r R cells A (fun _ => True) (evalProps n env a ps : M W Unit)
  members :
    ∀ cells env p c ms,
      Env.Safe A env →
        A (.obj p) →
        A (.obj c) → ReachFrame G r R cells A (fun _ => True) (evalMembers n env p c ms : M W _)
  fields :
    ∀ cells env a fs,
      Env.Safe A env →
        A (.obj a) → ReachFrame G r R cells A (fun _ => True) (evalFields n env a fs : M W Unit)
  call : ∀ cells, CallFramed G r R cells A (callFn n : Call W)
  construct :
    ∀ cells t f args,
      SafeVal A t →
        SafeVal A f →
        (∀ v ∈ args, SafeVal A v) →
        ReachFrame G r R cells A (SafeVal A) (constructTarget n t f args : M W Val)
  binding :
    ∀ cells env kind p v,
      Env.Safe A env →
        SafeVal A v → ReachFrame G r R cells A (fun _ => True) (bindPattern n env kind p v : M W Unit)
  stmt :
    ∀ cells env st,
      Env.Safe A env →
        ReachFrame G r R cells A (FlowSafe A) (execStmt n env st : M W Flow)
  stmts :
    ∀ cells env ss,
      Env.Safe A env →
        ReachFrame G r R cells A (FlowSafe A) (execStmts n env ss : M W Flow)
  loop :
    ∀ cells env fresh test update body postTest,
      Env.Safe A env →
        ReachFrame G r R cells A (FlowSafe A) (loop n env fresh test update body postTest : M W Flow)
  converse :
    ∀ code cells told, ReachFrame G r R cells A (SafeVal A) (converse n code cells told : M W Val)

/-- The frame for any envelope that excludes the protected region and read
bindings, admits the fresh records of every region `G` lets a unit run in, and
contains the intrinsic objects. Smaller envelopes leave out unreachable rows. -/
theorem evaluatorFramesIn (W : World) {G : Nat → Prop} {r : Nat} {R : Addr → Prop}
    {A : HeapNode → Prop} (away : Away r R A)
    (fresh : ∀ a : Addr, Runs G r a.region → A (.obj a) ∧ A (.cell a))
    (intrinsic : ∀ i, A (.obj ⟨0, i⟩)) (n : Nat) : EvaluatorFrames W G n r R A := by
  have cell (a : Addr) (h : Runs G r a.region) : A (.cell a) := (fresh a h).2
  have object (a : Addr) (h : Runs G r a.region) : A (.obj a) := (fresh a h).1
  have objectRoot : A (.obj objectProto) := intrinsic _
  have functionRoot : A (.obj functionProto) := intrinsic _
  have prototypeRoot (kind : FuncKind) : A (.obj kind.instanceProto) := by
    cases kind <;> exact intrinsic _
  have intrinsicRoot (f : Func) : A (.obj f.intrinsicProto) := by
    unfold Func.intrinsicProto
    cases f.kind <;> exact intrinsic _
  have arrayRoot : A (.obj arrayProto) := intrinsic _
  have arrayIteratorRoot : A (.obj arrayIteratorProto) := intrinsic _
  have regexpRoot : A (.obj regexpProto) := intrinsic _
  have allocate (cells : List (Option Addr)) (o : Obj) (ho : ∀ node ∈ o.nodes, A node) :
    ReachFrame G r R cells A (fun a => A (.obj a)) (alloc o : M W Addr) :=
    reachFrame_alloc o ho object
  have make (cells : List (Option Addr)) (env : Env) (safe : Env.Safe A env) (f : Func)
    (displayName : DisplayName := f.display) :
    ReachFrame G r R cells A (SafeVal A) (makeFunc env f displayName : M W Val) :=
    reachFrame_makeFunc away cell prototypeRoot intrinsicRoot (allocate cells) env safe f
      displayName
  have enter (cells : List (Option Addr)) (env : Env) (ss : List Stmt)
    (safe : Env.Safe A env) :
    ReachFrame G r R cells A (fun env' => ∀ node ∈ env'.nodes, A node)
      (enterBlock env ss : M W Env) :=
    reachFrame_enterBlock away cell prototypeRoot intrinsicRoot (allocate cells) env safe ss
  have enterCall (cells : List (Option Addr)) (f : Func) (env : Env) (this : Val) (args : List Val)
    (target : Val) (safe : Env.Safe A env) (ht : SafeVal A this)
    (ha : ∀ arg ∈ args, SafeVal A arg) (hn : SafeVal A target) :
    ReachFrame G r R cells A (fun env' => ∀ node ∈ env'.nodes, A node)
      (enterFunction f env this args target : M W Env) :=
    reachFrame_enterFunction away cell prototypeRoot intrinsicRoot arrayRoot (allocate cells) f env
      safe this ht args ha target hn
  induction n using Nat.strongRecOn with
  | ind n ih =>
    cases n with
    | zero =>
      constructor
      · intros; exact reachFrame_fuel
      · intros; exact reachFrame_fuel
      · intros; exact reachFrame_fuel
      · intros; exact reachFrame_fuel
      · intros; exact reachFrame_fuel
      · intros; exact reachFrame_fuel
      · intro cells f this args hf ht ha; exact reachFrame_fuel
      · intros; exact reachFrame_fuel
      · intros; exact reachFrame_fuel
      · intros; exact reachFrame_fuel
      · intros; exact reachFrame_fuel
      · intros; exact reachFrame_fuel
      · intros; exact reachFrame_fuel
    | succ n =>
      have prev := ih n (Nat.lt_succ_self _)
      have convo code cells told (_ : ∀ a, some a ∈ cells → A (.cell a)) :=
        prev.converse code cells told
      have createObject (cells : List (Option Addr)) (env : Env) (safe : Env.Safe A env)
        (ps : List PropDef) :
        ReachFrame G r R cells A (SafeVal A) (evalExpr (n + 1) env (.obj ps) : M W Val) := by
        simp only [evalExpr]
        apply
          (allocate cells { proto := some objectProto, props := [] }
              (by simpa [Obj.nodes] using objectRoot)).bind
        intro addr ha
        exact
          (prev.props cells env addr ps safe ha).bind fun _ _ =>
            reachFrame_pure r R cells A (Val.obj addr) (safeVal_obj.2 ha)
      have runBody (cells : List (Option Addr)) (f : Func) (closed : Env) (this : Val)
        (args : List Val) (safe : Env.Safe A closed) (ht : SafeVal A this)
        (ha : ∀ a ∈ args, SafeVal A a) :
        ReachFrame G r R cells A (SafeVal A)
          (do
            let env ← enterFunction f closed this args
            Flow.functionResult (← execStmts n env f.body) : M W Val) := by
        apply (enterCall cells f closed this args .undef safe ht ha (fun _ h => by cases h)).bind
        intro env henv
        apply (prev.stmts cells env f.body henv).bind
        intro flow safe
        cases flow
        case ret v => exact reachFrame_pure r R cells A v (safe v rfl)
        all_goals exact reachFrame_pure r R cells A Val.undef (fun _ h => by cases h)
      constructor
      · intro cells env e safe
        apply
          evalExpr_reachFrame_step away (nativeErrorsFramed object intrinsic) env safe objectRoot arrayRoot intrinsic
            (reachFrame_prim away (callFn n) (prev.call cells) object objectRoot arrayRoot
              (intrinsic _) intrinsic)
            (fun e => prev.expr cells env e safe) (fun es => prev.args cells env es safe)
            (fun t => prev.target cells env t safe) (prev.call cells)
            (fun f es sf sa => prev.construct cells f f es sf sf sa)
            (fun f => make cells env safe f) regexpRoot (allocate cells)
            (createObject cells env safe)
        · exact
            evalArray_reachFrame_step env arrayRoot (fun es => prev.args cells env es safe)
              (allocate cells)
        · exact
            evalClass_reachFrame_step away object cell objectRoot functionRoot env safe
              (prev.members cells) (prev.expr cells)
        · exact
            evalDerived_reachFrame_step away object cell objectRoot arrayRoot intrinsic functionRoot env safe
              (prev.call cells) (prev.expr cells) (prev.members cells)
      · intro cells env es safe
        exact
          evalArgs_reachFrame_step (fun e => prev.expr cells env e safe)
            (fun es => prev.args cells env es safe)
            (iteratorValues_reachFrame away (callFn n) (prev.call cells) objectRoot arrayRoot intrinsic arrayIteratorRoot n)
            es
      · intro cells env t safe
        exact evalTarget_reachFrame_step away safe (fun e => prev.expr cells env e safe) t
      · intro cells env a ps safe ha
        have makeMethod (home : Addr) (h : A (.obj home)) (key : PropertyKey) (affix : String)
          (f : Func) :
          ReachFrame G r R cells A (SafeVal A) (makeClassMethod env home key affix f : M W Val) := by
          have available := safe.setHome (some home) (by simpa using h)
          cases key with
          | str name => exact make cells _ available f (.fixed (affix ++ name))
          | symbol id =>
            cases id with
            | wellKnown sym => exact make cells _ available f (.fixed (affix ++ s!"[{sym.description}]"))
            | registered | fresh => exact reachFrame_unknown r R cells A _ _
        exact
          evalProps_reachFrame_step away env ha (prev.call cells)
            (fun e => prev.expr cells env e safe) makeMethod
            (fun ps => prev.props cells env a ps safe ha) ps
      · intro cells env p c ms safe hp hc
        have makeMethod (home : Addr) (h : A (.obj home)) (key : PropertyKey) (affix : String)
          (f : Func) :
          ReachFrame G r R cells A (SafeVal A) (makeClassMethod env home key affix f : M W Val) := by
          have available := safe.setHome (some home) (by simpa using h)
          cases key with
          | str name => exact make cells _ available f (.fixed (affix ++ name))
          | symbol id =>
            cases id with
            | wellKnown sym => exact make cells _ available f (.fixed (affix ++ s!"[{sym.description}]"))
            | registered | fresh => exact reachFrame_unknown r R cells A _ _
        exact
          evalMembers_reachFrame_step away env hp hc (fun e => prev.expr cells env e safe)
            makeMethod (fun ms => prev.members cells env p c ms safe hp hc) ms
      · intro cells env a fs safe ha
        exact
          evalFields_reachFrame_step away env ha (fun e => prev.expr cells env e safe)
            (fun fs => prev.fields cells env a fs safe ha) fs
      · intro cells
        exact callFn_reachFrame_of_steps away (nativeErrorsFramed object intrinsic)
          (prev.call cells) (intrinsic _) objectRoot (intrinsic _)
          regexpRoot object convo
          (fun args safe => reachFrame_reflectedGetWith away (callFn n) (nativeErrorsFramed object intrinsic) (prev.call cells) args safe)
          (fun args safe =>
            reachFrame_reflectedSetWith away (callFn n) (nativeErrorsFramed object intrinsic) (prev.call cells) args safe)
          (fun op args safe =>
            reachFrame_prim away (callFn n) (prev.call cells) object objectRoot arrayRoot
              (intrinsic _) intrinsic op args safe)
          (runBody cells)
          (fun framed f closed this args promise safe ht ha hp =>
            (enterCall cells f closed this args .undef safe ht ha (fun _ h => by cases h)).bind fun env henv =>
              runAsyncBody_reachFrame away (nativeErrorsFramed object intrinsic) object (intrinsic _) (intrinsic _)
                (prev.call cells) framed (prev.stmts cells) hp henv f.body)
      · intro cells
        exact
          constructTarget_reachFrame_of_steps away (nativeErrorsFramed object intrinsic) (intrinsic _) objectRoot (fun _ => intrinsic _)
            (intrinsic _) intrinsic regexpRoot
            (allocate cells)
            (prev.call cells) convo (prev.fields cells) (enterCall cells) (prev.stmts cells)
            (prev.args cells) (prev.construct cells)
      · intro cells env kind p v safe hv
        exact
          bindPattern_reachFrame_step away env safe (fun e => prev.expr cells env e safe)
            (reachFrame_getProp away (callFn n) (prev.call cells) objectRoot arrayRoot intrinsic)
            (fun kind p v hv => prev.binding cells env kind p v safe hv)
            (fun kind items rest value hv =>
              bindArrayPattern_reachFrame away (callFn n) (prev.call cells) objectRoot
                arrayIteratorRoot arrayRoot intrinsic (allocate cells) n (bindPattern n env kind)
                (fun p v hv => prev.binding cells env kind p v safe hv) items rest value hv)
            kind p v hv
      · intro cells env st safe
        exact
          execStmt_reachFrame_step away cell (fun e env h => prev.expr cells env e h)
            (prev.stmt cells) (prev.binding cells) (prev.stmts cells) (prev.loop cells)
            (enter cells)
            (fun e kind pattern source body he =>
              forOf_reachFrame_step away (prev.call cells) objectRoot arrayRoot intrinsic arrayIteratorRoot
                (fun exp env h => prev.expr cells env exp h) (prev.binding cells) (prev.stmt cells)
                (enter cells) e he kind pattern source body)
            (execOpaque_reachFrame_step away object objectRoot functionRoot convo) env safe st
      · intro cells env ss safe
        exact execStmts_reachFrame_step (prev.stmt cells) (prev.stmts cells) env safe ss
      · intro cells env fresh test update body postTest safe
        exact
          loop_reachFrame_step away cell (fun e env h => prev.expr cells env e h) (prev.stmt cells)
            (prev.loop cells) env safe fresh test update body postTest
      · intro code cells told
        apply converse_reachFrame r R cells A code (n + 1) _ told
        intro k hk req _
        have lower := ih k hk
        exact
          perform_reachFrame away object intrinsic (callFn k) (construct k) code (lower.call cells)
            (fun f vs hf ha => lower.construct cells f f vs hf hf ha) req

/-- The maximal envelope: everything outside the protected region and the read bindings. -/
theorem evaluatorFrames (W : World) {r : Nat} (hr : r ≠ 0) {R : Addr → Prop}
    (notRead : ∀ a, a.region ≠ r → ¬R a) (n : Nat) :
    EvaluatorFrames W (fun _ => True) n r R (Unprotected r R) :=
  evaluatorFramesIn W (unprotected_away r R) (fun a h => ⟨h.1, h.1, notRead a h.1⟩)
    (fun _ => Ne.symm hr) n

private def rowNodes (rows : Array (Array α)) (nodes : α → List HeapNode) : List HeapNode :=
  rows.toList.flatMap fun row => row.toList.flatMap nodes

private theorem mem_rowNodes {rows : Array (Array α)} {nodes : α → List HeapNode} {a : Addr}
    (found : (rows[a.region]?).bind (·[a.index]?) = some x) (mem : node ∈ nodes x) :
    node ∈ rowNodes rows nodes := by
  obtain ⟨row, hr, hi⟩ := Option.bind_eq_some_iff.mp found
  exact List.mem_flatMap.mpr ⟨row, Array.mem_toList_iff.mpr (Array.mem_of_getElem? hr),
    List.mem_flatMap.mpr ⟨x, Array.mem_toList_iff.mpr (Array.mem_of_getElem? hi), mem⟩⟩

/-- Even a malformed input contains only finitely many region references. Protecting a region
outside them all discharges the frame premises without requiring any inaccessible input cell. -/
private theorem existsUnusedRegion (s : State W) (env : Env) :
    ∃ r, r ≠ 0 ∧ s.region ≠ r ∧
      (∀ n ∈ env.nodes, n.addr.region ≠ r) ∧ Access [] (fun n => n.addr.region ≠ r) s := by
  let refs := env.nodes ++ s.world.handed.toList.map HeapNode.obj ++
    rowNodes s.heap Obj.nodes ++ rowNodes s.cells Binding.nodes
  let regions := s.region :: refs.map (fun n => n.addr.region)
  let r := regions.max?.getD 0 + 1
  have outside (i : Nat) (hi : i ∈ regions) : i ≠ r :=
    Nat.ne_of_lt (Nat.lt_succ_of_le (List.le_max?_getD_of_mem hi))
  have safe (n : HeapNode) (h : n ∈ refs) : n.addr.region ≠ r :=
    outside _ (List.mem_cons_of_mem _ (List.mem_map.mpr ⟨n, h, rfl⟩))
  refine ⟨r, Nat.succ_ne_zero _, outside _ List.mem_cons_self, ?_, ?_⟩
  · intro n hn; exact safe n (by simp [refs, hn])
  · refine ⟨?_, by simp, ?_⟩
    · intro a ha; exact safe (.obj a) (by simp [refs, ha])
    · intro _ dst _ edge
      cases edge with
      | obj found mem => exact safe dst (by simp [refs, mem_rowNodes found mem])
      | cell found mem => exact safe dst (by simp [refs, mem_rowNodes found mem])

private theorem execStmt_preservesOutside (n : Nat) (env : Env) (st : Stmt) (s : State W) :
    ∃ r, (execStmt n env st s).Preserves r (fun _ => False) s := by
  obtain ⟨r, nonzero, outside, safe, access⟩ := existsUnusedRegion s env
  let A := fun (node : HeapNode) => node.addr.region ≠ r
  have away : Away r (fun _ => False) A := ⟨fun _ h => h, fun _ _ h => h⟩
  have frame := evaluatorFramesIn W (G := fun _ => True) away (fun _ h => ⟨h.1, h.1⟩)
    (fun _ => Ne.symm nonzero) n
  exact ⟨r, (frame.stmt [] env st safe).preserves s access ⟨outside, trivial⟩⟩

/-- A bounded statement retains all allocated binding addresses and own
properties of sealed objects outside its allocation region. Throws retain
both facts when an opaque request or catch handler resumes evaluation. -/
theorem execStmt_preservesLiveAndSealed (n : Nat) (env : Env) (st : Stmt) (s : State W) :
    Res.StateOutcome
      (fun t =>
      (∀ a, (s.cellAt a).isSome → (t.cellAt a).isSome) ∧
        ∀ a, a.region ≠ s.region → W.sealedBy a ≠ none →
          (t.objAt a).map Obj.propertySnapshot = (s.objAt a).map Obj.propertySnapshot
      ) (execStmt n env st s) := by
  obtain ⟨_, post⟩ := execStmt_preservesOutside n env st s
  exact post.mapState fun _ framed => ⟨framed.live, framed.sealedProps⟩

private theorem runUnits_preservesStores {n : Nat} {s t : State W} {units : List LinkedUnit}
    (run : runUnits n units s = .ok () t) :
    (∀ a, Writable s a → Writable t a) ∧
      t.heap.size = s.heap.size ∧ t.cells.size = s.cells.size := by
  induction units generalizing s with
  | nil =>
    cases run
    exact ⟨fun _ h => h, rfl, rfl⟩
  | cons unit units ih =>
    obtain ⟨id, stmt, env⟩ := unit
    obtain ⟨_, next, step, rest⟩ := bind_ok run
    obtain ⟨middle, ran, rfl⟩ := runUnit_ok step
    obtain ⟨_, frame⟩ := execStmt_preservesOutside n env stmt { s with region := id + 1 }
    rw [ran] at frame
    obtain ⟨writable, heap, cells⟩ := ih rest
    exact ⟨fun a ha => writable a (frame.writable a ha),
      heap.trans frame.regions.1, cells.trans frame.regions.2⟩

/-- Completing any linked prefix keeps each already writable binding writable. -/
theorem runUnits_preservesWritable {n : Nat} {s t : State W} {units : List LinkedUnit} {a : Addr}
    (run : runUnits n units s = .ok () t) (writable : Writable s a) : Writable t a :=
  (runUnits_preservesStores run).1 a writable

/-- A linked prefix can allocate inside existing rows. The region counts come from linking. -/
theorem runUnits_preservesRegionCounts {n : Nat} {s t : State W} {units : List LinkedUnit}
    (run : runUnits n units s = .ok () t) : t.heap.size = s.heap.size ∧ t.cells.size = s.cells.size :=
  (runUnits_preservesStores run).2

/-- Once checked at the linked state, a promised root key stays absent in
every stateful statement outcome, including across opaque callback requests. -/
theorem execStmt_preservesRootOwnAbsent (n : Nat) (env : Env) (st : Stmt) (s : State W)
    {key : PropertyKey} {promise : String} (active : s.region ≠ 0)
    (offered : (key, promise) ∈ W.absentRootKeys) (absent : s.RootOwnAbsent key) :
    Res.StateOutcome (fun t => t.RootOwnAbsent key) (execStmt n env st s) := by
  obtain ⟨_, post⟩ := execStmt_preservesOutside n env st s
  exact post.mapState fun t framed => framed.rootOwnAbsent active key promise offered absent

end CoreJS

end
