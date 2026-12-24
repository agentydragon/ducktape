module

public import Checker.Host.Crossing
public import Checker.Machine.EnumDeclaration
import Checker.Host.Completion

public section

namespace Debundle.Checker.HostRotation

open CoreJS CoreJS.LinkedBehavior CoreJS.LinkedBehavior.JobObservation
open CoreJS.Machine.Suspending OrderedMachine MachineFamily

variable {w : World} {p q : Program} {a b : Res w Unit}

open RecordRotation

/-- The setup stays before the pivot on the candidate side. Move the
pivot to the front on both sides of the proof, checking even the shared
prefix for references and propagating any stop there. -/
theorem insertion {s t : State w} {first : LinkedUnit} {n : Nat} (pre peers : List LinkedUnit)
    (late : SameAt (Machine.runUnits (n+2) (pre ++ peers ++ [first]) s)
      (Machine.runUnits (n+2) (pre ++ peers) t))
    (early : SameAt (Machine.runUnits (n+2) (pre ++ [first]) s) (Machine.runUnits (n+2) pre t)) :
    SameAt (Machine.runUnits (n+2) (pre ++ peers ++ [first]) s)
      (Machine.runUnits (n+2) (pre ++ first :: peers) s) := by
  apply late.trans
  have run := early.bind (fun _ => Machine.runUnits (n+2) peers)
  change SameAt ((Machine.runUnits (n+2) (pre ++ [first]) >>= fun _ => Machine.runUnits (n+2) peers) s)
    ((Machine.runUnits (n+2) pre >>= fun _ => Machine.runUnits (n+2) peers) t) at run
  rw [← MachineExchange.append, ← MachineExchange.append] at run
  rw [List.append_assoc, List.singleton_append] at run
  exact ⟨fun _ => (run.normal _).symm, fun _ _ => (run.visible _ _).symm⟩

open MachinePrivateReset MachineEnumDeclaration in
/-- An enum can cross several calls. Track the uninitialized var and
the absence of each inherited descriptor separately on every return. -/
private def enumWindow? (ready : State World.probe) (ps : List HostPromise) (peers : List LinkedUnit)
    (site : OrdinaryEnum.Site) :
    Option (Rotation ps ready (peers ++ [site.unit]) (site.unit :: peers)) := do
  let ⟨rows⟩ ← site.rows? ready
  let ⟨roots⟩ ← site.roots? ready
  let .isTrue ok := (inferInstance : Decidable (accessOk ready [] (outsideRegion (site.id+1)) ∧
    ready.region = 0 ∧ peers.all (safe (site.id+1)) ∧
    site.body.keys.all (fun key => ps.contains (.objectPrototypeOwnAbsent key)))) | none
  return ⟨site.body.cost+24,⟨by
    intro w hw d n enough
    let init := linkState w d ready
    let H := fun z : State w => site.LinkedRows z ∧ site.roots z
    have start : H init := by
      obtain ⟨obj,found,more⟩ := roots
      exact ⟨⟨rows.heap,rows.cells,rows.undef⟩,obj,found,more⟩
    have same (z : State w) (h : H z) :
        CoreJS.inRegion site.unit.id (action site) z = step (n+2) site.unit z := by
      let r := {z with region := site.id+1}
      have ctx : site.LinkedRows r := ⟨h.1.heap,h.1.cells,h.1.undef⟩
      have eq := MachineEnumDeclaration.reduce site r rfl ctx h.2 (n+2) enough
      unfold step
      rw [CoreJS.inRegion_result, CoreJS.inRegion_result]
      change Machine.execStmt _ _ _ {z with region := site.unit.id+1} = _ at eq
      rw [eq]
      rfl
    obtain ⟨t,done⟩ := completes site {init with region := site.id+1} rfl
      ⟨rows.heap,rows.cells,rows.undef⟩
    have run : step (n+2) site.unit init = .ok .normal {t with region := 0} := by
      rw [← same init start,CoreJS.inRegion_result]
      change action site {init with region := site.unit.id+1} = _ at done
      rw [done]
    rw [cons _ site.unit,M.bind_apply]
    unfold init at run
    rw [run]
    refine replayWindow (G := fun _ => True) (H := H) peers (localAction site) run start same ?_
      ?_ (outsideRealm (Nat.succ_ne_zero _)) (accessOk_outsideRegion ok.1) (initial _ _ _ _) ok.2.1 ?_
    · intro u mem z f t closed before ran
      have safe := List.all_eq_true.mp ok.2.2.1 u mem
      have frame := statementFrame (w := w) (Nat.succ_ne_zero _) safe n
      have away := safe
      simp only [MachinePrivateReset.safe,Bool.and_eq_true,bne_iff_ne] at away
      have kept := frame.preserves _ (closed.withRegion (u.id+1)) ⟨away.1.1,trivial⟩
      refine ⟨?_,site.preserveKeys before.2 ?_⟩
      · obtain ⟨mid,done,rfl⟩ := inRegion_ok_state ran
        rw [done] at kept
        change Preserves (site.id+1) _ _ mid at kept
        refine ⟨kept.heap.symm ▸ before.1.heap,kept.cells.symm ▸ before.1.cells,?_⟩
        change mid.cellAt site.cell = _
        rw [← before.1.undef]
        simp only [State.cellAt,site.owned,kept.cells]
      intro key member absent
      have offered := hw (.objectPrototypeOwnAbsent key)
        (by simpa using List.all_eq_true.mp ok.2.2.2 key member)
      exact keptAbsent (Nat.succ_ne_zero _) closed safe n ran offered absent
    · exact ⟨by intro node h; cases node <;> first | exact h | exact h.1,fun _ _ h => h⟩
    intro u mem
    have safe := List.all_eq_true.mp ok.2.2.1 u mem
    refine ⟨?_,statementFrame (Nat.succ_ne_zero _) safe n⟩
    simp only [MachinePrivateReset.safe,Bool.and_eq_true,bne_iff_ne] at safe
    exact ⟨safe.1.1,trivial⟩⟩⟩

