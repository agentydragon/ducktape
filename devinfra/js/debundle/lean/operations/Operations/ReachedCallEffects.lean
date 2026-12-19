module

public import Operations.ReachedCallCut
public import Operations.ScalarKey
public import Operations.ScheduleIndex

@[expose] public section

namespace EsmSplit.Approaches.Operations.ReachedCallEffects

open CoreJS CoreJS.LinkedBehavior ScheduleFrontier ConstantCallPlacement

def effect (rs ws : List Addr) : Effect :=
  some ⟨rs.map ScalarSchedule.key, ws.map ScalarSchedule.key⟩

/-- No injectivity assumption: a key collision can only block a crossing. -/
theorem apart {r w r' w' : List Addr} (ok : Independent (effect r w) (effect r' w')) :
    (∀ c ∈ r', c ∉ w) ∧ (∀ c ∈ w', c ∉ r ∧ c ∉ w) := by
  obtain ⟨u, v, hu, hv, a, b⟩ := ok
  cases Option.some.inj hu
  cases Option.some.inj hv
  exact ⟨fun c h k => a _ (List.mem_map_of_mem h) (List.mem_map_of_mem k),
    fun c h => ⟨fun k => (b _ (List.mem_map_of_mem h)).1 (List.mem_map_of_mem k),
      fun k => (b _ (List.mem_map_of_mem h)).2 (List.mem_map_of_mem k)⟩⟩

/-- The earlier row is the peer (marker or snapshot); the call advances. -/
theorem indexed {x : ScheduleIndex} {f : Nat → Effect} (ok : x.validate f = true) :
    x.source.Pairwise (fun i j => x.rank j < x.rank i → Independent (f i) (f j)) :=
  scan_sound (ScheduleIndex.checked ok).2

theorem crossing {x : ScheduleIndex} {f : Nat → Effect} (ok : x.validate f = true)
    {i j : Nat} (order : [i,j].Sublist x.source) (inv : x.rank j < x.rank i) :
    Independent (f i) (f j) :=
  (List.pairwise_cons.mp ((indexed ok).sublist order)).1 j List.mem_cons_self inv

structure Writer (s : State World.probe) (i : Nat) (env : Env) (f x : Name) where
  src : Addr
  dst : Addr
  fn : Val
  mutable : Bool
  linked : env.vars.lookup f = some src
  live : s.cellAt src = some ⟨some fn, mutable⟩
  target : env.vars.lookup x = some dst
  call : NullaryWriter.Checked {s with region := i+1} fn

def Writer.check? (s : State World.probe) (i : Nat) (env : Env) (f x : Name) : Option (Writer s i env f x) := do
  let ⟨src, linked⟩ ← (env.vars.lookup f).attach
  let ⟨dst, target⟩ ← (env.vars.lookup x).attach
  match live : s.cellAt src with
  | some ⟨some fn, mutable⟩ => return ⟨src, dst, fn, mutable, linked, live, target, ← NullaryWriter.check? _ fn⟩
  | _ => none

abbrev callRow (i : Nat) (env : Env) (f x : Name) : LinkedUnit := (i, .decl .const x (.call (.var f) []), env)
abbrev peerRow (j : Nat) (scope : Env) (y : Name) (rhs : Expr) : LinkedUnit := (j, .decl .const y rhs, scope)

variable {s : State World.probe} {i j : Nat} {env scope : Env} {f x y : Name} {rhs : Expr}

def Writer.effects (h : Writer s i env f x) := effect [h.src, h.call.cell] [h.dst, h.call.cell]

def readerEffects (c : SharedPrefix.Callee s env f) (dst : Addr) := effect (c.src :: c.summary.cells) [dst]

def peerEffects (p : MachineIntrinsicBudget.Capture [] s scope y rhs .const) := effect p.source.cells [p.dest]

theorem reader {dst} (c : SharedPrefix.Callee s env f) (target : env.vars.lookup x = some dst)
    (distinct : c.src ≠ dst) (p : MachineIntrinsicBudget.Capture [] s scope y rhs .const)
    (ok : Independent (peerEffects p) (readerEffects c dst)) :
    Runs s [callRow i env f x, peerRow j scope y rhs] [peerRow j scope y rhs, callRow i env f x] := by
  obtain ⟨reads,writes⟩ := apart ok
  have away : p.dest ∉ c.src :: c.summary.cells := fun h => reads _ h List.mem_cons_self
  have d := writes dst List.mem_cons_self
  have ne : dst ≠ p.dest := fun h => d.2 (h ▸ List.mem_cons_self)
  exact ⟨.call c target p ⟨distinct, away, ne, d.1⟩, fun w disp n =>
    MachineExchange.Framed.commute
      (MachineExchange.Framed.constantCall c target i (linkState w disp s) (fun _ _ => rfl) c.found)
      (MachineCapture.frame j p (w := w) (by simp [HostPromise.Worlds]) disp) ⟨ne, away, d.1⟩ (n+2)⟩

