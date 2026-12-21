module

public import Operations.Machine.PrivateReset
public import Operations.Reached.Record
public import Operations.JointPlacementMachine
public import EsmSplit.CoreJS.Footprint.PropertyReadFootprint

public section

namespace EsmSplit.Approaches.Operations.RecordRotation

open CoreJS CoreJS.LinkedBehavior MachineProjection

/-- The destination and all source addresses are resolved in the state in
which the row runs. The index counts machine transitions. -/
inductive Value (ps : List HostPromise) (s : State World.probe) (a : Option Addr) (env : Env) :
    Expr → Val → Nat → Prop where
  | literal {e v} (hit : e.literalValue? = some v) : Value ps s a env e v 1
  | field {root key addr} (fresh : a = some addr) (f : ReachedRecord.Field s addr env root key) :
      Value ps s a env (.get (.var root) (.str (.text key))) f.value 5
  | host {entry : StableIntrinsic} (member : entry ∈ HostPromise.intrinsics ps) (direct : entry.DirectRead) :
      Value ps s a env entry.readExpr entry.property.value.val 7
  | scale {x : Name} {cell : Addr} {k n : Float} {mutable : Bool}
      (bound : env.vars.lookup x = some cell) (live : s.cellAt cell = some ⟨some (.num n), mutable⟩) :
      Value ps s a env (.binary .mul (.num k) (.var x)) (.num (k*n)) 5

def value? (ps : List HostPromise) (s : State World.probe) (a : Option Addr) (env : Env) :
    (e : Expr) → Option ((v : Val) × (m : Nat) × PLift (Value ps s a env e v m))
  | .get (.var root) (.str (.text key)) => do
    match fresh : a with
    | none => none
    | some addr => do
      let f ← ReachedRecord.field? s addr env root key
      return ⟨_,_,⟨.field fresh f⟩⟩
  | .get (.prim (.globalRef name) []) (.str key) => do
    let ⟨_, member, same, direct⟩ ← StableIntrinsic.selectDirect? (HostPromise.intrinsics ps)
      (.get (.prim (.globalRef name) []) (.str key))
    return ⟨_,_,⟨same.symm ▸ Value.host member direct⟩⟩
  | .binary .mul (.num _) (.var x) => do
    let ⟨cell,bound⟩ ← (env.vars.lookup x).attach
    match live : s.cellAt cell with
    | some ⟨some (.num _), _⟩ => return ⟨_,_,⟨.scale bound live⟩⟩
    | _ => none
  | e => do
    let ⟨_,hit⟩ ← e.literalValue?.attach
    return ⟨_,_,⟨.literal hit⟩⟩

/-- A host call may change other allocations, bindings, or the queue.
For a read of an own data property we need just the original receiver
binding and the object row. -/
theorem readKeptField {w : World} {s : State World.probe} {t : State w}
    {a : Addr} {env : Env} {root : Name} {key : String}
    (f : ReachedRecord.Field s a env root key)
    (binding : t.cellAt f.cell = s.cellAt f.cell) (receiver : t.objAt a = s.objAt a)
    (id : Nat) :
    Reads {t with region := id+1} env (.get (.var root) (.str (.text key))) 5 f.value := by
  obtain ⟨mutable, live⟩ := f.binding
  obtain ⟨o,wr,en,cfg,found,plain,prop⟩ := f.descriptor
  apply Reads.member (x := .obj a) (i := 1)
  · apply Reads.named
    have l : ({t with region := id+1} : State w).cellAt f.cell = _ :=
      binding.trans live
    simp only [readVar, f.linked, M.bind_apply, getState, l]
    rfl
  · intro n
    exact getProp_ownData _ (receiver.trans found) plain prop