/-- Cross the peers with and without the shared prefix, which may stop. -/
private def insert? {ps : List HostPromise} {s : State World.probe} {row : LinkedUnit}
    (cross : ∀ peers, Option (Across ps s peers row)) (pre peers : List LinkedUnit) :
    Option (Rotation ps s (pre ++ (peers ++ [row])) (pre ++ row :: peers)) := do
  let late ← cross (pre ++ peers)
  let early ← cross pre
  let ⟨same⟩ ← StateMatch.probe early.next late.next
  return ⟨max late.ticks early.ticks,⟨by
    intro w hw d n enough
    have a := late.move w hw d n (by omega)
    have b := early.move w hw d n (by omega)
    rw [same] at b
    rw [← List.append_assoc]
    exact insertion pre peers a b⟩⟩

/-- A supplier independent of the prefix can itself be discharged first,
so the rows after it are compared in the state it leaves. -/
private def supplied? {ps : List HostPromise} {ready : State World.probe} {owner : LinkedUnit}
    (init : MachineCollection.Declaration ps ready owner) (pre : List LinkedUnit) {xs ys : List LinkedUnit}
    (rest : Rotation ps init.next (pre ++ xs) (pre ++ ys)) :
    Option (Rotation ps ready (pre ++ owner :: xs) (pre ++ owner :: ys)) := do
  let .isTrue base := (inferInstance : Decidable (accessOk ready [] (outsideRegion (owner.id+1)) ∧
    ready.region = 0 ∧ pre.all (MachinePrivateReset.safe (owner.id+1)))) | none
  let ⟨cost,⟨run⟩⟩ := rest
  return ⟨max init.ticks cost,⟨by
    intro w hw d n enough
    have moved := window (first := owner) (n := n) pre (init.localStep w hw _) (init.step w hw d (n+2) (by omega))
      (accessOk_outsideRegion base.1) (by constructor <;> simp [linkState]) base.2.1 base.2.2
    have step := run w hw d n (by omega)
    rw [MachineExchange.append _ pre, MachineExchange.append _ pre] at step
    rw [List.append_cons pre owner xs, List.append_cons pre owner ys,
      MachineExchange.append _ (pre ++ [owner]), MachineExchange.append _ (pre ++ [owner])]
    exact (moved.bind fun _ => Machine.runUnits (n+2) xs).trans
      (step.trans (moved.bind fun _ => Machine.runUnits (n+2) ys).symm)⟩⟩

