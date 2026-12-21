module

public import Operations.Host.Crossing
public import Operations.Machine.EnumDeclaration

public section

namespace EsmSplit.Approaches.Operations.HostRotation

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
      ?_ (accessOk_outsideRegion ok.1) (initial _ _ _ _) ok.2.1 ?_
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

/-- Check the read of a live alias in the actual input state. The
binding can come from any previously completed statement. -/
private def aliasAt? (ps : List HostPromise) (s : State World.probe) (pre : List LinkedUnit) :
    (call save : LinkedUnit) → Option (Rotation ps s (pre ++ [call,save]) (pre ++ [save,call]))
  | (j,.expr (.call (.var fn) (.var x :: tail)),env), (i,.decl .var name (.var y),other) => do
    let row ← argumentAlias? (i+1) other name y
    let some a := env.vars.lookup fn | none
    let ⟨args⟩ ← MachineScope.Args.check tail
    let allowed := readArgumentAllowed (i+1) row.source
    let .isTrue ok := (inferInstance : Decidable (env.vars.lookup fn = some a ∧
      allowed (.cell a) ∧ env.vars.lookup x = some row.source ∧
      (env.capture (freeExprs tail)).nodes.all allowed ∧ row.source.region ≠ i+1 ∧
      j+1 ≠ i+1 ∧ j+1 ≠ row.source.region ∧ pre.all (unrelated (i+1) row.source))) | none
    match cell : s.cellAt row.source with
    | some ⟨some v, flag⟩ =>
      let .isTrue reached := (inferInstance : Decidable (s.region = 0 ∧ accessOk s [] allowed ∧
        writableAt s row.dest ∧ v.nodes.all allowed)) | none
      return ⟨8,⟨by
        intro w hw d n enough
        rw [MachineExchange.append _ pre, MachineExchange.append _ pre, M.bind_apply, M.bind_apply]
        cases ran : Machine.runUnits (n+2) pre (linkState w d s) with
        | ok result t =>
          cases result
          obtain ⟨found,fa,receiver,scope,outside,ne,otherRegion,okPre⟩ := ok
          obtain ⟨zero,access,writable,safe⟩ := reached
          obtain ⟨graph,roots,root,same⟩ := beforeAlias (s := linkState w d s) (Nat.succ_ne_zero _) okPre
            (accessOk_sound access) (by constructor <;> simp [linkState]) zero ran
          have live := Machine.runUnits_preservesWritable ran (a := row.dest) (writable_of_writableAt writable)
          obtain ⟨k,rfl⟩ : ∃ k, n = k+6 := ⟨n-6,by omega⟩
          exact firstArgument (j := j) row outside live (same.trans cell) rfl
            (List.all_eq_true.mp safe) graph roots root ⟨ne,otherRegion⟩ found fa receiver args
            (List.all_eq_true.mp scope) k
        | _ => exact .refl _⟩⟩
    | _ => none
  | _,_ => none

/-- A supplier independent of the prefix can itself be discharged first. -/
private def aliasCall? (ps : List HostPromise) (ready : State World.probe) (pre : List LinkedUnit)
    (owner : LinkedUnit) (init : MachineCollection.Declaration ps ready owner) (call save : LinkedUnit) :
    Option (Rotation ps ready (pre ++ [owner,call,save]) (pre ++ [owner,save,call])) := do
  let .isTrue base := (inferInstance : Decidable (accessOk ready [] (outsideRegion (owner.id+1)) ∧
    ready.region = 0 ∧ pre.all (MachinePrivateReset.safe (owner.id+1)))) | none
  let ⟨cost,⟨run⟩⟩ ← aliasAt? ps init.next pre call save
  return ⟨max init.ticks cost,⟨by
    intro w hw d n enough
    have stepOwner := init.step w hw d (n+2) (by omega)
    have moved := window (first := owner) (n := n) pre (init.localStep w hw _) stepOwner
      (accessOk_outsideRegion base.1) (by constructor <;> simp [linkState]) base.2.1 base.2.2
    have l := moved.bind (fun _ => Machine.runUnits (n+2) [call,save])
    have r := moved.bind (fun _ => Machine.runUnits (n+2) [save,call])
    rw [show pre ++ [owner,call,save] = (pre ++ [owner]) ++ [call,save] by simp,
      show pre ++ [owner,save,call] = (pre ++ [owner]) ++ [save,call] by simp,
      MachineExchange.append _ (pre ++ [owner]),MachineExchange.append _ (pre ++ [owner])]
    have step := run w hw d n (by omega)
    rw [MachineExchange.append _ pre, MachineExchange.append _ pre] at step
    exact l.trans (step.trans r.symm)⟩⟩

/-- Check a single class and its alias without assuming any host facts. -/
def classAlias? (ready : State World.probe) (pre : List LinkedUnit) (owner call save : LinkedUnit) :
    Option (Rotation [] ready (pre ++ [owner,call,save]) (pre ++ [owner,save,call])) := do
  let init ← class? [] ready owner
  aliasCall? [] ready pre owner init call save

/-- Only the last supplier before a single crossed call can supply an alias. -/
private def argumentWindow? (work : Prepared p q) (ps : List HostPromise) (ready : State World.probe)
    (pre : List LinkedUnit) (call save : LinkedUnit) :
    Option (Rotation ps ready (pre ++ [call,save]) (pre ++ [save,call])) := do
  guard (save.stmt matches .decl .var _ (.var _))
  if let some proof := aliasAt? ps ready pre call save then return proof
  match split : pre.reverse with
  | [] => none
  | owner :: rev =>
    let init ← declaration? work ps ready owner
    let h ← aliasCall? ps ready rev.reverse owner init call save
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
    if let some law := argumentWindow? work ps ready pre call row <|> computed? ready ps pre call row then
      return by rw [hit]; exact law
  | _ => pure ()
  -- An opaque prefix need not terminate. In that case check the same
  -- operation on each side of this crossing against its complete frame.
  if let some late := commute? work ps ready (pre ++ peers) row then
    if let some early := commute? work ps ready pre row then
      if let some ⟨same⟩ := StateMatch.probe early.next late.next then
        return ⟨max late.ticks early.ticks,⟨by
          intro w hw d n enough
          have a := late.move w hw d n (by omega)
          have b := early.move w hw d n (by omega)
          rw [same] at b
          rw [← List.append_assoc]
          exact insertion pre peers a b⟩⟩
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

end EsmSplit.Approaches.Operations.HostRotation
end
