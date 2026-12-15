module

public import Operations.MachineFamily
public import EsmSplit.CoreJS.MachineShared

@[expose] public section

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.LinkedBehavior OrderedMachine

variable {w : World} {p q : Program} {d : Display} {fuel : Nat} {ps : List HostPromise}

theorem sharedEnd (l : CheckedLink p w d) {r : Res w Unit}
    (hit : Machine.runUnits .shared fuel (unitsOf l.linked) l.ready = r) (nf : r ≠ .fuel) :
    Ends w d p r ∧ beforeJobs w d fuel p = r := by
  have both (mode : Bool) : Machine.runUnits mode fuel (unitsOf l.linked) l.ready = r := by
    rcases Machine.sharedUnits mode fuel (unitsOf l.linked) l.ready with h | h
    · exact False.elim (nf (hit.symm.trans h))
    · exact h.symm.trans hit
  refine ⟨?_, by simp only [beforeJobs, M.bind_apply, l.equation, both true]⟩
  have same : Machine.runProgram false w d fuel p = r := by
    simp only [Machine.runProgram, M.bind_apply, l.equation, both false]
  rcases Machine.runProgram_sound w d fuel p with h | ⟨k, hk⟩
  · exact False.elim (nf (same.symm.trans h))
  · exact ⟨k, (hk k (Nat.le_refl _)).trans same, nf⟩

/-- Both schedules ran only common steps. Their existing preservation
proof therefore identifies the entire state entering the FIFO drain. -/
theorem sharedStartup {strength : Strength}
    (holds : strength.Holds (HostPromise.Worlds ps) p q) (hw : HostPromise.Worlds ps w)
    (l : CheckedLink p w d) (r : CheckedLink q w d) {s t : State w}
    (left : Machine.runUnits .shared fuel (unitsOf l.linked) l.ready = .ok () s)
    (right : Machine.runUnits .shared fuel (unitsOf r.linked) r.ready = .ok () t) :
    Machine.runProgram true w d fuel p = Machine.runProgram true w d fuel q := by
  obtain ⟨hn, hl⟩ := sharedEnd l left (by simp)
  obtain ⟨hm, hr⟩ := sharedEnd r right (by simp)
  have same := ((holds.preserves.1 w hw d s).mp hn).unique hm
  exact MachineCheckpoint.transfer (hl.trans (same.trans hr.symm))

/-- A reached-state script can mix literal, alias and constant-call exchanges.
Check the links in the probe world, then establish each conditional pair at
the end of its current prefix in the selected world and display. -/
def reachedFrom (pair : CheckedProbePair p q) (l : CheckedLink p w d) (r : CheckedLink q w d)
    (n : Nat) :
    Option (PLift (Machine.runUnits true (n+8) (unitsOf l.linked) l.ready =
      Machine.runUnits true (n+8) (unitsOf r.linked) r.ready)) := do
  let ⟨readySame⟩ ← StateMatch.probe pair.before.ready pair.after.ready
  let .isTrue root := (inferInstance : Decidable (pair.before.ready.region = 0)) | none
  let us := active pair.before
  let vs := active pair.after
  let initial := linkState w d pair.before.ready
  let ⟨runs⟩ ← MachineExchange.checkSchedule? us vs n initial
  have rootBefore : initial.region = 0 := root
  return ⟨by
    rw [unique l (pair.before.forWorld w d), unique r (pair.after.forWorld w d)]
    simp only [CheckedLink.forWorld, ← readySame]
    rw [filter_inert (n+6) (unitsOf pair.before.linked) initial rootBefore,
      filter_inert (n+6) (unitsOf pair.after.linked) initial rootBefore]
    exact runs⟩

def reachedTransferUnits? (l : CheckedLink p w d) (r : CheckedLink q w d)
    (n : Nat) :
    Option (PLift (Machine.runUnits true (n+8) (unitsOf l.linked) l.ready =
      Machine.runUnits true (n+8) (unitsOf r.linked) r.ready)) := do
  reachedFrom (← (checkProbePair p q).toOption) l r n

/-- Try a world-independent rule through the last reordered unit first.
Conditional reads and calls instead need the state reached in this world. -/
def transferUnits (ps : List HostPromise) (l : CheckedLink p w d)
    (r : CheckedLink q w d) (n : Nat) :
    Option (PLift (Machine.runUnits true (n+8) (unitsOf l.linked) l.ready =
      Machine.runUnits true (n+8) (unitsOf r.linked) r.ready)) := do
  let us := active l
  let vs := active r
  let count := MachineFamily.exchangeCount us vs
  if count == 0 then
    let checked ← (checkMoveSchedule ps p q).toOption
    let .isTrue ok := (inferInstance : Decidable (compatible (active l) (active r) = true)) | none
    return ⟨beforeDrain checked.orderedLinks l r ok n⟩
  else
    let pair ← (checkProbePair p q).toOption
    if let .ok ⟨checked⟩ := MachineFamily.schedule pair count then
      if let .ok ⟨prefixRuns⟩ := SuspendExchange.checkPrefix pair.before.ready n
          ((active pair.before).take count) ((active pair.after).take count) then
        return ⟨by
          have same := checked.before prefixRuns w d
          simpa only [beforeJobs, M.bind_apply, l.equation, r.equation] using same⟩
    reachedFrom pair l r n

