module

public import Operations.SuspendExchange
public import EsmSplit.CoreJS.MachineShared

@[expose] public section

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.LinkedBehavior OrderedMachine

variable {w : World} {p q : Program} {d : Display} {fuel : Nat} {ps : List HostPromise}

private theorem sharedEnd (l : CheckedLink p w d) {r : Res w Unit}
    (hit : Machine.runUnits .shared fuel (unitsOf l.linked) l.ready = r) (nf : r ≠ .fuel) :
    Ends w d p r ∧ Machine.runUnits true fuel (unitsOf l.linked) l.ready = r := by
  have both (mode : Bool) : Machine.runUnits mode fuel (unitsOf l.linked) l.ready = r := by
    rcases Machine.sharedUnits mode fuel (unitsOf l.linked) l.ready with h | h
    · exact False.elim (nf (hit.symm.trans h))
    · exact h.symm.trans hit
  refine ⟨?_, both true⟩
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
  have eq : s = t := (Res.ok.inj same).2
  simp only [Machine.runProgram, M.bind_apply, l.equation, r.equation, hl, hr, eq]

/-- A reached-state exchange is a fallback for a single adjacent alias/literal
swap when the universal static rule cannot apply. It checks the original and
candidate links in the probe world, then runs only the common prefix from the
actual linked start in this world and display. -/
def reachedTransferUnits? (l : CheckedLink p w d) (r : CheckedLink q w d)
    (n : Nat) :
    Option (PLift (Machine.runUnits true (n+8) (unitsOf l.linked) l.ready =
      Machine.runUnits true (n+8) (unitsOf r.linked) r.ready)) := do
  let pair ← (checkProbePair p q).toOption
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

/-- Try a world-independent rule through the last reordered unit first.
A conditional alias exchange instead needs the state reached in this world. -/
def transferUnits (ps : List HostPromise) (l : CheckedLink p w d)
    (r : CheckedLink q w d) (n : Nat) :
    Option (PLift (Machine.runUnits true (n+8) (unitsOf l.linked) l.ready =
      Machine.runUnits true (n+8) (unitsOf r.linked) r.ready)) := do
  let us := active l
  let vs := active r
  let count := (us.zip vs).zipIdx.foldl (fun k ((a,b),i) => if a.id == b.id then k else i+1) 0
  if count == 0 then
    let checked ← (checkMoveSchedule ps p q).toOption
    let .isTrue ok := (inferInstance : Decidable (compatible (active l) (active r) = true)) | none
    return ⟨beforeDrain checked.orderedLinks l r ok n⟩
  else
    if let some c := (SuspendExchange.check p q count n).toOption then
      return ⟨by
        have hit := c.beforeDrain w d
        unfold SuspendExchange.startup at hit
        rw [unique l (c.pair.before.forWorld w d), unique r (c.pair.after.forWorld w d)]
        exact hit⟩
    else
      reachedTransferUnits? l r n

/-- Agreement after draining does not imply agreement at the point where a
job can first be observed. Prove the stronger statement on linked units.
For a shared prefix, the old all-outcomes certificate covers throws too. -/
def checkBeforeJobs (holds : Strength.Holds .allOutcomes (HostPromise.Worlds ps) p q)
    (hw : HostPromise.Worlds ps w) (l : CheckedLink p w d) (r : CheckedLink q w d) (n : Nat) :
    Except String (PLift (beforeJobs w d (n+8) p = beforeJobs w d (n+8) q)) := do
  if let some ⟨same⟩ := transferUnits ps l r n then
    return ⟨by simp only [beforeJobs, M.bind_apply, l.equation, r.equation, same]⟩
  let left := Machine.runUnits .shared (n+8) (unitsOf l.linked) l.ready
  let right := Machine.runUnits .shared (n+8) (unitsOf r.linked) r.ready
  if a : left matches .fuel then throw "source leaves the shared machine fragment"
  else if b : right matches .fuel then throw "candidate leaves the shared machine fragment"
  else return ⟨by
    have nl : left ≠ .fuel := fun e => a (by rw [e])
    have nr : right ≠ .fuel := fun e => b (by rw [e])
    obtain ⟨hl, eqL⟩ := sharedEnd (fuel := n+8) l rfl nl
    obtain ⟨hr, eqR⟩ := sharedEnd (fuel := n+8) r rfl nr
    have transferred : Ends w d q left := by
      obtain ⟨k, hit, nf⟩ := hl
      exact ⟨k, (holds w hw d k).symm.trans hit, nf⟩
    have same := transferred.unique hr
    simp only [beforeJobs, M.bind_apply, l.equation, r.equation, eqL, eqR]
    exact same⟩

def transferSchedule (ps : List HostPromise) (l : CheckedLink p w d)
    (r : CheckedLink q w d) (n : Nat) :
    Option (PLift (Machine.runProgram true w d (n+8) p = Machine.runProgram true w d (n+8) q)) := do
  let ⟨same⟩ ← transferUnits ps l r n
  return ⟨by simp only [Machine.runProgram, M.bind_apply, l.equation, r.equation, same]⟩

def checkMachineTransfer {strength : Strength}
    (holds : strength.Holds (HostPromise.Worlds ps) p q) (hw : HostPromise.Worlds ps w)
    (l : CheckedLink p w d) (r : CheckedLink q w d) (n : Nat) :
    Except String (PLift (Machine.runProgram true w d (n+8) p = Machine.runProgram true w d (n+8) q)) := do
  if let some proof := transferSchedule ps l r n then return proof
  match left : Machine.runUnits .shared (n+8) (unitsOf l.linked) l.ready with
  | .ok () _ =>
    match right : Machine.runUnits .shared (n+8) (unitsOf r.linked) r.ready with
    | .ok () _ => return ⟨sharedStartup holds hw l r left right⟩
    | _ => throw "cannot transfer startup: candidate leaves the shared machine fragment"
  | _ => throw "cannot transfer startup: source leaves the shared machine fragment"

/-- Transfer the completed reference run to the actual installed candidate.
The schedule proof alone does not establish equality after suspension. -/
def checkStartup {strength : Strength}
    (completed : StartupCompletes ps p d w referenceFuel)
    (holds : strength.Holds (HostPromise.Worlds ps) p q)
    (_exact : strength = .allOutcomes) :
    Except String (PLift (MatchedStartup ps p q d)) := do
  let l := (← checkLink p).forWorld w d
  let r := (← checkLink q).forWorld w d
  let ⟨same⟩ ← checkMachineTransfer holds completed.1 l r (referenceFuel - 8)
  return ⟨completed.transfer same⟩

/-- Check a supplied admitted world, including the jobs it schedules. -/
def checkWorldStartup {strength : Strength} (d : Display)
    (holds : strength.Holds (HostPromise.Worlds ps) p q)
    (hw : HostPromise.Worlds ps w) :
    Except String (PLift (MatchedStartup ps p q d)) := do
  let l := (← checkLink p).forWorld w d
  let r := (← checkLink q).forWorld w d
  let ⟨same⟩ ← checkMachineTransfer holds hw l r (referenceFuel - 8)
  match hit : Machine.runProgram true w d referenceFuel p with
  | .ok () final => return ⟨⟨w, referenceFuel, final, hw, hit, same.symm.trans hit⟩⟩
  | _ => throw "machine startup did not complete normally"

end EsmSplit.Approaches.Operations

end