/-- Check a single class and its alias without assuming any host facts. -/
def classAlias? (ready : State World.probe) (pre : List LinkedUnit) (owner call save : LinkedUnit) :
    Option (Rotation [] ready (pre ++ [owner,call,save]) (pre ++ [owner,save,call])) := do
  let init ← class? [] ready owner
  supplied? init pre (← insert? (fun peers => (summarized? [] init.next peers save).map (·.across)) pre [call])

/-- Only the last supplier before the peers can supply the bindings a row reads. -/
private def suppliedReads? (work : Prepared p q) (ps : List HostPromise) (ready : State World.probe)
    (pre peers : List LinkedUnit) (row : LinkedUnit) :
    Option (Rotation ps ready (pre ++ (peers ++ [row])) (pre ++ row :: peers)) :=
  match split : pre.reverse with
  | [] => none
  | owner :: rev => do
    let init ← declaration? work ps ready owner
    let h ← supplied? init rev.reverse
      (← insert? (fun peers => (summarized? ps init.next peers row).map (·.across)) rev.reverse peers)
    return by
      have same := congrArg List.reverse split
      simp only [List.reverse_reverse, List.reverse_cons] at same
      rw [same, List.append_assoc, List.append_assoc]
      exact h

/-- A single retained action crosses the entire intervening word.
The prefix is part of the obligation even when it can stop. -/
def frameLaw? (work : Prepared p q) (ps : List HostPromise) (ready : State World.probe)
    (pre peers : List LinkedUnit) (row : LinkedUnit) :
    Option (Rotation ps ready (pre ++ (peers ++ [row])) (pre ++ row :: peers)) := do
  if let some ⟨site,eq⟩ := OrdinaryEnum.site? row then
    let ⟨k,⟨late⟩⟩ ← enumWindow? ready ps (pre ++ peers) site
    let ⟨j,⟨early⟩⟩ ← enumWindow? ready ps pre site
    return ⟨max k j,⟨by
      intro w hw d n enough
      have a := late w hw d n (by omega)
      have b := (early w hw d n (by omega)).append peers
      rw [← eq]
      simp only [List.append_assoc,List.cons_append,List.nil_append] at a b
      exact a.trans b.symm⟩⟩
  match hit : peers with
  | [call] =>
    if let some law := computed? ready ps pre call row then
      return by rw [hit]; exact law
  | _ => pure ()
  -- An opaque prefix need not terminate. In that case check the same
  -- operation on each side of this crossing against its complete frame.
  if let some law := insert? (fun peers => commute? work ps ready peers row) pre peers then return law
  if let some law := suppliedReads? work ps ready pre peers row then return law
  -- A frame certified at this step also proves normal completion of
  -- its supplier. Retain that evidence for every subsequent read.
  let laws := completionLaws ps
  let setupLaws := { laws with check := fun s u => do
    if let some h := laws.check s u then return h
    let h ← commute? work ps s peers u
    return ⟨h.ticks,h.next,h.run⟩ }
  let front := setupLaws.scan ready pre
  let .isTrue done := (inferInstance : Decidable (front.rest = [])) | none
  have reached : front.done = pre := by simpa only [done,List.append_nil] using front.split.symm
  let setup := cast (congrArg (Completed ps ready) reached) front.budget
  let h ← commute? work ps setup.next peers row
  return ⟨max setup.threshold h.ticks,⟨by
    intro w hw d n enough
    rw [MachineExchange.append _ pre, MachineExchange.append _ pre]
    have init := setup.run w hw d n (by omega)
    have ran := h.run w hw d n (by omega)
    simp only [M.bind_apply, init, cons _ row, ran]
    exact h.move w hw d n (by omega)⟩⟩

end Debundle.Checker.HostRotation
end
