module

public import Checker.Host.Footprint
import Checker.Host.Completion
import Checker.Machine.BaseClass
import Checker.Machine.ClosedExpression
public import Checker.Machine.Collection
public import Checker.Machine.Schedule
import Checker.Machine.Freeze
import Checker.Machine.Symbol
import EsmSplit.CoreJS.Host.HostWriteFilter

public section

namespace Debundle.Checker.HostRotation

open CoreJS CoreJS.LinkedBehavior CoreJS.LinkedBehavior.JobObservation
open CoreJS.Machine.Suspending OrderedMachine MachineFamily

variable {w : World} {p q : Program} {a b : Res w Unit}

open RecordRotation

abbrev Rotation (ps : List HostPromise) (s : State World.probe) (xs ys : List LinkedUnit) :=
  (ticks : Nat) × PLift (∀ w, HostPromise.Worlds ps w → ∀ d n, ticks ≤ n+2 →
    SameAt (Machine.runUnits (n+2) xs (linkState w d s)) (Machine.runUnits (n+2) ys (linkState w d s)))

structure Across (ps : List HostPromise) (s : State World.probe) (peers : List LinkedUnit)
    (row : LinkedUnit) where
  ticks : Nat
  next : State World.probe
  run : ∀ w, HostPromise.Worlds ps w → ∀ d n, ticks ≤ n+2 →
    step (n+2) row (linkState w d s) = .ok .normal (linkState w d next)
  move : ∀ w, HostPromise.Worlds ps w → ∀ d n, ticks ≤ n+2 →
    SameAt (Machine.runUnits (n+2) (peers ++ [row]) (linkState w d s))
      (Machine.runUnits (n+2) peers (linkState w d next))

/-- Use the same statement driver for a fixed block as for a complete
order. A partial proof only describes the rows the driver finished. -/
private def crossingLaws (ps : List HostPromise) (peers : List LinkedUnit)
    (cross : ∀ s row, Option (Across ps s peers row)) :
    Compose.Laws (fun s row => Across ps s peers row)
      (fun s rows => Rotation ps s (peers ++ rows) (rows ++ peers)) where
  check := cross
  next := fun h => h.next
  empty := fun _ => ⟨0,⟨by simp only [List.append_nil,List.nil_append]; exact fun _ _ _ _ _ => .refl _⟩⟩
  prepend := fun {s row tail} h ⟨cost,⟨rest⟩⟩ =>
    ⟨max h.ticks cost,⟨by
      intro w hw d n enough
      have run := h.run w hw d n (by omega)
      have one := h.move w hw d n (by omega)
      have more := one.bind (fun _ => Machine.runUnits (n+2) tail)
      change SameAt
        ((Machine.runUnits (n+2) (peers ++ [row]) >>= fun _ => Machine.runUnits (n+2) tail) (linkState w d s))
        ((Machine.runUnits (n+2) peers >>= fun _ => Machine.runUnits (n+2) tail) (linkState w d h.next)) at more
      rw [← MachineExchange.append, ← MachineExchange.append, List.append_assoc, List.singleton_append] at more
      apply more.trans
      rw [List.cons_append, cons _ row, M.bind_apply, run]
      exact rest w hw d n (by omega)⟩⟩

private def acrossCall? (ps : List HostPromise) (call : LinkedUnit) (s : State World.probe)
    (row : LinkedUnit) (intrinsics : Thunk (Intrinsics ps) := Thunk.mk fun _ => .none)
    (tryAllocation := true) : Option (Across ps s [call] row) := do
  if let some h := advance? ps s call row tryAllocation then
    return ⟨h.ticks,h.next,fun w _ => h.run w,by
      intro w hw d n enough
      have one := h.rows w hw d n enough
      rw [cons _ row, M.bind_apply, h.run w d n enough] at one
      exact one⟩
  let h ← dependentWrite? ps s call intrinsics row
  return ⟨h.ticks,{s.assign h.dest h.value with region := 0},
    fun w hw d n enough => h.step w hw d n enough,
    fun w hw d n enough => writeRows h w hw d n enough []⟩

def series? (ps : List HostPromise) (call : LinkedUnit) (s : State World.probe) (rows : List LinkedUnit) :
    Option (Rotation ps s (call :: rows) (rows ++ [call])) := do
    let front := (crossingLaws ps [call] (fun s row => acrossCall? ps call s row)).scan s rows
    let .isTrue done := (inferInstance : Decidable (front.rest = [])) | none
    have same : front.done = rows := by simpa only [done,List.append_nil] using front.split.symm
    return same ▸ front.budget

