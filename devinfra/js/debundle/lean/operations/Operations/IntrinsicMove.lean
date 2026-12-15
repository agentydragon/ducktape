module

public import Operations.OrderedMachine
public import Operations.GraphTrace
public import Operations.MachineCheckpoint
public import Operations.MachineExchange
public import Operations.MachineSites
public import EsmSplit.CoreJS.ClassParents
public import EsmSplit.CoreJS.OpenCall
public import EsmSplit.CoreJS.Runtime.ECMAScript.Array.Prototype

@[expose] public section

namespace EsmSplit.Approaches.Operations.IntrinsicMove

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink

variable {w : World}

/-- Two consecutive declarations immediately after the direct callback.
The ids, scopes and names come from the captured linked schedule. -/
structure Lookups where
  globalId : Nat
  globalEnv : Env
  globalName : Name
  kind : IntegerViewKind
  methodId : Nat
  methodEnv : Env
  methodName : Name
  receiver : Name

def Lookups.global (l : Lookups) : LinkedUnit :=
  (l.globalId, .decl .const l.globalName (.get (.prim .globalObject []) (.str l.kind.name)), l.globalEnv)

def Lookups.method (l : Lookups) : LinkedUnit :=
  (l.methodId, .decl .const l.methodName (.get (.var l.receiver) (.str "next")), l.methodEnv)

/-- Both fields are live data properties *after* the callback. An inherited or
accessor replacement needs another lookup proof. -/
def Own (s : State w) (addr : Addr) (key : String) (v : Val) (enumerable : Bool) : Prop :=
  ∃ o, s.objAt addr = some o ∧ o.proxy = none ∧
    o.props.lookup (.str key) = some (.data v true enumerable true)

def checkOwn (s : State w) (addr : Addr) (key : String) (v : Val) (e : Bool) :
    Option (PLift (Own s addr key v e)) := do
  match found : s.objAt addr with
  | none => none
  | some o =>
    if h : o.proxy = none ∧ o.props.lookup (.str key) = some (.data v true e true) then
      some ⟨⟨o, found, h⟩⟩
    else none

/-- Enter a declaration's region and initialize its actual lexical cell. -/
def write (cell : Addr) (value : Val) : M w Unit := do
  setCell cell value
  modifyState fun s => { s with region := 0 }

open CoreJS.Machine in
theorem globalStep {s : State w} (l : Lookups) {cell : Addr} {v : Val} (n : Nat)
    (dest : l.globalEnv.vars.lookup l.globalName = some cell)
    (field : Own s globalObject l.kind.name v false) :
    Machine.runUnits true (n + 15) [l.global] s = write cell v s := by
  obtain ⟨o, obj, plain, data⟩ := field
  let t := {s with region := l.globalId + 1}
  have get := getProp_ownData (s := t) (Machine.call true (n+7)) obj plain data
  have expr : Machine.execStmt true (n+15) l.globalEnv l.global.2.1 t =
      (initVar l.globalEnv l.globalName v >>= fun _ => pure .normal) t := by
    let k := [Frame.declStmt l.globalEnv .const l.globalName]
    change ((Next.over k <$> guarded (do give (.val (← getProp (Machine.call true (n+7))
      (.obj globalObject) (.str l.kind.name))))) >>= Machine.run true (n+7) >>= Ret.flow?) t = _
    simp only [M.bind_apply, MachineSites.read_ok get]
    exact congrFun (MachineSites.finish l.globalEnv l.globalName v (n+4)) t
  simp only [Machine.runUnits, CoreJS.inRegion, modifyState, M.bind_apply]
  erw [expr]
  simp only [initVar, dest, M.bind_apply]
  rfl

