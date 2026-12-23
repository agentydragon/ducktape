module

public import Checker.Machine.LiteralBudget
public import Checker.Machine.Frontier
public import Checker.Machine.RegionExchange
import EsmSplit.CoreJS.Machine.MachineCallIsolation
import EsmSplit.CoreJS.SuspendingFuel

public section

namespace Debundle.Checker.MachineLiveBindings

open CoreJS CoreJS.LinkedBehavior MachineExchange

private theorem assigned {s t : State w} {env : Env} {name : Name} {c : Addr} {e : Expr} {v : Val}
    (bound : env.vars.lookup name = some c) (lit : e.literalValue? = some v) (id fuel : Nat)
    (done : Machine.runUnits fuel [(id,.decl .var name e,env)] s = .ok () t) :
    ∃ old, s.cellAt c = some ⟨some old,true⟩ ∧ t = {s.assign c v with region := 0} := by
  have more := Machine.Suspending.runUnits_le (Nat.le_add_right fuel 5) [(id,.decl .var name e,env)] s
  rw [done] at more
  have ran := (more.resolve_left (by simp)).symm
  have step := OrderedMachine.literalTwo (w := w) lit env .var name (fuel+3)
  rw [SharedPrefix.finish] at step
  simp only [Machine.runUnits, CoreJS.inRegion, M.bind_apply, modifyState, step,
    BEq.rfl, ↓reduceIte, writeVar, bound, getState] at ran
  have cell : ({s with region := id+1} : State w).cellAt c = s.cellAt c := rfl
  rw [cell] at ran
  cases h : s.cellAt c with
  | none => rw [h] at ran; contradiction
  | some b =>
    obtain ⟨value, mutable⟩ := b
    cases value <;> cases mutable <;> rw [h] at ran <;> try contradiction
    exact ⟨_, rfl, (Res.ok.inj ran).2.symm⟩

/-- Linked cells persist across every successful prefix. Only established
initialization is remembered, never a value from before an opaque operation. -/
structure Facts where
  present : Addr → Bool
  mutableAt : Addr → Bool
  initialized : Std.HashSet Addr := {}

def Facts.Holds (f : Facts) (s : State w) : Prop :=
  (∀ c, f.present c → (s.cellAt c).isSome) ∧
  (∀ c, f.mutableAt c → Writable s c) ∧
  (∀ c ∈ f.initialized, ∃ v m, s.cellAt c = some ⟨some v, m⟩)

theorem Facts.writable {f : Facts} {s : State w} (h : f.Holds s) {c : Addr}
    (hit : f.mutableAt c = true) : ∃ v, s.cellAt c = some ⟨some v, true⟩ := h.2.1 c hit

def Facts.empty : Facts := ⟨fun _ => false,fun _ => false,{}⟩

theorem Facts.begin (s : State w) : Facts.empty.Holds s := by simp [Facts.empty, Facts.Holds]

def Facts.linked (ready : State World.probe) : Facts :=
  ⟨fun c => (ready.cellAt c).isSome, writableAt ready, {}⟩

theorem Facts.afterPrefix {ready : State World.probe} {s t : State w} {pre : List LinkedUnit} {fuel : Nat}
    (start : ∃ d, s = linkState w d ready) (ran : Machine.runUnits fuel pre s = .ok () t) :
    (Facts.linked ready).Holds t := by
  obtain ⟨d,rfl⟩ := start
  exact ⟨(MachineRegionExchange.prefixStore ran).2,
    fun c ok => Machine.runUnits_preservesWritable ran (writable_of_writableAt (s := linkState w d ready) ok),
    by simp [Facts.linked]⟩

structure Row (f : Facts) (u : LinkedUnit) where
  cell : Addr
  reads : List Addr
  frame : ∀ {w} (s : State w), f.Holds s → ∃ x : Framed u s, x.cell = cell ∧ x.reads = reads