def class? (ps : List HostPromise) (s : State World.probe) :
    (u : LinkedUnit) → Option (MachineCollection.Declaration ps s u)
  | (id,.decl k x (.cls label self ctor ms),env) => do
    let stable : Option (PLift (MachineClassMembers.SymbolRead (HostPromise.Worlds ps))) :=
      if mem : .intrinsic .unreplacedSymbol ∈ HostPromise.closure ps then
        some ⟨fun w hw => (HostPromise.closure_worlds hw (.intrinsic .unreplacedSymbol) mem).1⟩
      else none
    if ok : LinkedBehavior.inRegion (id+1) env x ∧ ms.all MachineRegion.simpleStatic then
      let ⟨operands⟩ ← MachineClassMembers.operands? stable ms
      let b ← MachineDeclaration.baseClassFor? _ stable s (id,.decl k x (.cls label self ctor ms),env)
      return ⟨⟨b.threshold,b.next,fun w hw d n enough =>
          (b.run n w hw d).trans (ite_eq_right (Nat.not_lt.mpr enough))⟩,
        fun w hw => MachineRegion.declaration
          (MachineRegion.Operand.baseClassWith label self ctor (operands w hw _ _) ok.2)
          (fun _ hit => inRegion_owns ok.1 hit) k⟩
    else none
  | _ => none

private def writesBefore (work : Prepared p q) (ps : List HostPromise) (row : LinkedUnit) :=
  writtenBefore ps work.rows.before.full row.id ++ writtenBefore ps work.rows.after.full row.id

/-- Declarations whose evaluation relies on a promise about the host.
`summarized?` handles the rest. -/
def declaration? (work : Prepared p q) (ps : List HostPromise) (ready : State World.probe)
    (first : LinkedUnit) : Option (MachineCollection.Declaration ps ready first) := do
  -- Only laws that rely on the host need the write-filtered premises.
  let ⟨kept,admit⟩ := HostPromise.withoutReads (writesBefore work ps first) ps
  let h ← class? kept ready first <|> MachineCollection.check? kept ready first <|>
    MachineCollection.publish? kept ready (MachineFreeze.check? kept) first <|>
    MachineCollection.publish? kept ready (MachineSymbol.check? kept) first <|>
    MachineCollection.publish? kept ready (MachineClosedExpression.check? kept) first
  return ⟨⟨h.ticks,h.next,fun w hw => h.step w (admit w hw)⟩,fun w hw => h.localStep w (admit w hw)⟩

open MachinePrivateReset in
private def reader? (call : LinkedUnit) : (u : LinkedUnit) →
    Option (PLift (∀ w n, Local (u.id+1) (fun c => ¬ Within call (.cell c))
      (Machine.execStmt n u.env u.stmt : M w Flow)))
  | (id,.decl kind x e,env) => do
    let .isTrue own := (inferInstance : Decidable (LinkedBehavior.inRegion (id+1) env x = true)) | none
    let ⟨arg⟩ ← MachineRegion.checkWith (id+1) (fun c => reachable call (.cell c) ≠ true) env e
    return ⟨fun w => MachineRegion.declaration (arg w)
      (fun _ found => LinkedBehavior.inRegion_owns own found) kind⟩
  | _ => none

open MachinePrivateReset in
/-- The shared prefix supplies computed keys. The call can only reach
its own region and roots, and the table reads neither. -/
def computed? (ready : State World.probe) (ps : List HostPromise) (pre : List LinkedUnit)
    (call row : LinkedUnit) :
    Option (Rotation ps ready (pre ++ [call,row]) (pre ++ [row,call])) := do
  guard (row.stmt matches .decl _ _ (.obj _))
  let setup ← MachinePrefix.prefixBudget? ready pre
  let h ← MachineObject.check? setup.next row
  let ⟨loc⟩ ← reader? call row
  let .isTrue ok := (inferInstance : Decidable (call.id+1 ≠ row.id+1 ∧ setup.next.region = 0 ∧
    accessOk setup.next [] (reachable call) ∧ (call.env.capture call.stmt.free).nodes.all (reachable call) ∧
    MachineScope.supported call.stmt)) | none
  return ⟨max setup.threshold h.threshold,⟨by
    intro w _ d n enough
    rw [MachineExchange.append, MachineExchange.append]
    have start := (setup.run (n+2) w trivial d).trans (ite_eq_right (by omega))
    have run := (h.run (n+2) w trivial d).trans (ite_eq_right (by omega))
    change step (n+2) row _ = _ at run
    simp only [M.bind_apply, start, cons _ row, run]
    have away : Away (row.id+1) (fun c => ¬ Within call (.cell c)) (Within call) :=
      ⟨(withinAway (Nat.succ_ne_zero _) ok.1).region,fun _ allowed read => read allowed⟩
    refine framedWindow (G := Region call) [call] (loc w _) run away (withinRealm call)
      (accessOk_sound ok.2.2.1)
      (by constructor <;> simp [linkState]) ok.2.1 ?_
    intro u mem
    obtain rfl := List.mem_singleton.mp mem
    exact ⟨⟨ok.1,Or.inr rfl⟩,privateFrameWith away ok.2.2.2.1 ok.2.2.2.2 n⟩⟩⟩