open CoreJS.Machine in
theorem methodStep {s : State w} (l : Lookups) {cell receiver : Addr} {v : Val} (n : Nat)
    (dest : l.methodEnv.vars.lookup l.methodName = some cell)
    (bound : linkedValue s l.methodEnv l.receiver = some (.obj receiver))
    (field : Own s receiver "next" v true) :
    Machine.runUnits true (n + 15) [l.method] s = write cell v s := by
  obtain ⟨o, obj, plain, data⟩ := field
  let t := {s with region := l.methodId + 1}
  have read := read_linked (s := t) (env := l.methodEnv) (x := l.receiver) (v := .obj receiver) bound
  have get := getProp_ownData (s := t) (Machine.call true (n+9)) obj plain data
  have expr : Machine.execStmt true (n+15) l.methodEnv l.method.2.1 t =
      (initVar l.methodEnv l.methodName v >>= fun _ => pure .normal) t := by
    let k := [Frame.declStmt l.methodEnv .const l.methodName]
    change ((Next.over (.getBase l.methodEnv (.str "next") :: k) <$>
      guarded (do give (.val (← readVar l.methodEnv l.receiver)))) >>= Machine.run true (n+12) >>= Ret.flow?) t = _
    simp only [M.bind_apply, MachineSites.read_ok read]
    change ((Next.over k <$> guarded (do give (.val (← getProp (Machine.call true (n+9))
      (.obj receiver) (.str "next"))))) >>= Machine.run true (n+9) >>= Ret.flow?) t = _
    simp only [M.bind_apply, MachineSites.read_ok get]
    exact congrFun (MachineSites.finish l.methodEnv l.methodName v (n+6)) t
  simp only [Machine.runUnits, CoreJS.inRegion, modifyState, M.bind_apply]
  erw [expr]
  simp only [initVar, dest, M.bind_apply]
  rfl

def put (s : State w) (cell : Addr) (v : Val) : State w :=
  { s.assign cell v with region := 0 }

/-- The cells named by the two declarations, and the receiver selected by
the actual environment. The first write cannot be ignored when looking up
the receiver for the second declaration. -/
structure Fresh (l : Lookups) (s : State w) (constructor method : Val)
    (ctorCell methodCell receiver : Addr) : Prop where
  first : l.globalEnv.vars.lookup l.globalName = some ctorCell
  second : l.methodEnv.vars.lookup l.methodName = some methodCell
  globalField : Own s globalObject l.kind.name constructor false
  bound : linkedValue (put s ctorCell constructor) l.methodEnv l.receiver = some (.obj receiver)
  methodField : Own s receiver "next" method true

theorem Fresh.steps {l : Lookups} {s : State w} {constructor method : Val} {a b receiver : Addr}
    (live : Fresh l s constructor method a b receiver) (n : Nat) (tail : List LinkedUnit) :
    Machine.runUnits true (n + 15) (l.global :: l.method :: tail) s =
      Machine.runUnits true (n + 15) tail (put (put s a constructor) b method) := by
  rw [show l.global :: l.method :: tail = [l.global] ++ ([l.method] ++ tail) from rfl, MachineExchange.append,
    M.bind_apply, globalStep l n live.first live.globalField]
  change Machine.runUnits true (n + 15) ([l.method] ++ tail) (put s a constructor) = _
  rw [MachineExchange.append, M.bind_apply, methodStep l n live.second live.bound live.methodField]
  rfl

variable {p q : Program} {d : Display} {n : Nat}

open OrderedMachine

variable {c : MachineSites.Cut w n .lexical} {l : Lookups} {tail : List LinkedUnit}

/-- Normal reentry assigns the actual result, then evaluates both live
reads, then resumes the remaining units with every pending job intact. -/
theorem returned {mid : State w} {value ctor method : Val} {a b receiver : Addr}
    (cut : MachineSites.Reached p d c) (rest : c.rest = l.global :: l.method :: tail)
    (answer : c.production = .ok value mid)
    (live : Fresh l (c.after value mid) ctor method a b receiver) :
    beforeJobs w d (n+15) p =
      Machine.runUnits true (n+15) tail (put (put (c.after value mid) a ctor) b method) := by
  rw [(cut.returned answer).2.2.2, rest, live.steps]

