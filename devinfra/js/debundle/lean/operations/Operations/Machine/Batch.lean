module

public import Operations.RotationObservation

public section

namespace EsmSplit.Approaches.Operations.HostRotation

open CoreJS CoreJS.LinkedBehavior

variable {w : World} {ps : List HostPromise} {s : State World.probe}

theorem SameAt.append {n : Nat} {a b : List LinkedUnit} {start : State w}
    (h : SameAt (Machine.runUnits n a start) (Machine.runUnits n b start)) (tail : List LinkedUnit) :
    SameAt (Machine.runUnits n (a ++ tail) start) (Machine.runUnits n (b ++ tail) start) := by
  rw [MachineExchange.append, MachineExchange.append]
  exact h.bind _

private theorem safeUnits {us : List PreparedUnit} {r : Nat} (ok : us.all (unitEnvOk r))
    (scope : ∀ u ∈ us, MachineScope.supported u.unit.stmt) :
    (us.map PreparedUnit.unit).all (MachinePrivateReset.safe r) := by
  apply List.all_eq_true.mpr
  intro u hu
  have ⟨other,env⟩ := isolatedUnits_of_check ok u hu
  obtain ⟨v,hv,rfl⟩ := List.mem_map.mp hu
  simp only [MachinePrivateReset.safe, Bool.and_eq_true, bne_iff_ne, List.all_eq_true]
  exact ⟨⟨other, fun node mem => (outsideRegion_iff _ _).mpr (env node mem)⟩, scope v hv⟩

private theorem linkedAccess {r : Nat} (h : Access [] (Outside r) s) (d : Display) :
    Access [] (Outside r) (linkState w d s) := by
  apply h.transport (t := linkState w d s) h.handed
  intro src dst _ edge
  cases edge with
  | obj ho hn => exact .obj (by simpa [linkState, State.objAt] using ho) hn
  | cell hc hn => exact .cell (by simpa [linkState, State.cellAt] using hc) hn

/-- Advance a declaration over its peers. Verify even the shared prefix:
any earlier statement might have let a peer observe the binding. -/
theorem advance {row : LinkedUnit} (h : MachineCollection.Declaration ps s row)
    (root : s.region = 0) (outside : Access [] (Outside (row.id+1)) s)
    (pre peers : List PreparedUnit)
    (checks : (pre ++ peers).all (unitEnvOk (row.id+1)))
    (scope : ∀ u ∈ pre ++ peers, MachineScope.supported u.unit.stmt)
    (tail : List LinkedUnit) (hw : HostPromise.Worlds ps w) (d : Display) (n : Nat)
    (enough : h.ticks ≤ n+2) :
    let a := pre.map PreparedUnit.unit
    let b := peers.map PreparedUnit.unit
    SameAt (Machine.runUnits (n+2) (a ++ b ++ row :: tail) (linkState w d s))
      (Machine.runUnits (n+2) ((a ++ row :: b) ++ tail) (linkState w d s)) := by
  intro a b
  have all := safeUnits checks scope
  rw [List.map_append] at all
  have first := h.step w hw d (n+2) enough
  have loc := h.localStep w hw (n+2)
  have roots : CheckpointRoots (Outside (row.id+1)) (linkState w d s) := by
    constructor <;> simp [linkState]
  have late := window (n := n) (first := row) (a ++ b) loc first (linkedAccess outside d) roots root all
  have early := window (n := n) (first := row) a loc first (linkedAccess outside d) roots root
    (by simp only [List.all_append, Bool.and_eq_true] at all; exact all.1)
  have moved := (insertion a b late early).append tail
  rw [List.append_assoc (a ++ b),List.singleton_append] at moved
  exact moved

variable {p q : Program}

private abbrev units (us : List PreparedUnit) := us.map PreparedUnit.unit

private structure Result (ps : List HostPromise) (s : State World.probe) (start : List LinkedUnit) where
  final : List LinkedUnit
  ticks : Nat
  runs : ∀ w, HostPromise.Worlds ps w → ∀ d n, ticks ≤ n+2 →
    SameAt (Machine.runUnits (n+2) start (linkState w d s))
      (Machine.runUnits (n+2) final (linkState w d s))

private structure Move (ps : List HostPromise) (s : State World.probe) (pre peers : List PreparedUnit)
    (row : LinkedUnit) where
  ticks : Nat
  runs : ∀ w, HostPromise.Worlds ps w → ∀ d n, ticks ≤ n+2 → ∀ tail,
    SameAt (Machine.runUnits (n+2) (units pre ++ units peers ++ row :: tail) (linkState w d s))
      (Machine.runUnits (n+2) ((units pre ++ row :: units peers) ++ tail) (linkState w d s))