def rowWith? (f : Facts) : (u : LinkedUnit) → (lookup : Name → Option Addr) →
    (∀ x, lookup x = u.env.vars.lookup x) → Option (Row f u)
  | (id,.decl kind x e,env), lookup, eq => do
    let ⟨dst,hit⟩ ← (lookup x).attach
    have bound := (eq x).symm.trans hit
    if writable : kind ≠ .var ∨ f.mutableAt dst = true then
      let destReads := if kind == .var then [dst] else []
      have live {w} (s : State w) (h : f.Holds s) (var : kind = .var) : Writable s dst :=
        h.2.1 dst (writable.resolve_left (fun ne => ne var))
      match shape : e with
      | .var y =>
        let ⟨src,found⟩ ← (lookup y).attach
        have linked := (eq y).symm.trans found
        if mem : f.mutableAt src = true ∨ src ∈ f.initialized then
          return ⟨dst, destReads ++ [src], by
            intro w s h
            subst e
            have readable : ∃ v m, s.cellAt src = some ⟨some v, m⟩ := by
              rcases mem with initial | recent
              · obtain ⟨v,hv⟩ := h.2.1 src initial
                exact ⟨v,true,hv⟩
              · exact h.2.2 src recent
            obtain ⟨v,_,hv⟩ := readable
            let p : MachineProjection.Projection s env (.var y) :=
              ⟨[src], v, 1, fun t same _ => MachineProjection.Reads.named (by
                simp only [readVar, linked, M.bind_apply, getState, (same src (by simp)).trans hv]
                rfl)⟩
            refine ⟨Framed.declaration (id := id) p bound (live s h) ?_, rfl, ?_⟩
            · intro a ha; exact ⟨src, by simp [p], by change v = .obj a at ha; simp [hv, ha]⟩
            · cases kind <;> rfl⟩
        else none
      | rhs => do
        if rhs matches .unary .. | .binary .. then
          let u ← MachineLiteralBudget.numeric? env rhs
          return ⟨dst, destReads, by
            intro w s h
            subst rhs
            let p : MachineProjection.Projection s env e :=
              ⟨[], .num u.value, u.cost, fun t _ _ => u.read t⟩
            refine ⟨Framed.declaration (id := id) p bound (live s h) ?_, rfl, ?_⟩
            · intro a ha; cases ha
            · cases kind <;> rfl⟩
        let ⟨v,lit⟩ ← rhs.literalValue?.attach
        return ⟨dst, destReads, by
          intro w s h
          subst rhs
          let p : MachineProjection.Projection s env e :=
            ⟨[], v, 1, fun _ _ _ => MachineProjection.Reads.literal lit⟩
          refine ⟨Framed.declaration (id := id) p bound (live s h) ?_, rfl, ?_⟩
          · intro a ha; exact (literalPrimitive lit a ha).elim
          · cases kind <;> rfl⟩
    else none
  | _, _, _ => none

/-- A binding frame has already been derived at these facts. The heap law
is independent of the prefix, and is forced only on the region path. -/
structure Evidence (f : Facts) (u : LinkedUnit) where
  binding : Option (Row f u)
  region : Thunk (Option ((src : List Addr) × PLift (MachineRegionExchange.Isolated u src)))

private def indexedEvidence (f : Facts) (u : LinkedUnit) (lookup : Name → Option Addr)
    (valid : ∀ x, lookup x = u.env.vars.lookup x) : Evidence f u :=
  ⟨rowWith? f u lookup valid, Thunk.mk fun _ => MachineRegionExchange.classify? u⟩

def evidence (f : Facts) (u : LinkedUnit) : Evidence f u :=
  indexedEvidence f u (fun x => u.env.vars.lookup x) (fun _ => rfl)