/-- The actual return of the framed statement supplies both parts of
the kept-row premise. No target heap or property lookup is assumed. -/
theorem readAfterStatement {w : World} {d : Display} {s : State World.probe} {t : State w}
    {a : Addr} {env : Env} {root : Name} {key : String} {u : LinkedUnit} {flow : Flow}
    (f : ReachedRecord.Field s a env root key) (own : f.cell.region = a.region)
    (nz : a.region ≠ 0) (access : accessOk s [] (outsideRegion a.region))
    (safe : MachinePrivateReset.safe a.region u) (n : Nat)
    (ran : CoreJS.inRegion u.id (Machine.execStmt (n+2) u.env u.stmt) (linkState w d s) = .ok flow t)
    (id : Nat) :
    Reads {t with region := id+1} env (.get (.var root) (.str (.text key))) 5 f.value := by
  have kept := MachinePrivateReset.keptRow nz
    (accessOk_outsideRegion (s := linkState w d s) access) safe n ran
  exact readKeptField f (kept.cells f.cell own) (kept.objects a rfl) id

/-- If the dependent read survives the call, the same declaration can
run on either side. Replaying the write recovers the entire return state,
including host effects outside the destination's region. -/
theorem writeAcross {w : World} {s t : State w} {u : LinkedUnit} {flow : Flow}
    {dest : Addr} {env : Env} {name : Name} {id i n : Nat} {kind : DeclKind} {e : Expr} {v : Val}
    (nz : dest.region ≠ 0) (closed : CoreJS.Access [] (Outside dest.region) s)
    (safe : MachinePrivateReset.safe dest.region u)
    (bound : env.vars.lookup name = some dest)
    (access : MachineProjection.Access (s.cellAt dest) kind)
    (before : Reads {s with region := id+1} env e i v)
    (ran : CoreJS.inRegion u.id (Machine.execStmt (n+2) u.env u.stmt) s = .ok flow t)
    (after : Reads {t with region := id+1} env e i v) (enough : i+3 ≤ n+2) :
    let decl := CoreJS.inRegion id (Machine.execStmt (n+2) env (.decl kind name e) : M w Flow)
    ∃ mid, decl s = .ok .normal mid ∧
      CoreJS.inRegion u.id (Machine.execStmt (n+2) u.env u.stmt) mid = .ok flow (t.assign dest v) ∧
      decl t = .ok .normal (t.assign dest v) := by
  have kept := MachinePrivateReset.keptRow nz closed safe n ran
  have live : MachineProjection.Access (t.cellAt dest) kind := by
    rw [kept.cells dest rfl]
    exact access
  refine ⟨{s.assign dest v with region := 0}, ?_, ?_, ?_⟩
  · exact (before.declarationBudget bound access.live (n+2)).trans (ite_eq_right (Nat.not_lt.mpr enough))
  · have replay := MachinePrivateReset.replayWrite nz closed safe n v
    dsimp only at replay
    rw [ran, CoreJS.inRegion_result] at replay
    rw [CoreJS.inRegion_result]
    exact replay
  · rw [after.declarationBudget bound live.live, ite_eq_right (Nat.not_lt.mpr enough)]
    obtain ⟨_, _, rfl⟩ := inRegion_ok_state ran
    rfl

/-- A scaled variable only depends on the cell containing its numeric
operand. Its five transitions include the actual multiplication. -/
theorem readScale {w : World} {t : State w} {env : Env} {x : Name} {cell : Addr}
    {k n : Float} {mutable : Bool} (bound : env.vars.lookup x = some cell)
    (live : t.cellAt cell = some ⟨some (.num n), mutable⟩) (id : Nat) :
    Reads {t with region := id+1} env (.binary .mul (.num k) (.var x)) 5 (.num (k*n)) := by
  apply Reads.binary (Reads.literal (a := .num k) rfl) (Reads.named (v := .num n) ?_)
  · intro n; rfl
  · have l : ({t with region := id+1} : State w).cellAt cell = _ := live
    simp only [readVar, bound, M.bind_apply, getState, l]; rfl