private def hiddenMove? (s : State World.probe) (root : s.region = 0)
    (pre peers : List PreparedUnit) (row : LinkedUnit) (h : MachineCollection.Declaration ps s row) :
    Option (Move ps s pre peers row) := do
  let hidden ← observerClosure? s (row.id+1)
  let .isTrue ok := (inferInstance : Decidable (0 ∉ hidden ∧ accessOk s [] (outsideMask hidden row) ∧
    (units pre ++ units peers).all (respects hidden row))) | none
  return ⟨h.ticks,by
    intro w hw d n enough tail
    have first := h.step w hw d (n+2) enough
    have loc := h.localStep w hw (n+2)
    have all := ok.2.2
    simp only [List.all_append,Bool.and_eq_true] at all
    have moved := (insertion (units pre) (units peers)
      (maskedWindow ok.1 _ loc first ok.2.1 ok.2.2 (by constructor <;> simp [linkState]) root)
      (maskedWindow ok.1 _ loc first ok.2.1 all.1 (by constructor <;> simp [linkState]) root)).append tail
    rw [List.append_assoc (units pre ++ units peers),List.singleton_append] at moved
    exact moved⟩

private def replay? (ps : List HostPromise) (s : State World.probe) (pre peers : List PreparedUnit)
    (row : LinkedUnit) (keep : Nat → Prop) [DecidablePred keep] :
    Option (Move ps s pre peers row) := do
  let plan ← MachineNestedArray.planOn? keep s row
  let a ← planWindow? ps s (units pre ++ units peers) row plan (by simp) (by simp)
  let b ← planWindow? ps s (units pre) row plan (by simp) (by simp)
  return ⟨max a.ticks b.ticks,by
    intro w hw d n enough tail
    have late := (a.rows w hw d n (by omega)).append tail
    have early := (b.rows w hw d n (by omega)).append (units peers ++ tail)
    simp only [List.append_assoc,List.cons_append,List.nil_append] at late early ⊢
    exact late.trans early.symm⟩

private def move? (work : MachineFamily.Prepared p q) (ps : List HostPromise)
    (s : State World.probe) (root : s.region = 0) (incoming : Thunk (Option (IncomingRegions s)))
    (pre peers : List PreparedUnit) (row : LinkedUnit)
    (scope : ∀ u ∈ pre ++ peers, MachineScope.supported u.unit.stmt) :
    Option (Move ps s pre peers row) := do
  if fixed : peers = [] then
    return ⟨0,by subst peers; simp [units,SameAt.refl]⟩
  if let some ⟨cost,⟨proof⟩⟩ := frameLaw? work ps s (units pre) (units peers) row then
    return ⟨cost,by
      intro w hw d n enough tail
      have h := (proof w hw d n enough).append tail
      simpa only [List.append_assoc,List.cons_append,List.nil_append] using h⟩
  let some h := declaration? work ps s row | replay? ps s pre peers row (· = row.id+1)
  let some ⟨outside⟩ := outsideAccess? s incoming (row.id+1) | hiddenMove? s root pre peers row h
  let .isTrue ok := (inferInstance : Decidable ((pre ++ peers).all (unitEnvOk (row.id+1)) = true)) | none
  return ⟨h.ticks,fun w hw d n enough tail => advance h root outside pre peers ok scope tail hw d n enough⟩

private abbrev Scoped (xs : List PreparedUnit) :=
  ∀ u ∈ xs, MachineScope.supported u.unit.stmt

private abbrev One (ps : List HostPromise) (s : State World.probe) :=
  (pre peers : List PreparedUnit) → (row : PreparedUnit) → Scoped (pre ++ peers ++ [row]) →
    Option (Move ps s pre peers row.unit)

private structure GroupMove (ps : List HostPromise) (s : State World.probe)
    (pre peers group : List PreparedUnit) where
  ticks : Nat
  runs : ∀ w, HostPromise.Worlds ps w → ∀ d n, ticks ≤ n+2 → ∀ tail,
    SameAt (Machine.runUnits (n+2) (units pre ++ units peers ++ units group ++ tail) (linkState w d s))
      (Machine.runUnits (n+2) (units pre ++ units group ++ units peers ++ tail) (linkState w d s))