/-- Retain the same succession of binding facts for the region view.
A source can be supplied by a writer inside the interval. -/
inductive Rows : Facts → List LinkedUnit → Type where
  | nil {f} : Rows f []
  | cons {u us f next} (head : Evidence f u)
      (advance : ∀ {w} {s t : State w} {n}, Facts.Holds f s → Machine.runUnits n [u] s = .ok () t → Facts.Holds next t)
      (tail : Rows next us) : Rows f (u :: us)

private structure Step (f : Facts) (u : LinkedUnit) where
  effect : ScheduleFrontier.Effect
  next : Facts
  enabled : ∀ {w} (s : State w), f.Holds s → Action.Enabled ⟨u,effect⟩ s
  advance : ∀ {w} {s t : State w} {n}, f.Holds s → Machine.runUnits n [u] s = .ok () t → next.Holds t

private def written {u : LinkedUnit} {f : Facts} (r : Row f u) : Step f u :=
  ⟨some (access r.reads r.cell),
    {f with initialized := if f.present r.cell then f.initialized.insert r.cell else f.initialized},
    by
      intro w s h fx eq
      obtain ⟨x,cell,reads⟩ := r.frame s h
      exact ⟨x, by rw [cell,reads]; exact (Option.some.inj eq).symm⟩,
    by
      intro w s t n h ran
      refine ⟨fun c hc => (MachineRegionExchange.prefixStore ran).2 c (h.1 c hc),
        fun c hc => Machine.runUnits_preservesWritable ran (h.2.1 c hc), ?_⟩
      obtain ⟨x,cell,_⟩ := r.frame s h
      rw [MachinePrefix.runCons u [] (x.step n s (.refl _ _) rfl)] at ran
      split at ran
      · contradiction
      cases ran
      intro c mem
      rw [cell]
      change c ∈ (if f.present r.cell then f.initialized.insert r.cell else f.initialized) at mem
      by_cases same : c = r.cell
      · subst c
        have here : (s.cellAt r.cell).isSome := by
          split at mem
          · exact h.1 _ ‹_›
          · obtain ⟨v,m,atCell⟩ := h.2.2 _ mem
            simp [atCell]
        change ∃ v m, (s.assign r.cell x.value).cellAt _ = _
        rw [s.cellAt_assign_self]
        cases hit : s.cellAt r.cell with
        | none => simp [hit] at here
        | some b => exact ⟨x.value,b.mutable, rfl⟩
      · have prev : c ∈ f.initialized := by split at mem <;> simpa [Ne.symm same] using mem
        obtain ⟨v,m,hit⟩ := h.2.2 c prev
        exact ⟨v,m,(s.cellAt_assign_other _ _ c same).trans hit⟩⟩

private def barrier (f : Facts) (u : LinkedUnit) : Step f u :=
  ⟨none, {f with initialized := {}}, by simp [Action.Enabled], by
    intro w s t n h ran
    exact ⟨fun c hc => (MachineRegionExchange.prefixStore ran).2 c (h.1 c hc),
      fun c hc => Machine.runUnits_preservesWritable ran (h.2.1 c hc), by simp⟩⟩

/-- With no link premise a successful var assignment can itself prove
writability. This also covers standalone checks at arbitrary starts. -/
private def opaqueStep (f : Facts) : (u : LinkedUnit) → Step f u
  | (id,.decl .var x e,env) => Id.run do
    let u : LinkedUnit := (id,.decl .var x e,env)
    let some ⟨c,bound⟩ := (env.vars.lookup x).attach | return barrier f u
    let some ⟨v,lit⟩ := e.literalValue?.attach | return barrier f u
    return ⟨none, {f with initialized := {}, mutableAt := fun a => a == c || f.mutableAt a},
      by simp [Action.Enabled], by
        intro w s t n h ran
        refine ⟨fun a ha => (MachineRegionExchange.prefixStore ran).2 a (h.1 a ha), ?_, by simp⟩
        intro a ha
        apply Machine.runUnits_preservesWritable ran
        simp only [Bool.or_eq_true, beq_iff_eq] at ha
        rcases ha with rfl | here
        · obtain ⟨old,ok,_⟩ := assigned bound lit id n ran
          exact ⟨old, ok⟩
        · exact h.2.1 a here⟩
  | u => barrier f u