/-- Changing a disjoint cell preserves the actual function object and the
live mutable number found through its closure environment. -/
def Writer.after (h : Writer s i env f x) (mark : Addr) (v : Val)
    (dispatch : h.src ≠ mark) (counter : h.call.cell ≠ mark) :
    Writer {s.assign mark v with region := 0} i env f x :=
  ⟨h.src, h.dst, h.fn, h.mutable, h.linked, (s.cellAt_assign_other mark v h.src dispatch).trans h.live, h.target,
    { h.call with
      found := h.call.found
      live := (s.cellAt_assign_other mark v h.call.cell counter).trans h.call.live }⟩

def Writer.post (h : Writer s i env f x) : State World.probe := {h.call.post.assign h.dst h.call.value with region := 0}

private theorem Writer.budget (h : Writer s i env f x) (fuel : Nat) (w : World) (d : Display) :
    inRegion i (Machine.execStmt fuel env (.decl .const x (.call (.var f) []))) (linkState w d s) =
      if fuel < 22 then .fuel else .ok .normal (linkState w d h.post) := by
  let active := linkState w d {s with region := i+1}
  have run := SharedPrefix.callBudget (s := active) (cost := h.call.machineCost) (by change 3 ≤ 16; decide)
    h.linked h.live (h.call.machine w d) x fuel
  rw [inRegion_result]
  change Machine.execStmt fuel env _ {linkState w d s with region := i+1} = _ at run
  rw [run]
  by_cases low : fuel < 22 <;>
    simp only [NullaryWriter.Checked.machineCost, show 16+6 = 22 by decide, low, ↓reduceIte, initVar, h.target] <;> rfl

private def Writer.rowBudget (h : Writer s i env f x) : MachineDeclaration.Budget s (callRow i env f x) :=
  ⟨22, h.post, fun fuel w _ d => h.budget fuel w d⟩

private def markBudget {src : State World.probe} {mark v} (bound : scope.vars.lookup y = some mark)
    (lit : rhs.literalValue? = some v) : MachineDeclaration.Budget src (peerRow j scope y rhs) :=
  ⟨4, {src.assign mark v with region := 0}, by
    intro fuel w _ d
    match fuel with
    | 0 | 1 => rfl
    | n+2 =>
      simp only [LinkedUnit.id, LinkedUnit.env, LinkedUnit.stmt, show n+2 < 4 ↔ n < 2 by omega]
      exact SharedPrefix.literalWrite (by decide) bound lit n⟩

/-- Independence supplies all three address exclusions. No second planner,
retry or four-way replay check supplies the pair equality. -/
theorem writer (h : Writer s i env f x) {mark v} (bound : scope.vars.lookup y = some mark)
    (lit : rhs.literalValue? = some v) (ok : Independent (effect [] [mark]) h.effects) :
    Runs s [callRow i env f x, peerRow j scope y rhs] [peerRow j scope y rhs, callRow i env f x] := by
  obtain ⟨reads, writes⟩ := apart ok
  have away (c : Addr) (h : c ∉ [mark]) : c ≠ mark := fun eq => h (by simp [eq])
  have dispatch := away _ (reads _ List.mem_cons_self)
  have counter := away h.call.cell (reads h.call.cell (by simp))
  have dst := away _ (writes _ List.mem_cons_self).2
  let other := h.after mark v dispatch counter
  have same : {h.post.assign mark v with region := 0} = other.post := by
    let n := Val.num (h.call.old + h.call.delta)
    have comm : (((s.assign h.call.cell n).assign h.dst h.call.value).assign mark v) =
        (((s.assign mark v).assign h.call.cell n).assign h.dst h.call.value) := by
      rw [(s.assign h.call.cell n).assign_comm h.dst mark _ _ dst, s.assign_comm h.call.cell mark _ _ counter]
    exact congrArg (fun t : State World.probe => {t with region := 0}) comm
  have step (t : State World.probe) (g : Writer t i env f x) :
      Replayed t (callRow i env f x) g.post 22 7 := .writer g.linked g.live g.target g.call
  refine ⟨.replay (.mk (step s h) (.marker bound lit) (.marker bound lit) (same.symm ▸ step _ other) rfl rfl), ?_⟩
  intro w d n
  have a := (MachinePrefix.pair h.rowBudget (markBudget (j := j) bound lit)).run (n+2) w trivial d
  have b := (MachinePrefix.pair (markBudget (j := j) bound lit) other.rowBudget).run (n+2) w trivial d
  change Machine.runUnits _ _ _ = if n+2 < 22 then .fuel else .ok () (linkState w d _) at a b
  rw [a, b]
  exact congrArg (fun t : State World.probe => if n+2 < 22 then Res.fuel else Res.ok () (linkState w d t)) same

theorem writerSnapshot (h : Writer s i env f x) {r ws} (read : h.call.cell ∈ r) :
    ¬Independent (effect r ws) h.effects := fun ok => ((apart ok).2 h.call.cell (by simp)).1 read

end EsmSplit.Approaches.Operations.ReachedCallEffects

end