private def groupMove? (check : One ps s) (pre peers : List PreparedUnit) :
    (group : List PreparedUnit) → Scoped (pre ++ peers ++ group) →
      Option (GroupMove ps s pre peers group)
  | [], _ => some ⟨0,by simp [units,SameAt.refl]⟩
  | u :: us, scope => do
    let a ← check pre peers u (by
      intro v hv
      apply scope
      simp only [List.mem_append,List.mem_cons,List.not_mem_nil,or_false] at hv ⊢
      grind only)
    let b ← groupMove? check (pre ++ [u]) peers us (by
      intro v hv
      apply scope
      simp only [List.mem_append,List.mem_cons,List.not_mem_nil,or_false] at hv ⊢
      grind only)
    return ⟨max a.ticks b.ticks,by
      intro w hw d n enough tail
      have first := a.runs w hw d n (by omega) (units us ++ tail)
      have next := b.runs w hw d n (by omega) tail
      simp only [units,List.map_append,List.map_cons,List.map_nil,List.append_assoc,
        List.cons_append,List.nil_append] at first next ⊢
      exact first.trans next⟩

private def withInputs? (check : One ps s) (left inputs right peers : List PreparedUnit)
    (row : PreparedUnit) (scope : Scoped ((left ++ inputs ++ right) ++ peers ++ [row])) :
    Option (Move ps s (left ++ inputs ++ right) peers row.unit) := do
  let move ← groupMove? check [] left inputs (by
    intro v hv
    apply scope
    simp only [List.nil_append,List.mem_append,List.mem_cons,List.not_mem_nil,or_false] at hv ⊢
    grind only)
  let start ← complete? ps s (units inputs)
  let keep := fun r => r = row.unit.id+1 ∨ r ∈ inputs.map (fun i => i.unit.id+1)
  let swap ← replay? ps start.next (left ++ right) peers row.unit keep <|> (do
    let hidden ← observerClosure? start.next (row.unit.id+1)
    guard (!hidden.isEmpty)
    replay? ps start.next (left ++ right) peers row.unit (fun r => keep r ∨ r ∈ hidden))
  return ⟨max move.ticks (max start.threshold swap.ticks),by
    intro w hw d n enough tail
    have a := move.runs w hw d n (by omega) (units right ++ units peers ++ row.unit :: tail)
    have b := swap.runs w hw d n (by omega) tail
    have c := move.runs w hw d n (by omega) (units right ++ row.unit :: (units peers ++ tail))
    have ran := start.run w hw d n (by omega)
    simp only [units,List.map_append,List.map_nil,List.append_assoc,List.nil_append,List.cons_append] at a b c ran ⊢
    refine a.trans (SameAt.trans ?_ c.symm)
    conv => lhs; rw [MachineExchange.append]
    conv => rhs; rw [MachineExchange.append]
    simp only [M.bind_apply,ran]
    exact b⟩

/-- Only project a consecutive run of earlier declarations. Neither
the free names nor their inferred owners are evidence. -/
private def inputs? (check : One ps s) : One ps s := fun pre peers row scope => do
  let .decl .. := row.unit.stmt | none
  let ids := (row.nodes.get.map (·.addr.region)).filter (· != row.unit.id+1)
  guard (!ids.isEmpty)
  let input := fun u : PreparedUnit => ids.contains (u.unit.id+1)
  let left := pre.takeWhile (!input ·)
  let rest := pre.dropWhile (!input ·)
  let inputs := rest.takeWhile input
  guard (!inputs.isEmpty)
  let right := rest.dropWhile input
  have eq : pre = left ++ inputs ++ right := by
    rw [List.append_assoc,List.takeWhile_append_dropWhile]
    exact (List.takeWhile_append_dropWhile (p := fun x => !input x) (l := pre)).symm
  let h ← withInputs? check left inputs right peers row (by rw [eq] at scope; exact scope)
  return (by rw [eq]; exact h)