/-- What the following interval may assume after a successful run. -/
structure FinalFacts (f : Facts) (us : List LinkedUnit) where
  final : Facts
  holds : ∀ {w} {s t : State w} {n}, f.Holds s → Machine.runUnits n us s = .ok () t → final.Holds t

private def classifyRow (f : Facts) (prev : Option ScopeIndex) (u : LinkedUnit) :
    ScopeIndex × Evidence f u × Step f u :=
  let ⟨idx, vars⟩ := ScopeIndex.of u.env.vars prev
  let info := indexedEvidence f u (fun x => idx.map[x]?) (fun x => (idx.exact x).trans (by rw [vars]))
  let a := match info.binding with
    | some r => written r
    | none => opaqueStep f u
  (idx,info,a)

@[inline] private def FinalFacts.prepend {f u us} (a : Step f u) (tail : FinalFacts a.next us) :
    FinalFacts f (u :: us) :=
  ⟨tail.final, by
    intro w s t n h ran
    change Machine.runUnits n ([u] ++ us) s = _ at ran
    rw [MachineExchange.append] at ran
    obtain ⟨_,_,first,last⟩ := bind_ok ran
    exact tail.holds (a.advance h first) last⟩

/-- A checked, unchanged interval needs no exchange actions. Release each
set of initialized bindings as soon as the next row has consumed it. -/
def finalFacts (f : Facts) (prev : Option ScopeIndex) : (us : List LinkedUnit) → FinalFacts f us
  | [] => ⟨f,by intro w s t n h ran; cases ran; exact h⟩
  | u :: us =>
    let (idx,_,a) := classifyRow f prev u
    .prepend a (finalFacts a.next (some idx) us)

structure Analysis (f : Facts) (us : List LinkedUnit) extends FinalFacts f us where
  rows : Rows f us
  actions : List Action
  units : execute actions = us
  ready : ∀ {w} (s : State w), f.Holds s → Ready actions s

/-- The index is shared by adjacent statements from the same linked scope.
Each read is resolved before the corresponding write is recorded. -/
def analyze (f : Facts) (prev : Option ScopeIndex) : (us : List LinkedUnit) → Analysis f us
  | [] => ⟨finalFacts f prev [],.nil,[],rfl,fun _ _ => trivial⟩
  | u :: us =>
    let (idx,info,a) := classifyRow f prev u
    let tail := analyze a.next (some idx) us
    ⟨.prepend a tail.toFinalFacts, .cons info a.advance tail.rows, ⟨u,a.effect⟩ :: tail.actions,
      congrArg (u :: ·) tail.units, fun s h => ⟨a.enabled s h, fun _ t ran => tail.ready t (a.advance h ran)⟩⟩

def Facts.known (f : Facts) (c : Addr) : Bool :=
  f.mutableAt c || f.initialized.contains c

theorem Facts.readable {f : Facts} {s : State w} (h : f.Holds s) {c : Addr} (hit : f.known c) :
    ∃ v m, s.cellAt c = some ⟨some v,m⟩ := by
  simp only [known, Bool.or_eq_true] at hit
  rcases hit with initial | recent
  · obtain ⟨v,hv⟩ := h.2.1 _ initial
    exact ⟨v,true,hv⟩
  · exact h.2.2 _ recent

structure Cut (starts : (w : World) → State w → Prop) (pre : List LinkedUnit) where
  facts : Facts
  valid : ∀ w n s, starts w s → ∀ mid, Machine.runUnits (n+2) pre s = .ok () mid → facts.Holds mid