open CoreJS.Machine in
theorem hoistGlobal {s t : State w} {kind : IntegerViewKind} {env : Env}
    {saved : Name} {new : Addr} (n : Nat)
    (before : Own s globalObject kind.name (.obj (integerViewConstructor kind)) false)
    (after : Own t globalObject kind.name (.obj new) false)
    (captured : linkedValue s env saved = some (.obj (integerViewConstructor kind)))
    (kept : linkedValue t env saved = some (.obj (integerViewConstructor kind)))
    (changed : integerViewConstructor kind ≠ new) :
    let test := Expr.binary .strictEq (.var saved) (.get (.prim .globalObject []) (.str kind.name))
    Machine.run true (n+15) (.expr env test, []) s = .ok (.val (.bool true)) s ∧
    Machine.run true (n+15) (.expr env test, []) t = .ok (.val (.bool false)) t := by
  have compare {state : State w} {addr : Addr}
      (field : Own state globalObject kind.name (.obj addr) false)
      (cell : linkedValue state env saved = some (.obj (integerViewConstructor kind))) :
      Machine.run true (n+15) (.expr env (.binary .strictEq (.var saved)
        (.get (.prim .globalObject []) (.str kind.name))), []) state =
          .ok (.val (.bool (integerViewConstructor kind == addr))) state := by
    obtain ⟨obj, record, plain, prop⟩ := field
    let rhs := Expr.get (.prim .globalObject []) (.str kind.name)
    change ((Next.over [.binaryLeft env .strictEq rhs] <$> guarded (do give (.val (← readVar env saved)))) >>=
      Machine.run true (n+13)) state = _
    simp only [M.bind_apply, MachineSites.read_ok (read_linked cell)]
    let k := [Frame.binaryRight .strictEq (.obj (integerViewConstructor kind))]
    change ((Next.over k <$> guarded (do give (.val (← getProp (Machine.call true (n+5))
      (.obj globalObject) (.str kind.name))))) >>= Machine.run true (n+5)) state = _
    simp only [M.bind_apply, MachineSites.read_ok (getProp_ownData (Machine.call true (n+5)) record plain prop)]
    rfl
  exact ⟨by simpa using compare before captured,
    by simpa only [beq_eq_false_iff_ne.mpr changed] using compare after kept⟩

/-- A pair of reached calls with identical operands, heap, queue, result
cell and behavior for *every* resumption, even if scopes differ. -/
structure Transfer (p q : Program) (d : Display) (c : MachineSites.Cut w n .lexical) : Prop where
  source : MachineSites.Reached p d c
  target : ∃ rest, MachineSites.Reached q d ({c with rest} : MachineSites.Cut w n .lexical) ∧
    ∀ r, c.resume r = ({c with rest} : MachineSites.Cut w n .lexical).resume r

theorem Transfer.same (h : Transfer p q d c) :
    beforeJobs w d (n+15) p = beforeJobs w d (n+15) q := by
  obtain ⟨rest, hit, same⟩ := h.target
  rw [h.source.before, hit.before]
  exact same _

theorem Transfer.production (h : Transfer p q d c) :
    Machine.runProgram true w d (n+15) p = Machine.runProgram true w d (n+15) q :=
  MachineCheckpoint.transfer h.same

/-- No read of the world is required to compare the linked initial states. -/
theorem starts (proof : OrderedLinks p q) (left : CheckedLink p w d) (right : CheckedLink q w d) :
    left.ready = right.ready ∧ left.ready.region = 0 := by
  obtain ⟨pair, ready, root, _⟩ := proof
  rw [unique left (pair.before.forWorld w d), unique right (pair.after.forWorld w d)]
  exact ⟨congrArg (linkState w d) ready, root⟩