private def inPrefix? (check : One ps s)
    (left observers right peers : List PreparedUnit)
    (row : PreparedUnit) (scope : Scoped ((left ++ observers ++ right) ++ peers ++ [row])) :
    Option (Move ps s (left ++ observers ++ right) peers row.unit) := do
  let source ← groupMove? check left (right ++ peers ++ [row]) observers (by
      intro v hv
      apply scope
      simp only [List.mem_append,List.mem_cons,List.not_mem_nil,or_false] at hv ⊢
      grind only)
  let swap ← check (left ++ right) peers row (by
      intro v hv
      apply scope
      simp only [List.mem_append,List.mem_cons,List.not_mem_nil,or_false] at hv ⊢
      grind only)
  let target ← groupMove? check left (right ++ [row] ++ peers) observers (by
      intro v hv
      apply scope
      simp only [List.mem_append,List.mem_cons,List.not_mem_nil,or_false] at hv ⊢
      grind only)
  return ⟨max source.ticks (max swap.ticks target.ticks),by
    intro w hw d n enough tail
    have a := source.runs w hw d n (by omega) tail
    have b := swap.runs w hw d n (by omega) (units observers ++ tail)
    have c := target.runs w hw d n (by omega) tail
    simp only [units,List.map_append,List.map_cons,List.map_nil,List.append_assoc,
      List.cons_append,List.nil_append] at a b c ⊢
    exact a.symm.trans (b.trans c)⟩

private def inPeers? (check : One ps s)
    (pre left observers right : List PreparedUnit)
    (row : PreparedUnit) (scope : Scoped (pre ++ (left ++ observers ++ right) ++ [row])) :
    Option (Move ps s pre (left ++ observers ++ right) row.unit) := do
  let source ← groupMove? check (pre ++ left) (right ++ [row]) observers (by
      intro v hv
      apply scope
      simp only [List.mem_append,List.mem_cons,List.not_mem_nil,or_false] at hv ⊢
      grind only)
  let swap ← check pre (left ++ right) row (by
      intro v hv
      apply scope
      simp only [List.mem_append,List.mem_cons,List.not_mem_nil,or_false] at hv ⊢
      grind only)
  let target ← groupMove? check (pre ++ [row] ++ left) right observers (by
      intro v hv
      apply scope
      simp only [List.mem_append,List.mem_cons,List.not_mem_nil,or_false] at hv ⊢
      grind only)
  return ⟨max source.ticks (max swap.ticks target.ticks),by
    intro w hw d n enough tail
    have a := source.runs w hw d n (by omega) tail
    have b := swap.runs w hw d n (by omega) (units observers ++ tail)
    have c := target.runs w hw d n (by omega) tail
    simp only [units,List.map_append,List.map_cons,List.map_nil,List.append_assoc,
      List.cons_append,List.nil_append] at a b c ⊢
    exact a.symm.trans (b.trans c)⟩

/-- A capture suggests a detour. In each order move the observer
after the exchange, then compare the resulting orders. -/
private def postpone? (check : One ps s) : One ps s := fun pre peers row scope => do
  let other := unitEnvOk (row.unit.id+1)
  if !pre.all other then
    let left := pre.takeWhile other
    match rest : pre.dropWhile other with
    | [] => none
    | observer :: right => do
      guard (observer.unit.stmt matches .decl _ _ (.func _) | .decl _ _ (.cls ..))
      have eq : pre = left ++ [observer] ++ right := by
        rw [List.append_assoc,List.singleton_append,← rest]
        exact (List.takeWhile_append_dropWhile (p := other) (l := pre)).symm
      let h ← inPrefix? check left [observer] right peers row (by rw [eq] at scope; exact scope)
      return (by rw [eq]; exact h)
  else
    let left := peers.takeWhile other
    match rest : peers.dropWhile other with
    | [] => none
    | observer :: right => do
      guard (observer.unit.stmt matches .decl _ _ (.func _) | .decl _ _ (.cls ..))
      have eq : peers = left ++ [observer] ++ right := by
        rw [List.append_assoc,List.singleton_append,← rest]
        exact (List.takeWhile_append_dropWhile (p := other) (l := peers)).symm
      let h ← inPeers? check pre left [observer] right row (by rw [eq] at scope; exact scope)
      return (by rw [eq]; exact h)

private def checkMove (direct : One ps s) : Nat → One ps s
  | 0 => direct
  | depth+1 => fun pre peers row scope =>
    direct pre peers row scope <|> postpone? (checkMove direct depth) pre peers row scope

/-- The requested row need not be a local declaration. In the target
order, prove that all its peers can advance back over it, one by one. -/
private def eitherSide (check : One ps s) : One ps s := fun pre peers row scope => do
  if let some h := check pre peers row scope then return h
  let back ← groupMove? check pre [row] peers (by
    intro u mem
    apply scope
    simp only [List.mem_append,List.mem_cons,List.not_mem_nil,or_false] at mem ⊢
    grind only)
  return ⟨back.ticks,by
    intro w hw d n enough tail
    have h := back.runs w hw d n enough tail
    simp only [units,List.map_cons,List.map_nil,List.append_assoc,List.cons_append,List.nil_append] at h ⊢
    exact h.symm⟩