theorem Value.machine {ps s a env e v m} (f : Value ps s a env e v m)
    (w : World) (hw : HostPromise.Worlds ps w) (d : Display) (id : Nat) :
    Reads {linkState w d s with region := id+1} env e m v := by
  cases f with
  | literal hit => exact Reads.literal hit
  | host member direct => exact Machine.Evaluates.intrinsic (HostPromise.intrinsics_worlds hw _ member) direct
  | @field root key addr _ f => exact readKeptField (t := linkState w d s) f rfl rfl id
  | scale bound live => exact readScale (t := linkState w d s) bound live id

open CoreJS.Machine in
theorem membership {w : World} {s : State w} {a : Addr} {env : Env} {x : Name}
    {key : String} {present : Bool} (base : readVar env x s = .ok (.obj a) s)
    (test : hasProp (.str key) (.obj a) s = .ok (.bool present) s) :
    Reads s env (.hasProp (.str (.text key)) (.var x)) 5 (.bool present) := by
  intro k n
  change Machine.run (n+1+1) (.expr env (.var x), .hasBase (.str key) :: k) s = _
  rw [Evaluates.named base]
  exact resumeValue test k n

theorem hasOwn {w : World} {s : State w} {a : Addr} {o : Obj} {key : String} {v : Val} {wr en cfg : Bool}
    (obj : s.objAt a = some o) (ordinary : o.proxy = none) (own : o.props.lookup (.str key) = some (.data v wr en cfg)) :
    hasProp (.str key) (.obj a) s = .ok (.bool true) s := by
  simp only [hasProp, M.bind_apply, show toKey (.str key) s = .ok (.str key) s from rfl, lookupProp]
  have enough := State.objectCount_pos_of_objAt obj
  cases count : s.objectCount with
  | zero => simp [count] at enough
  | succ n => simp [findProp, proxyLookup, findOnPrototype, proxyLookupStep, hostConstructorLookup,
      hostConstructorLookupStep, count, ordinary, propertyAt, obj, own, pure]

/-- The read is justified on the linked snapshot and after every actual
return of the peer, with the same value and transition count. -/
structure DependentRead (ps : List HostPromise) (s : State World.probe) (u : LinkedUnit) (env : Env) (e : Expr) where
  value : Val
  cost : Nat
  before : ∀ w, HostPromise.Worlds ps w → ∀ d id, Reads {linkState w d s with region := id+1} env e cost value
  after : ∀ w, HostPromise.Worlds ps w → ∀ d n flow t,
    CoreJS.inRegion u.id (Machine.execStmt (n+2) u.env u.stmt) (linkState w d s) = .ok flow t →
    ∀ id, Reads {t with region := id+1} env e cost value