private def stepAt? {starts : (w : World) → State w → Prop} {pre : List LinkedUnit}
    (cut : Cut starts pre) {a b : LinkedUnit} (left : Evidence cut.facts a) (right : Evidence cut.facts b) :
    Option (PLift (PairAt starts pre a b)) := do
  let x ← left.binding
  let y ← right.binding
  if safe : x.cell ≠ y.cell ∧ y.cell ∉ x.reads ∧ x.cell ∉ y.reads then
    return ⟨by
      intro w n s start mid ran
      have h := cut.valid w n s start mid ran
      obtain ⟨l,lcell,lreads⟩ := x.frame mid h
      obtain ⟨r,rcell,rreads⟩ := y.frame mid h
      exact l.commute r (by simpa only [Framed.Independent,lcell,rcell,lreads,rreads] using safe) (n+2)⟩
  else none

def step? {starts : (w : World) → State w → Prop} (pre : List LinkedUnit) (a b : LinkedUnit) :=
  let path := finalFacts Facts.empty none pre
  let cut : Cut starts pre := ⟨path.final, fun _ _ s _ _ h => path.holds (Facts.begin s) h⟩
  stepAt? cut (evidence cut.facts a) (evidence cut.facts b)

abbrev LinkedCut (ready : State World.probe) :=
  Cut (fun w s => ∃ d, s = linkState w d ready)

/-- An adjacent swap only invalidates facts after the cut. -/
def Cut.extend {starts pre} (cut : Cut starts pre) (us : List LinkedUnit)
    (path : FinalFacts cut.facts us) : Cut starts (pre ++ us) :=
  ⟨path.final, by
    intro w n s start mid ran
    rw [MachineExchange.append] at ran
    obtain ⟨_,t,h,g⟩ := bind_ok ran
    exact path.holds (cut.valid w n s start t h) g⟩

def linkedCut (ready : State World.probe) (pre : List LinkedUnit) : LinkedCut ready pre :=
  let path := finalFacts (Facts.linked ready) none pre
  ⟨path.final, fun _ _ _ start _ ran =>
    path.holds (Facts.afterPrefix (pre := []) (fuel := 0) start rfl) ran⟩

def regionAt? {ready pre} (cut : LinkedCut ready pre)
    {a b : LinkedUnit} (x : Evidence cut.facts a) (y : Evidence cut.facts b) :
    Option (PLift (PairAt (fun w s => ∃ d, s = linkState w d ready) pre a b)) := do
  let ⟨src,⟨left⟩⟩ ← x.region.get
  let ⟨dst,⟨right⟩⟩ ← y.region.get
  if ok : a.id ≠ b.id ∧ a.id+1 < ready.heap.size ∧ b.id+1 < ready.heap.size then
    if live : (∀ c ∈ src, c.region ≠ b.id+1 ∧ cut.facts.known c) ∧
        (∀ c ∈ dst, c.region ≠ a.id+1 ∧ cut.facts.known c) then
      return ⟨by
        intro w n s start mid ran
        have h := cut.valid w n s start mid ran
        obtain ⟨d,rfl⟩ := start
        have size : mid.heap.size = ready.heap.size := (MachineRegionExchange.prefixStore ran).1
        exact MachineRegionExchange.commute (left w _ (fun c hc => (live.1 c hc).1))
          (right w _ (fun c hc => (live.2 c hc).1)) ok.1 mid
          (size ▸ ok.2.1) (size ▸ ok.2.2) _
          (fun c hc => Facts.readable h (live.1 c hc).2) (fun c hc => Facts.readable h (live.2 c hc).2)⟩
    else none
  else none

def linkedAt? {ready pre} (cut : LinkedCut ready pre) (a b : LinkedUnit) :=
  let x := evidence cut.facts a
  let y := evidence cut.facts b
  stepAt? cut x y <|> regionAt? cut x y

def linkedStep? (ready : State World.probe) (pre : List LinkedUnit) (a b : LinkedUnit) :=
  linkedAt? (linkedCut ready pre) a b

end Debundle.Checker.MachineLiveBindings
end