/-- Pick each requested row out of the unplaced suffix. The prefix is
retained in both runs, even when a statement there might stop. -/
private def gather (work : MachineFamily.Prepared p q) (ps : List HostPromise)
    (s : State World.probe) (root : s.region = 0) (incoming : Thunk (Option (IncomingRegions s)))
    (pre rows : List PreparedUnit)
    (scope : ∀ u ∈ pre ++ rows, MachineScope.supported u.unit.stmt) :
    List Nat → Option (Result ps s (units (pre ++ rows)))
  | [] => some ⟨_,0,fun _ _ _ _ _ => .refl _⟩
  | id :: ids => do
    let move ← PreparedUnit.selectPivot? rows id ids.head?
    let next := pre ++ [move.pivot]
    let rest := move.crossed ++ move.suffix
    have safe : ∀ u ∈ next ++ rest, MachineScope.supported u.unit.stmt := by
      intro u mem
      apply scope
      rw [move.split]
      simp only [next,rest,List.mem_append,List.mem_cons,List.not_mem_nil,or_false] at mem ⊢
      rcases mem with (h|h)|(h|h)
      · exact .inl h
      · exact .inr (.inr (.inl h))
      · exact .inr (.inl h)
      · exact .inr (.inr (.inr h))
    let direct : One ps s := fun pre peers row h =>
      move? work ps s root incoming pre peers row.unit (fun u mem => h u (List.mem_append_left _ mem))
    let usingInputs : One ps s := fun a b x h => direct a b x h <|> inputs? direct a b x h
    -- Each postponement removes one observer from the current context.
    let checked ← eitherSide (checkMove usingInputs (pre.length + move.crossed.length)) pre move.crossed move.pivot (by
      intro u mem
      apply scope
      rw [move.split]
      simp only [List.mem_append,List.mem_cons,List.not_mem_nil,or_false] at mem ⊢
      grind only)
    let result ← gather work ps s root incoming next rest safe ids
    return ⟨result.final,max checked.ticks result.ticks,by
      intro w hw d n enough
      have one := checked.runs w hw d n (by omega) (units move.suffix)
      have more := result.runs w hw d n (by omega)
      rw [move.split]
      simp only [next,rest,units,List.map_append,List.map_cons,List.append_assoc,
        List.cons_append,List.nil_append] at more one ⊢
      exact one.trans more⟩

/-- Only the residual obligations reach this fold. Start from the
state certified by both scans, never from a replay of the original links. -/
private def gatherRows? (work : MachineFamily.Prepared p q) (ps : List HostPromise)
    (incoming : Thunk (Option (IncomingRegions work.pair.before.ready)))
    (s : State World.probe) (xs ys : List LinkedUnit) : Option (Rotation ps s xs ys) := do
  if let .ok ⟨ordered⟩ := MachineExchange.checkOrdered xs ys then
    return ⟨0,⟨by
      intro w hw d n _
      rw [ordered.runs w n]
      exact .refl _⟩⟩
  let rows := PreparedUnit.ofUnits xs
  let .isTrue scope := (inferInstance : Decidable (rows.all fun u =>
    MachineScope.supported u.unit.stmt)) | none
  let .isTrue root := decEq s.region 0 | none
  let reached : Thunk (Option (IncomingRegions s)) := Thunk.mk fun _ =>
    match StateMatch.probe work.pair.before.ready s with
    | some ⟨same⟩ => same ▸ incoming.get
    | none => IncomingRegions.prepare? s
  let result ← gather work ps s root reached [] rows (List.all_eq_true.mp scope) (ys.map (·.id))
  let ⟨ordered⟩ ← (MachineExchange.checkOrdered result.final ys).toOption
  return ⟨result.ticks, ⟨by
    intro w hw d n enough
    have same := result.runs w hw d n enough
    simp only [List.nil_append, units, rows, PreparedUnit.ofUnits_units, ordered.runs w n] at same
    exact same⟩⟩

def batch? (work : MachineFamily.Prepared p q) (ps : List HostPromise)
    (incoming : Thunk (Option (IncomingRegions work.pair.before.ready))) :
    Option (PLift (Machine.Suspending.Equivalent .upToStop (HostPromise.Worlds ps) p q)) :=
  finish? work ps (reordered? work ps (gatherRows? work ps incoming))

end EsmSplit.Approaches.Operations.HostRotation
end