/-- The receiver and its binding belong to the private region. For a
miss we separately need the prototype promise through the peer's return. -/
private def missing? (ps : List HostPromise) (s : State World.probe) (a : Addr)
    (u : LinkedUnit) (env : Env) (root : Name) (key : String) :
    Option (DependentRead ps s u env (.get (.var root) (.str (.text key))) ×
      DependentRead ps s u env (.hasProp (.str (.text key)) (.var root))) := do
  let ⟨cell,bound⟩ ← (env.vars.lookup root).attach
  let ⟨o,found⟩ ← (s.objAt a).attach
  let ⟨p,parent⟩ ← (s.objAt objectProto).attach
  let .isTrue promised := (inferInstance : Decidable (.objectPrototypeOwnAbsent key ∈ ps)) | none
  let .isTrue privateRow := (inferInstance : Decidable (cell.region = a.region ∧ a.region ≠ 0 ∧
    accessOk s [] (outsideRegion a.region) ∧ MachinePrivateReset.safe a.region u)) | none
  let .isTrue receiver := (inferInstance : Decidable (o.proto = some objectProto ∧
    o.integerView = none ∧ o.proxy = none ∧ o.props.lookup (.str key) = none)) | none
  let .isTrue absent := (inferInstance : Decidable (p.proto = none ∧ p.integerView = none ∧
    p.proxy = none ∧ p.props.lookup (.str key) = none)) | none
  let ⟨b,live⟩ ← (s.cellAt cell).attach
  let .isTrue value := (inferInstance : Decidable (b.value = some (.obj a))) | none
  have atState {w : World} (t : State w) (binding : t.cellAt cell = s.cellAt cell)
      (obj : t.objAt a = s.objAt a) (rootAbsent : t.RootOwnAbsent (.str key)) (id : Nat) :
      Reads {t with region := id+1} env (.get (.var root) (.str (.text key))) 5 .undef ∧
      Reads {t with region := id+1} env (.hasProp (.str (.text key)) (.var root)) 5 (.bool false) := by
    let start := {t with region := id+1}
    have read : readVar env root start = .ok (.obj a) start := by
      have hit : start.cellAt cell = some ⟨some (.obj a), b.mutable⟩ := by
        rw [show start.cellAt cell = some b from binding.trans live, ← value]
      simp only [readVar, bound, M.bind_apply, getState, hit]
      rfl
    have miss : AbsentProperty start a objectProto key := ⟨⟨o,obj.trans found,receiver⟩, rootAbsent⟩
    exact ⟨Reads.member (Reads.named read) (fun n => (miss.observe (by decide) (Machine.call n)).1),
      membership read (miss.observe (by decide) (Machine.call 0)).2⟩
  have before (w : World) (d : Display) :=
    atState (linkState w d s) rfl rfl ⟨p,parent,absent⟩
  have after (w : World) (hw : HostPromise.Worlds ps w) (d : Display) (n : Nat)
      (flow : Flow) (t : State w)
      (ran : CoreJS.inRegion u.id (Machine.execStmt (n+2) u.env u.stmt) (linkState w d s) = .ok flow t) :=
    let closed := accessOk_outsideRegion (s := linkState w d s) privateRow.2.2.1
    let kept := MachinePrivateReset.keptRow privateRow.2.1 closed privateRow.2.2.2 n ran
    atState t (kept.cells cell privateRow.1) (kept.objects a rfl)
      (MachinePrivateReset.keptAbsent privateRow.2.1 closed privateRow.2.2.2 n ran
        (key := .str key) (promise := (HostPromise.objectPrototypeOwnAbsent key).id)
        (hw _ promised) ⟨p,parent,absent⟩)
  return (⟨.undef, 5, fun w _ d i => (before w d i).1,
           fun w hw d n f t ran i => (after w hw d n f t ran i).1⟩,
    ⟨.bool false, 5, fun w _ d i => (before w d i).2,
      fun w hw d n f t ran i => (after w hw d n f t ran i).2⟩)

/-- HasProperty tests the descriptor, even for an own undefined value. -/
private def membership? (ps : List HostPromise) (s : State World.probe) (a : Addr)
    (u : LinkedUnit) (env : Env) (root : Name) (key : String) :
    Option (DependentRead ps s u env (.hasProp (.str (.text key)) (.var root))) := do
  let some f := ReachedRecord.field? s a env root key | return (← missing? ps s a u env root key).2
  let .isTrue ok := (inferInstance : Decidable (f.cell.region = a.region ∧ a.region ≠ 0 ∧
    accessOk s [] (outsideRegion a.region) ∧ MachinePrivateReset.safe a.region u)) | none
  have atState {w : World} (t : State w) (binding : t.cellAt f.cell = s.cellAt f.cell)
      (obj : t.objAt a = s.objAt a) (id : Nat) :
      Reads {t with region := id+1} env (.hasProp (.str (.text key)) (.var root)) 5 (.bool true) := by
    obtain ⟨mutable,live⟩ := f.binding
    obtain ⟨o,wr,en,cfg,found,ordinary,own⟩ := f.descriptor
    apply membership (a := a)
    · have hit : ({t with region := id+1} : State w).cellAt f.cell = _ := binding.trans live
      simp only [readVar, f.linked, M.bind_apply, getState, hit]
      rfl
    · exact hasOwn (obj.trans found) ordinary own
  return ⟨.bool true, 5, fun w _ d => atState (linkState w d s) rfl rfl, by
    intro w _ d n flow t ran
    have kept := MachinePrivateReset.keptRow ok.2.1
      (accessOk_outsideRegion (s := linkState w d s) ok.2.2.1) ok.2.2.2 n ran
    exact atState t (kept.cells f.cell ok.1) (kept.objects a rfl)⟩