/-- A declaration with a local execution proof needs no preserved reads.
The same closed envelope that protects allocation plans also frames that
execution, even for declarations outside the allocation grammar. -/
def localWindow? {ps s peers row} (init : MachineCollection.Declaration ps s row)
    (proposal : Proposal s peers) :
    Option ((h : Across ps s peers row) × AllocationFrame h.next peers) := do
  let keep := fun r => r ∉ proposal.visible
  let .isTrue safe := (inferInstance : Decidable (¬ keep 0 ∧ keep (row.id+1))) | none
  let ⟨closed⟩ ← proposal.check.get
  have away : Away (row.id+1) (fun _ => False) (fun x => visibleToCall keep x = true) := by
    refine ⟨?_,fun _ _ h => h⟩
    intro x allowed eq
    exact (of_decide_eq_true allowed) (eq.symm ▸ safe.2)
  let step : Across ps s peers row := ⟨init.ticks,init.next,fun w hw d n => init.step w hw d (n+2),by
    intro w hw d n enough
    refine framedWindow (G := fun g => ¬ keep g) peers (init.localStep w hw _)
      (init.step w hw d _ enough) away (visibleRealm safe.1) (accessOk_sound closed.2.1)
      (by constructor <;> simp [linkState]) closed.1 ?_
    intro u mem
    obtain ⟨inside,roots,supported⟩ := closed.2.2 u mem
    exact (frameOutside safe.1 inside roots supported safe.2 n w).2⟩
  -- A host-dependent declaration may have no proof world at the probe.
  -- Check the successor directly before saving its frame.
  if next : step.next.region = 0 then
    let ⟨access⟩ ← visibleAccess? step.next proposal.visible
    return ⟨step,proposal.visible,next,access,closed.2.2⟩
  none

@[expose] def Advances.across {ps s peers row} (h : Advances ps s peers row) : Across ps s peers row :=
  ⟨h.ticks, h.next, fun w _ => h.run w, by
    intro w hw d n enough
    have move := h.rows w hw d n enough
    rw [cons _ row, M.bind_apply, h.run w d n enough] at move
    exact move⟩

/-- A delayed action stays in the residual word. A later action can
advance only if it commutes with the entire word at the reached state. A
caller that has already compared footprints with its own envelope passes
`tryAllocation := false`. -/
def commute? (work : Prepared p q) (ps : List HostPromise)
    (s : State World.probe) (pending : List LinkedUnit) (row : LinkedUnit)
    (scopes : Thunk (Option (PeerRoots pending)) := Thunk.mk fun _ => PeerRoots.ofList? pending)
    (tryAllocation := true)
    (declaration : Thunk (Option (MachineCollection.Declaration ps s row)) :=
      Thunk.mk fun _ => declaration? work ps s row) :
    Option (Across ps s pending row) := do
  if tryAllocation then
    if let some h := summarized? ps s pending row scopes then return h.across
  let single : (xs : List LinkedUnit) → Option (Across ps s xs row)
    | [call] => acrossCall? ps call s row (Thunk.mk fun _ =>
        let ⟨kept,admit⟩ := HostPromise.withoutReads (writesBefore work ps row) ps
        ⟨HostPromise.intrinsics kept,fun w hw => HostPromise.intrinsics_worlds (admit w hw)⟩) tryAllocation
    | _ => none
  if let some a := single pending then return a
  let envelope := (← scopes.get).propose s
  if let some init := declaration.get then
    if let some ⟨h,_⟩ := localWindow? init envelope then return h
  -- A single peer already used the same frame in acrossCall?.
  guard (tryAllocation && pending.length != 1)
  return (← spread? ps s pending row (Thunk.mk fun _ => some envelope)).1.across

end Debundle.Checker.HostRotation
end