open CoreJS.Machine in
/-- An implicit global object read has no user code before Get. Once
the receiver is known the same property operation runs in either scope,
even when it invokes an accessor. -/
theorem globalSame {env env' : Env} {x : Name} (key : JSString) (n : Nat)
    (same : env.vars.lookup x = env'.vars.lookup x) :
    (Machine.execStmt true (n+15) env
      (.decl .const x (.get (.prim .globalObject []) (.str key))) : M w Flow) =
    Machine.execStmt true (n+15) env' (.decl .const x (.get (.prim .globalObject []) (.str key))) := by
  let m : M w Val := getProp (Machine.call true (n+7)) (.obj globalObject) (.str key)
  exact (MachineSites.applyCall env x m (n+4)).trans
    (by simp only [initVar_agree same]; exact (MachineSites.applyCall env' x m (n+4)).symm)

def ordinary (w : World) (n : Nat) (us vs : List LinkedUnit) :
    Except String (PLift ((Machine.runUnits true (n+15) us : M w Unit) =
      Machine.runUnits true (n+15) vs)) := do
  let some ⟨same⟩ := sameUnits? us vs | throw "changed units"
  if ok : compatible us vs = true then return ⟨run_same same ok (n+7)⟩
  throw "unsupported scope change"

/-- The first statement of either segment may save or reload a global. -/
def segment (w : World) (n : Nat) : (us vs : List LinkedUnit) →
    Except String (PLift ((Machine.runUnits true (n+15) us : M w Unit) =
      Machine.runUnits true (n+15) vs))
  | (i, .decl .const x (.get (.prim .globalObject []) (.str key)), env) :: us,
    (j, .decl .const y (.get (.prim .globalObject []) (.str name)), other) :: vs => do
    if h : i = j ∧ x = y ∧ key = name ∧ env.vars.lookup x = other.vars.lookup y then
      let ⟨tail⟩ ← ordinary w n us vs
      return ⟨by
        obtain ⟨rfl, rfl, rfl, same⟩ := h
        rw [Machine.runUnits, Machine.runUnits, globalSame key n same, tail]⟩
    throw "changed intrinsic read"
  | us, vs => ordinary w n us vs

theorem installed {ps entry input} {state next : GraphState} {ops : List Operation}
    {existing : List String} {actual : Except String Program}
    (initialized : GraphState.init ps entry input = .ok state)
    (accepted : applyAll (·.apply · existing) state ops = .ok next)
    (ordered : (next.layout.proof matches .ordered _) = true)
    (decoded : actual = .ok next.checked.program) :
    ∃ output, reinstall actual next.templates = .ok output ∧
      PreservesPublicExports state.before.modules state.installed output ∧
      OrderedLinks state.installed output := by
  refine ⟨next.layout.installed, ?_, ?_, ?_⟩
  · rw [decoded]
    exact GraphState.applyAll_installation initialized accepted
  · have ctx := GraphState.applyAll_context accepted
    rw [← ctx.1, ← ctx.2.1]
    intro world display
    exact next.preservesPublicExports
  · exact GraphState.applyAll_orderedLinks accepted ordered

/-- Observable result at a named live binding, including the address of
the export and all effects of normal or exceptional completion. -/
def Observed {p : Program} {d : Display} (link : CheckedLink p w d)
    (n : Nat) (entry name : String) (cell : Addr) (value : Val)
    (error : Option Val) (final : State w) : Prop :=
  (∀ e, error = some e → e.engineError = false) ∧
  Machine.runProgram true w d (n+15) p = MachineCheckpoint.ending error final final ∧
    ∃ cells, EntryExports.resolve entry link.linked = .ok cells ∧ (name, cell) ∈ cells ∧
      (final.cellAt cell).bind (·.value) = some value

/-- At the shared call boundary, any completed observation transports in
both directions. No assumption on the reply's writes is needed here. -/
theorem Transfer.observed {originals}
    (transfer : Transfer p q d c)
    (exports : PreservesPublicExports originals p q)
    (source : CheckedLink p w d) (target : CheckedLink q w d)
    {entry : CoreJS.Module} (present : entry ∈ originals)
    {cells : EntryExports.Bindings} (resolved : EntryExports.resolve entry.name source.linked = .ok cells)
    (name : Name) (cell : Addr) (value : Val) (error : Option Val) (final : State w) :
    Observed source n entry.name name cell value error final ↔
      Observed target n entry.name name cell value error final := by
  obtain ⟨published, output, perm⟩ := exports source target entry present cells resolved
  unfold Observed
  rw [transfer.production, resolved, output]
  simp [perm.mem_iff]

/-- Transport a reached call to the corresponding unit of an ordered move.
Only the source prefix runs. The target reuses the operand reads via the
scope agreement checked on the actual two linked declarations. -/
theorem transport (left : CheckedLink p w d) (right : CheckedLink q w d)
    (ordered : OrderedLinks p q)
    (a : MachineSites.Found n (active left) left.ready .lexical)
    {pre rest : List LinkedUnit} {u : LinkedUnit}
    (shape : active right = pre ++ u :: rest)
    (same : SameUnits [(a.id, MachineSites.declaration a.dest a.cut.operation a.arg .lexical, a.env)] [u])
    (before : (Machine.runUnits true (n+15) a.pre : M w Unit) = Machine.runUnits true (n+15) pre)
    (after : (Machine.runUnits true (n+15) a.cut.rest : M w Unit) = Machine.runUnits true (n+15) rest) :
    Transfer p q d a.cut := by
  obtain ⟨ready, root⟩ := starts ordered left right
  obtain ⟨id, stmt, env⟩ := u
  cases same with
  | cons head _ =>
    obtain ⟨ids, stmts, agree⟩ := head
    simp only [LinkedUnit.id, LinkedUnit.stmt, LinkedUnit.env] at ids stmts agree
    subst id
    subst stmt
    have scope (x : Name) (h : x = a.dest ∨ x = a.cut.operation ∨ x = a.arg) :
        a.env.vars.lookup x = env.vars.lookup x := by
      apply agree.vars
      rcases h with rfl | rfl | rfl <;>
        simp [MachineSites.declaration, MachineSites.Kind.callee, Stmt.free, Expr.free, freeExprs]
    let target : MachineSites.Found n (active right) right.ready .lexical :=
      ⟨{a.cut with rest}, pre, a.id, env, a.dest, a.arg, a.before, a.resolved, shape,
        by rw [← ready, ← before]; exact a.ran,
        by rw [← scope _ (.inl rfl)]; exact a.address,
        by simp only [MachineSites.Kind.resolve, ← readVar_agree (scope _ (.inr (.inl rfl)))]
           exact a.resolve,
        by rw [← readVar_agree (scope _ (.inr (.inr rfl)))]; exact a.read⟩
    refine ⟨.active left root a, rest, .active right (ready ▸ root) target, ?_⟩
    intro r
    cases r <;> try rfl
    exact congrFun after _

def locate (ordered : OrderedLinks p q) (left : CheckedLink p w d) (right : CheckedLink q w d)
    (n count : Nat) : Except String { site : MachineSites.Cut w n .lexical // Transfer p q d site } := do
  let a ← MachineSites.locate n count (active left) left.ready .lexical
  let vs := active right
  let ⟨pre⟩ ← segment w n a.pre (vs.take count)
  match moved : vs.drop count with
  | u :: rest =>
    let some ⟨same⟩ := sameUnits?
        [(a.id, MachineSites.declaration a.dest a.cut.operation a.arg .lexical, a.env)] [u]
      | throw "changed call"
    let ⟨tail⟩ ← segment w n a.cut.rest rest
    return ⟨a.cut, transport left right ordered a
      ((List.take_append_drop count vs).symm.trans (congrArg (vs.take count ++ ·) moved)) same pre tail⟩
  | [] => throw "missing target call"

end EsmSplit.Approaches.Operations.IntrinsicMove

end