/-- Read only already initialized immutable strings. Each named operand
retains its own binding across the intervening statement. -/
def text? (ps : List HostPromise) (s : State World.probe) (u : LinkedUnit) (env : Env) :
    (e : Expr) → Option (DependentRead ps s u env e)
  | .str (.text x) => some ⟨.str (.text x),1,fun _ _ _ _ => Reads.literal rfl,
      fun _ _ _ _ _ _ _ _ => Reads.literal rfl⟩
  | .var x => do
    let ⟨a,bound⟩ ← (env.vars.lookup x).attach
    let .isTrue ok := (inferInstance : Decidable (a.region ≠ 0 ∧ accessOk s [] (outsideRegion a.region)
      ∧ MachinePrivateReset.safe a.region u)) | none
    match live : s.cellAt a with
    | some ⟨some (.str (.text value)),false⟩ =>
      have read {w : World} (t : State w) (hit : t.cellAt a = s.cellAt a) (id : Nat) :
          Reads {t with region := id+1} env (.var x) 1 (.str (.text value)) := by
        apply Reads.named
        have cell : ({t with region := id+1} : State w).cellAt a = _ := hit.trans live
        simp only [readVar, bound, M.bind_apply, getState, cell]
        rfl
      return ⟨.str (.text value),1,fun w _ d => read (linkState w d s) rfl,by
        intro w _ d n f t ran
        have kept := MachinePrivateReset.keptRow ok.1
          (accessOk_outsideRegion (s := linkState w d s) ok.2.1) ok.2.2 n ran
        exact read t (kept.cells a rfl)⟩
    | _ => none
  | .unary .toString arg => do
    let h ← text? ps s u env arg
    match eq : h.value with
    | .str text =>
      return ⟨.str text,h.cost+2,fun w hw d id => Reads.toString (eq ▸ h.before w hw d id),
        fun w hw d n f t ran id => Reads.toString (eq ▸ h.after w hw d n f t ran id)⟩
    | _ => none
  | .binary .add left right => do
    let l ← text? ps s u env left
    let r ← text? ps s u env right
    match hl : l.value, hr : r.value with
    | .str (.text x), .str (.text y) =>
      return ⟨.str (.text (x ++ y)),l.cost+r.cost+3,
        fun w hw d id => Reads.binary (l.before w hw d id) (r.before w hw d id) (by
          intro n; rw [hl,hr]; rfl),
        fun w hw d n f t ran id => Reads.binary (l.after w hw d n f t ran id)
          (r.after w hw d n f t ran id) (by intro k; rw [hl,hr]; rfl)⟩
    | _, _ => none
  | _ => none

private def methodRead? (ps : List HostPromise) (s : State World.probe) (u : LinkedUnit) (env : Env) :
    (e : Expr) → Option (DependentRead ps s u env e)
  | .get (.prim (.globalRef name) []) (.str key) => do
    let ⟨entry, member, same, direct⟩ ← StableIntrinsic.selectDirect? (HostPromise.intrinsics ps)
      (.get (.prim (.globalRef name) []) (.str key))
    return ⟨entry.property.value.val,7,by
      intro w hw d id
      rw [same]
      exact Machine.Evaluates.intrinsic (HostPromise.intrinsics_worlds hw _ member) direct,by
      intro w hw d n f t ran id
      rw [same]
      exact Machine.Evaluates.intrinsic (HostPromise.intrinsics_worlds hw _ member) direct⟩
  | _ => none

