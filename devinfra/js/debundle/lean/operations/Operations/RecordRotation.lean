module

public import Operations.MachinePrivateReset
public import Operations.ReachedRecord
public import Operations.JointPlacementMachine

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
    {dest : Addr} {env : Env} {name : Name} {id i n : Nat} {e : Expr} {v : Val}
    (nz : dest.region ≠ 0) (closed : CoreJS.Access [] (Outside dest.region) s)
    (safe : MachinePrivateReset.safe dest.region u)
    (bound : env.vars.lookup name = some dest)
    (access : MachineProjection.Access (s.cellAt dest) .var)
    (before : Reads {s with region := id+1} env e i v)
    (ran : CoreJS.inRegion u.id (Machine.execStmt (n+2) u.env u.stmt) s = .ok flow t)
    (after : Reads {t with region := id+1} env e i v) (enough : i+3 ≤ n+2) :
    let decl := CoreJS.inRegion id (Machine.execStmt (n+2) env (.decl .var name e) : M w Flow)
    ∃ mid, decl s = .ok .normal mid ∧
      CoreJS.inRegion u.id (Machine.execStmt (n+2) u.env u.stmt) mid = .ok flow (t.assign dest v) ∧
      decl t = .ok .normal (t.assign dest v) := by
  have kept := MachinePrivateReset.keptRow nz closed safe n ran
  have live : MachineProjection.Access (t.cellAt dest) .var := by
    rw [kept.cells dest rfl]
    exact access
  refine ⟨{s.assign dest v with region := 0}, ?_, ?_, ?_⟩
  · exact (before.declarationBudget bound access.live (n+2)).trans (if_neg (Nat.not_lt.mpr enough))
  · have replay := MachinePrivateReset.replayWrite nz closed safe n v
    dsimp only at replay
    rw [ran, CoreJS.inRegion_result] at replay
    rw [CoreJS.inRegion_result]
    exact replay
  · rw [after.declarationBudget bound live.live, if_neg (Nat.not_lt.mpr enough)]
    obtain ⟨_, _, rfl⟩ := inRegion_ok_state ran
    rfl

theorem Value.machine {ps s a env e v m} (f : Value ps s a env e v m)
    (w : World) (hw : HostPromise.Worlds ps w) (d : Display) (id : Nat) :
    Reads {linkState w d s with region := id+1} env e m v := by
  cases f with
  | literal hit => exact Reads.literal hit
  | host member direct => exact Machine.Evaluates.intrinsic (HostPromise.intrinsics_worlds hw _ member) direct
  | @field root key addr _ f => exact readKeptField (t := linkState w d s) f rfl rfl id
  | @scale x cell k n mutable bound live =>
    apply Reads.binary (Reads.literal (a := .num k) rfl) (Reads.named (v := .num n) ?_)
    · intro n; rfl
    · have l : ({linkState w d s with region := id+1} : State w).cellAt cell = _ := live
      simp only [readVar, bound, M.bind_apply, getState, l]; rfl

inductive Rows (ps : List HostPromise) (a : Option Addr) :
    State World.probe → List LinkedUnit → State World.probe → Prop where
  | nil {s} : Rows ps a s [] s
  | cons {s id env x e dest v m us next} (bound : env.vars.lookup x = some dest)
      (value : Value ps s a env e v m)
      (tail : Rows ps a {s.assign dest v with region := 0} us next) :
      Rows ps a s ((id, .decl .const x e, env) :: us) next

def rows? (ps : List HostPromise) (a : Option Addr) (s : State World.probe) : (us : List LinkedUnit) →
    Option ((next : State World.probe) × PLift (Rows ps a s us next))
  | [] => some ⟨s,⟨.nil⟩⟩
  | (_, .decl .const x e, env) :: us => do
    let ⟨dest, bound⟩ ← (env.vars.lookup x).attach
    guard (s.cellAt dest).isSome
    let ⟨v,_,⟨value⟩⟩ ← value? ps s a env e
    let ⟨_,⟨tail⟩⟩ ← rows? ps a {s.assign dest v with region := 0} us
    return ⟨_,⟨.cons bound value tail⟩⟩
  | _ => none