def scheduleBefore? (ps : List HostPromise) (l : CheckedLink p w d) (r : CheckedLink q w d)
    (n : Nat) : Option (PLift (beforeJobs w d (n+8) p = beforeJobs w d (n+8) q)) := do
  let ⟨same⟩ ← transferUnits ps l r n
  return ⟨by simp only [beforeJobs, M.bind_apply, l.equation, r.equation, same]⟩

/-- Both consumers first try the schedule proof. Otherwise require that
both executions stayed in the shared fragment and identify their synchronous
endings using the supplied preservation guarantee. -/
def beforeTransfer (ps : List HostPromise) (l : CheckedLink p w d) (r : CheckedLink q w d)
    (n : Nat) (agree : ∀ a b, Ends w d p a → Ends w d q b → Except String (PLift (a = b))) :
    Except String (PLift (beforeJobs w d (n+8) p = beforeJobs w d (n+8) q)) := do
  if let some proof := scheduleBefore? ps l r n then return proof
  let left := Machine.runUnits .shared (n+8) (unitsOf l.linked) l.ready
  if a : left matches .fuel then throw "source leaves the shared machine fragment"
  else
    let right := Machine.runUnits .shared (n+8) (unitsOf r.linked) r.ready
    if b : right matches .fuel then throw "candidate leaves the shared machine fragment"
    else
      have nl : left ≠ .fuel := fun e => a (by rw [e])
      have nr : right ≠ .fuel := fun e => b (by rw [e])
      have hl := sharedEnd (fuel := n+8) l rfl nl
      have hr := sharedEnd (fuel := n+8) r rfl nr
      let ⟨same⟩ ← agree left right hl.1 hr.1
      return ⟨hl.2.trans (same.trans hr.2.symm)⟩

/-- An all-outcomes certificate also covers synchronous throws and stops. -/
def checkBeforeJobs (holds : Strength.Holds .allOutcomes (HostPromise.Worlds ps) p q)
    (hw : HostPromise.Worlds ps w) (l : CheckedLink p w d) (r : CheckedLink q w d) (n : Nat) :
    Except String (PLift (beforeJobs w d (n+8) p = beforeJobs w d (n+8) q)) :=
  beforeTransfer ps l r n fun left _ hl hr => .ok ⟨by
    have transferred : Ends w d q left := by
      obtain ⟨k, hit, nf⟩ := hl
      exact ⟨k, (holds w hw d k).symm.trans hit, nf⟩
    exact transferred.unique hr⟩

def transferSchedule (ps : List HostPromise) (l : CheckedLink p w d)
    (r : CheckedLink q w d) (n : Nat) :
    Option (PLift (Machine.runProgram true w d (n+8) p = Machine.runProgram true w d (n+8) q)) := do
  let ⟨same⟩ ← scheduleBefore? ps l r n
  return ⟨MachineCheckpoint.transfer same⟩

/-- Weaker preservation only needs the normal synchronous branch for
startup. A schedule proof can also relate two incomplete executions. -/
def checkMachineTransfer {strength : Strength}
    (holds : strength.Holds (HostPromise.Worlds ps) p q) (hw : HostPromise.Worlds ps w)
    (l : CheckedLink p w d) (r : CheckedLink q w d) (n : Nat) :
    Except String (PLift (Machine.runProgram true w d (n+8) p = Machine.runProgram true w d (n+8) q)) := do
  let ⟨same⟩ ← (beforeTransfer ps l r n fun
    | .ok () s, .ok () _, hl, hr => .ok ⟨((holds.preserves.1 w hw d s).mp hl).unique hr⟩
    | .ok .., _, _, _ => .error "candidate leaves the shared machine fragment"
    | _, _, _, _ => .error "source leaves the shared machine fragment").mapError ("cannot transfer startup: " ++ ·)
  return ⟨MachineCheckpoint.transfer same⟩

/-- Transfer the completed reference run to the actual installed candidate.
The schedule proof alone does not establish equality after suspension. -/
def checkStartup {strength : Strength}
    (completed : StartupCompletes ps p d w referenceFuel)
    (holds : strength.Holds (HostPromise.Worlds ps) p q)
    (exactLevel : strength = .allOutcomes) :
    Except String (PLift (MatchedStartup ps p q d)) := do
  let l := (← checkLink p).forWorld w d
  let r := (← checkLink q).forWorld w d
  let ⟨same⟩ ← (checkBeforeJobs (exactLevel ▸ holds) completed.1 l r (referenceFuel - 8)).mapError
    ("cannot transfer startup: " ++ ·)
  return ⟨completed.transfer (MachineCheckpoint.transfer same)⟩

/-- Check a supplied admitted world, including the jobs it schedules. -/
def checkWorldStartup {strength : Strength} (d : Display)
    (holds : strength.Holds (HostPromise.Worlds ps) p q)
    (hw : HostPromise.Worlds ps w) :
    Except String (PLift (MatchedStartup ps p q d)) := do
  let l := (← checkLink p).forWorld w d
  let r := (← checkLink q).forWorld w d
  let ⟨same⟩ ← checkMachineTransfer holds hw l r (referenceFuel - 8)
  match hit : Machine.runProgram true w d referenceFuel p with
  | .ok () final =>
    have completed : StartupCompletes ps p d w referenceFuel := ⟨hw, final, hit⟩
    return ⟨completed.transfer same⟩
  | _ => throw "machine startup did not complete normally"

end EsmSplit.Approaches.Operations

end