private def receiver? (s : State World.probe) (a : Option Addr) (env : Env) (root : Name) :
    Option Addr := do
  if let some addr := a then return addr
  let cell ← env.vars.lookup root
  let some ⟨some (.obj addr), _⟩ := s.cellAt cell | none
  return addr

def dependentRead? (ps : List HostPromise) (s : State World.probe) (a : Option Addr) (u : LinkedUnit) (env : Env) :
    (e : Expr) → Option (DependentRead ps s u env e)
  | .hasProp (.str (.text key)) (.var root) => do
    membership? ps s (← receiver? s a env root) u env root key
  | .cond (.hasProp (.str (.text key)) (.var root)) yes no => do
    let test ← membership? ps s (← receiver? s a env root) u env root key
    let ⟨.bool chosen,eq⟩ := (⟨test.value,rfl⟩ : {v // test.value = v}) | none
    let ⟨v,hit⟩ ← (if chosen then yes else no).literalValue?.attach
    return ⟨v,test.cost+1+2,
      fun w hw d id => Reads.conditional (test.before w hw d id) (by rw [eq]; rfl) (Reads.literal hit),
      fun w hw d n f t ran id => Reads.conditional (test.after w hw d n f t ran id)
        (by rw [eq]; rfl) (Reads.literal hit)⟩
  | .get (.var root) (.str (.text key)) => do
    let addr ← receiver? s a env root
    let some f := ReachedRecord.field? s addr env root key |
      return (← missing? ps s addr u env root key).1
    guard f.value.primitive?.isSome
    let .isTrue same := (inferInstance : Decidable (f.cell.region = addr.region ∧ addr.region ≠ 0)) | none
    if ok : accessOk s [] (outsideRegion addr.region) ∧ MachinePrivateReset.safe addr.region u then
      return ⟨f.value, 5, fun w _ d => readKeptField (t := linkState w d s) f rfl rfl,
        fun _ _ _ n _ _ ran => readAfterStatement f same.1 same.2 ok.1 ok.2 n ran⟩
    else
      let .isTrue hidden := (inferInstance : Decidable (u.id + 1 ≠ addr.region ∧
        accessOk s [] (MachinePrivateReset.reachable u) ∧
        (u.env.capture u.stmt.free).nodes.all (MachinePrivateReset.reachable u) ∧
        MachineScope.supported u.stmt)) | none
      return ⟨f.value, 5, fun w _ d => readKeptField (t := linkState w d s) f rfl rfl,by
        intro w _ d n flow t ran
        have kept := MachinePrivateReset.keptPrivate (s := linkState w d s) same.2 hidden.1 hidden.2.1
          hidden.2.2.1 hidden.2.2.2 n ran
        exact readKeptField f (kept.cells f.cell same.1) (kept.objects addr rfl)⟩
  | .binary .mul (.num k) (.var x) => do
    let ⟨cell,bound⟩ ← (env.vars.lookup x).attach
    if ok : cell.region ≠ 0 ∧ accessOk s [] (outsideRegion cell.region) ∧
        MachinePrivateReset.safe cell.region u then
      match live : s.cellAt cell with
      | some ⟨some (.num m), mutable⟩ =>
        return ⟨.num (k*m), 5, fun w _ d => readScale (t := linkState w d s) bound live, by
          intro w _ d n flow t ran
          have kept := MachinePrivateReset.keptRow ok.1
            (accessOk_outsideRegion (s := linkState w d s) ok.2.1) ok.2.2 n ran
          exact readScale bound ((kept.cells cell rfl).trans live)⟩
      | _ => none
    else none
  | _ => none

/-- The actual destination is checked separately from the read. This
certificate describes the swap on returns, not the observation on stops. -/
structure DependentWrite (ps : List HostPromise) (s : State World.probe) (u read : LinkedUnit) where
  dest : Addr
  value : Val
  nz : dest.region ≠ 0
  closed : accessOk s [] (outsideRegion dest.region)
  safe : MachinePrivateReset.safe dest.region u
  ticks : Nat
  step : ∀ w, HostPromise.Worlds ps w → ∀ d n, ticks ≤ n+2 →
    CoreJS.inRegion read.id (Machine.execStmt (n+2) read.env read.stmt) (linkState w d s) =
      .ok .normal {(linkState w d s).assign dest value with region := 0}
  transfer : ∀ w, HostPromise.Worlds ps w → ∀ d n flow t, ticks ≤ n+2 →
    CoreJS.inRegion u.id (Machine.execStmt (n+2) u.env u.stmt) (linkState w d s) = .ok flow t →
    ∃ mid, CoreJS.inRegion read.id (Machine.execStmt (n+2) read.env read.stmt) (linkState w d s) =
        .ok .normal mid ∧
      CoreJS.inRegion u.id (Machine.execStmt (n+2) u.env u.stmt) mid = .ok flow (t.assign dest value) ∧
      CoreJS.inRegion read.id (Machine.execStmt (n+2) read.env read.stmt) t =
        .ok .normal (t.assign dest value)

private def writeUsing? (ps : List HostPromise) (s : State World.probe) (a : Option Addr) (u : LinkedUnit)
    (method : Bool) :
    (read : LinkedUnit) → Option (DependentWrite ps s u read)
  | (id, .decl kind name e, env) => do
    let ⟨dest,bound,live⟩ ← destination? s env name kind
    if ok : dest.region ≠ 0 ∧ accessOk s [] (outsideRegion dest.region) ∧
        MachinePrivateReset.safe dest.region u then
      let rhs ← match kind with
        | .const => text? ps s u env e
        | .var => if method then methodRead? ps s u env e else dependentRead? ps s a u env e
        | _ => none
      return ⟨dest,rhs.value,ok.1,ok.2.1,ok.2.2,rhs.cost+3,by
        intro w hw d n enough
        exact ((rhs.before w hw d id).declarationBudget bound live.live (n+2)).trans
          (ite_eq_right (Nat.not_lt.mpr enough)),
        fun w hw d n flow t enough ran =>
          writeAcross ok.1 (accessOk_outsideRegion (s := linkState w d s) ok.2.1)
            ok.2.2 bound live (rhs.before w hw d id) ran (rhs.after w hw d n flow t ran id) enough⟩
    else none
  | _ => none

def dependentWrite? (ps : List HostPromise) (s : State World.probe) (a : Option Addr) (u read : LinkedUnit) :
    Option (DependentWrite ps s u read) := writeUsing? ps s a u false read

def methodWrite? (ps : List HostPromise) (s : State World.probe) (u read : LinkedUnit) :
    Option (DependentWrite ps s u read) := writeUsing? ps s none u true read

/-- Resolve the actual receiver in this row's input store. The same
declaration theorem accounts for exhaustion before the read completes. -/
def readBudget? (ps : List HostPromise) {worlds : World → Prop}
    (admit : ∀ w, worlds w → HostPromise.Worlds ps w) (s : State World.probe) :
    (u : LinkedUnit) → Option (MachineDeclaration.BudgetFor worlds s u)
  | (id, .decl kind x e, env) => do
    let ⟨dest, bound, live⟩ ← destination? s env x kind
    let receiver : Option Addr := do
      let .get (.var root) _ := e | none
      let cell ← env.vars.lookup root
      let some ⟨some (.obj a),_⟩ := s.cellAt cell | none
      return a
    let ⟨v, cost, ⟨value⟩⟩ ← value? ps s receiver env e
    return ⟨cost+3, {s.assign dest v with region := 0}, fun fuel w hw d =>
      (value.machine w (admit w hw) d id).declarationBudget bound live.live fuel⟩
  | _ => none

end EsmSplit.Approaches.Operations.RecordRotation

end