theorem Rows.machine {ps a s us next} (r : Rows ps a s us next)
    (w : World) (hw : HostPromise.Worlds ps w) (d : Display) (fuel : Nat) (enough : 12 ≤ fuel) :
    Machine.runUnits fuel us (linkState w d s) = .ok () (linkState w d next) := by
  induction r with
  | nil => rfl
  | @cons s id env x e dest v m us next bound value tail ih =>
    have cost : m ≤ 7 := by cases value <;> decide
    let k := fuel-m-4
    have size : fuel = k+3+m+1 := by dsimp [k]; omega
    have step := (value.machine w hw d id).declaration .const x k
    rw [← size] at step
    simp only [Machine.runUnits, CoreJS.inRegion, modifyState, M.bind_apply, step, initVar, bound]
    exact ih

/-- The moved field row and all crossed scalar declarations start after
the same allocation. Check the actual candidate environments after rotating. -/
inductive Comparison (ps : List HostPromise) (s : State World.probe) :
    List LinkedUnit → List LinkedUnit → Prop where
  | rotate {u read peers vs mid a next}
      (prefixRow : ReachedRecord.Built s u mid a)
      (source : Rows ps (some a) mid (read :: peers) next)
      (target : Rows ps (some a) mid (peers ++ [read]) next)
      (ordered : MachineExchange.Ordered (u :: (peers ++ [read])) vs) :
      Comparison ps s (u :: read :: peers) vs
  | backwards {us vs} (forward : Comparison ps s us vs) : Comparison ps s vs us

private def forward? (ps : List HostPromise) (s : State World.probe) :
    (us vs : List LinkedUnit) → Option (PLift (Comparison ps s us vs))
  | u :: read :: peers, vs => do
    guard (read.stmt matches .decl .const _ (.get (.var _) (.str _)))
    guard (peers.any fun p => p.stmt matches .decl .const _ (.get (.prim (.globalRef _) []) (.str _)))
    let ⟨ordered⟩ ← (MachineExchange.checkOrdered (u :: (peers ++ [read])) vs).toOption
    let ⟨mid, a, ⟨built⟩⟩ ← ReachedRecord.build? s u
    let ⟨left, ⟨before⟩⟩ ← rows? ps (some a) mid (read :: peers)
    let ⟨right, ⟨afterRows⟩⟩ ← rows? ps (some a) mid (peers ++ [read])
    let ⟨same⟩ ← StateMatch.probe left right
    return ⟨.rotate built before (same.symm ▸ afterRows) ordered⟩
  | _, _ => none

def compare? (ps : List HostPromise) (s : State World.probe) (us vs : List LinkedUnit) :
    Option (PLift (Comparison ps s us vs)) :=
  forward? ps s us vs <|> (forward? ps s vs us).map fun h => ⟨.backwards h.down⟩

theorem Comparison.machine {ps s us vs} (c : Comparison ps s us vs) :
    MachineFamily.PrefixRuns (HostPromise.Worlds ps) s us vs := by
  induction c with
  | backwards _ ih => exact fun w hw d n => (ih w hw d n).symm
  | @rotate u read peers vs mid a next built source target ordered =>
    intro w hw d n
    rw [← ordered.runs w n, MachinePrefix.runCons _ _ (built.machine w d (n+2)),
      MachinePrefix.runCons _ _ (built.machine w d (n+2))]
    have positive := built.nonempty
    by_cases low : n+2 < ReachedRecord.width u * 6 + 6
    · simp only [low, ↓reduceIte]
    · simp only [low, ↓reduceIte, source.machine w hw d (n+2) (by omega), target.machine w hw d (n+2) (by omega)]

def check? (ps : List HostPromise) (work : MachineFamily.Prepared p q)
    (boundary : Thunk (Option (PLift (MachineFamily.Boundary work.pair)))) :
    Option (JointPlacement.Saved (HostPromise.Worlds ps) work ×
      PLift (Comparison ps work.pair.before.ready work.left work.right)) := do
  let ⟨rows⟩ ← compare? ps work.pair.before.ready work.left work.right
  let saved ← JointPlacement.finishMachineFor _ work boundary rows.machine
  return (saved, ⟨rows⟩)

end EsmSplit.Approaches.Operations.RecordRotation

end
