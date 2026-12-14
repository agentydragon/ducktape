module

public import EsmSplit.CoreJS.LinkedPivot
public import EsmSplit.CoreJS.Frame
public import EsmSplit.CoreJS.Request.Allocation
public import EsmSplit.CoreJS.Reachability
public import EsmSplit.CoreJS.HostPromise
public import EsmSplit.CoreJS.IntrinsicInitializer
public import EsmSplit.CoreJS.StringInitializer
public import EsmSplit.CoreJS.StructuralRefusal
public import EsmSplit.CoreJS.SyntaxMatch
public import Std.Data.HashSet

public section

/-! Compare linked units and check the frame conditions
for moving one allocating unit earlier. The evaluator supplies the generic
framing theorem separately. -/

namespace CoreJS.LinkedBehavior

@[expose] def inRegion (region : Nat) (env : Env) (name : Name) : Bool :=
  (env.vars.lookup name).all fun a => a.region == region

theorem inRegion_owns {region env name} (h : inRegion region env name = true) {c : Addr}
    (found : env.vars.lookup name = some c) : c.region = region := by
  simpa [inRegion, found] using h

/-- A declaration can be the pivot if its initializer only allocates and its
writes and currently read cells lie in its own region. A retained opaque
closure declaration has the same property when its written cells are local. -/
@[expose] def localPivotOk (pivot : LinkedUnit) : Bool :=
  let owns := inRegion (pivot.id + 1) pivot.env
  match pivot.stmt with
  | .decl _ name e => e.allocOnly && owns name && e.readsNow.all owns
  | .opaque _ decls _ _ (.closures _) => decls.all (owns ·.1)
  | _ => false

theorem localPivotOk_sound {W : World} {pivot : LinkedUnit} (ok : localPivotOk pivot = true)
    (fuel : Nat) :
    Local (pivot.id + 1) (fun _ => False) (execStmt fuel pivot.env pivot.stmt : M W Flow) := by
  obtain ⟨id, stmt, env⟩ := pivot
  cases stmt <;> simp only [localPivotOk] at ok
  case decl kind name
    initial =>
    simp only [Bool.and_eq_true, List.all_eq_true] at ok
    refine decl_local ok.1.1 fuel env kind name ?_ (fun _ h => inRegion_owns ok.1.2 h)
    intro name known a found
    exact Or.inr (inRegion_owns (ok.2 name known) found)
  case «opaque» code decls funs free action =>
    cases action with
    | world => contradiction
    | closures fns =>
      simp only [] at ok
      apply closures_local
      intro name hn c found
      obtain ⟨decl, member, rfl⟩ := List.mem_map.mp hn
      exact inRegion_owns (List.all_eq_true.mp ok _ member) found
  all_goals contradiction

abbrev Outside (q : Nat) :=
  Unprotected q (fun _ => False)

@[expose] def IsolatedUnit (q : Nat) (u : LinkedUnit) : Prop :=
  u.id + 1 ≠ q ∧ ∀ node ∈ (u.env.capture u.stmt.free).nodes, Outside q node

abbrev PivotLocal (w : World) (n : Nat) (u : LinkedUnit) :=
  Local (u.id + 1) (fun _ => False) (execStmt n u.env u.stmt : M w Flow)

abbrev PivotLocalFor (promises : List HostPromise) (u : LinkedUnit) :=
  ∀ w, HostPromise.Worlds promises w → ∀ n, PivotLocal w n u

/-- A closed string expression reads no lexical or host state. Host reads need
the selected descriptor's own proof. Both feed the same declaration step. -/
def pureInitializer? (promises : List HostPromise) (e : Expr) :
    Option
      (PLift
        ((∀ w,
          HostPromise.Worlds promises w →
            ∀ fuel env,
              (evalExpr fuel env e : M w Val) = outOfFuel ∨
                ∃ v, evalExpr (W := w) fuel env e = pure v) ∧
          ∃ bound, ∀ w, HostPromise.Worlds promises w → ∀ fuel env, bound ≤ fuel →
            ∃ v, evalExpr (W := w) fuel env e = pure v)) :=
  do
  if padded : e.padded = true then
    return ⟨⟨by
        intro w _ fuel env
        rcases evalExpr_padded (W := w) fuel env e padded with ⟨_, run⟩ | done
        · exact Or.inl run
        · exact Or.inr done,
      e.paddingDepth, by
        intro w _ fuel env enough
        rcases evalExpr_padded (W := w) fuel env e padded with ⟨small, _⟩ | done
        · omega
        · exact done⟩⟩
  if let some a := stringInitializer? (fun _ => none) e then
    return ⟨⟨fun w _ => a.closed w, a.depth, fun w _ fuel env hf => ⟨.str a.text, funext fun s => by
      have run := a.run env s (fun _ _ h => by contradiction) fuel
      simp only [hf, ite_true] at run
      exact run⟩⟩⟩
  (HostPromise.intrinsics promises).attach.findSome? fun ⟨d, hd⟩ => do
      let ⟨evaluate⟩ ← d.evalValue? e
      return ⟨⟨fun w hw => evaluate.1 w (HostPromise.intrinsics_worlds hw d hd), 4,
        fun w hw => evaluate.2 w (HostPromise.intrinsics_worlds hw d hd)⟩⟩

/-- A pure initializer or one that allocates only in its running region under
the selected host promises. -/
def localInitializer? (promises : List HostPromise) (e : Expr) :
    Option
      (PLift
        (∀ w, HostPromise.Worlds promises w → ∀ r fuel env,
          Local r (fun _ => False) (evalExpr (W := w) fuel env e))) :=
  match pureInitializer? promises e with
  | some ⟨evaluate⟩ =>
    some ⟨fun w hw _ fuel env => by
      rcases evaluate.1 w hw fuel env with exhausted | ⟨x, value⟩
      · rw [exhausted]; exact local_outOfFuel
      · rw [value]; exact local_pure _⟩
  | none =>
    (AllocatingInitializer.check promises e).map fun ⟨evaluate⟩ => ⟨evaluate.frames⟩

/-- Existing local evaluations need no host observations. An opted-in
descriptor can also prove an actual Number read independent of host state. -/
def checkedLocal? (promises : List HostPromise) (pivot : LinkedUnit) :
    Option (PLift (PivotLocalFor promises pivot)) := do
  if h : localPivotOk pivot = true then
    return ⟨fun _ _ => localPivotOk_sound h⟩
  match hp : pivot with
  | (id, .decl kind name e, env) =>
    let ⟨owned⟩ ←
      if h : inRegion (id + 1) env name = true then
        some (PLift.up h)
      else
        none
    let ⟨evaluate⟩ ← localInitializer? promises e
    return ⟨by
        rw [hp]
        intro w hw fuel
        have hx (c : Addr) (h : env.vars.lookup name = some c) : c.region = id + 1 :=
          inRegion_owns owned h
        cases fuel with
        | zero => exact local_outOfFuel
        | succ
          n =>
          have expr : Local (id + 1) (fun _ => False) (evalExpr n env e : M w Val) :=
            evaluate w hw (id + 1) n env
          change
            Local (id + 1) (fun _ => False) (execStmt (n + 1) env (.decl kind name e) : M w Flow)
          cases kind <;> unfold execStmt
          case var => exact expr.bind' fun v => (local_writeVar hx v).bind' fun _ => local_pure _
          all_goals exact expr.bind' fun v => (local_initVar hx v).bind' fun _ => local_pure _⟩
  | _ =>
    none

@[expose] def outsideRegion (r : Nat) (node : HeapNode) : Bool :=
  node.addr.region != r

theorem outsideRegion_iff (r : Nat) (node : HeapNode) :
    outsideRegion r node = true ↔ Unprotected r (fun _ => False) node := by
  cases node <;> simp [outsideRegion, HeapNode.addr, Unprotected]

/-- The schedule reuses this exact capture for every pivot crossing the unit.
A unit never crossed by an allocating pivot need not resolve its free names.
The original unit (including its full scope) still runs in the certificate. -/
structure PreparedUnit where
  unit : LinkedUnit
  nodes : Thunk (List HeapNode)
  exactNodes : ∀ n, n ∈ nodes.get ↔ n ∈ (unit.env.capture unit.stmt.free).nodes

@[expose] def PreparedUnit.ofUnit (u : LinkedUnit) : PreparedUnit :=
  ⟨u, Thunk.mk (fun _ => (u.env.capture u.stmt.free).nodes), fun _ => Iff.rfl⟩

@[expose] def unitEnvOk (r : Nat) (u : PreparedUnit) : Bool :=
  u.unit.id + 1 != r && u.nodes.get.all (outsideRegion r)

theorem isolatedUnits_of_check {r} {units : List PreparedUnit}
    (ok : units.all (unitEnvOk r) = true) :
    ∀ u ∈ units.map PreparedUnit.unit, IsolatedUnit r u := by
  intro u hu
  obtain ⟨v, hv, rfl⟩ := List.mem_map.mp hu
  have ok := List.all_eq_true.mp ok v hv
  simp only [unitEnvOk, Bool.and_eq_true, bne_iff_ne, List.all_eq_true] at ok
  exact ⟨ok.1, fun node hn => (outsideRegion_iff _ _).mp (ok.2 node ((v.exactNodes node).mpr hn))⟩

theorem accessOk_outsideRegion {r : Nat} {W : World} {s : State W}
    {cells : List (Option Addr)} (ok : accessOk s cells (outsideRegion r) = true) :
    Access cells (Unprotected r (fun _ => False)) s := by
  have allowed : (fun node => outsideRegion r node = true) = Unprotected r (fun _ => False) :=
    funext fun n => propext (outsideRegion_iff r n)
  exact allowed ▸ accessOk_iff.mp ok

private def isModuleReceiver : Val → Bool
  | .undef => true
  | _ => false

private theorem isModuleReceiver_eq {v : Val} (h : isModuleReceiver v = true) : v = .undef := by
  cases v <;>
    first
    | rfl
    | contradiction

private theorem capture_mem {env : Env} {i : ScopeIndex} (hi : i.vars = env.vars)
    (free : List Name) (n : HeapNode) :
    n ∈ (free.filterMap fun x => i.map[x]?.map HeapNode.cell) ++
        (env.home.toList.map HeapNode.obj ++ env.this.nodes) ↔
      n ∈ (env.capture free).nodes := by
  simp only [Env.capture, Env.nodes, List.mem_append, List.mem_filterMap, List.mem_map,
    List.mem_eraseDups, i.exact, hi, Option.map_eq_some_iff]
  constructor
  · rintro (⟨x, hx, a, ha, rfl⟩ | rest)
    · exact .inl ⟨(x, a), ⟨x, hx, a, ha, rfl⟩, rfl⟩
    · exact .inr rest
  · rintro (⟨p, ⟨x, hx, a, ha, rfl⟩, rfl⟩ | rest)
    · exact .inl ⟨x, hx, a, ha, rfl⟩
    · exact .inr rest

/-- Prepare units in schedule order. Consecutive units of one module share
their scope, so they share one index of it instead of searching its list of
bindings for every free name. -/
def PreparedUnit.ofUnits (us : List LinkedUnit) : List PreparedUnit :=
  go none us
where
  go (prev : Option ScopeIndex) : List LinkedUnit → List PreparedUnit
    | [] => []
    | u :: us =>
      let ⟨i, hi⟩ := ScopeIndex.of u.env.vars prev
      ⟨u, Thunk.mk fun _ => (u.stmt.free.filterMap fun x => i.map[x]?.map HeapNode.cell) ++
          (u.env.home.toList.map HeapNode.obj ++ u.env.this.nodes),
        capture_mem hi u.stmt.free⟩ :: go (some i) us

theorem PreparedUnit.ofUnits_units (us : List LinkedUnit) :
    (PreparedUnit.ofUnits us).map PreparedUnit.unit = us := by
  suffices ∀ prev, (PreparedUnit.ofUnits.go prev us).map PreparedUnit.unit = us from this none
  induction us with
  | nil => intro; rfl
  | cons u us ih => intro prev; simp [PreparedUnit.ofUnits.go, ih]

private def sameUnit? (u v : LinkedUnit) (iu iv : ScopeIndex) (hu : iu.vars = u.env.vars)
    (hv : iv.vars = v.env.vars) : Option (PLift (SameUnit u v)) := do
  let tag ←
    if h : u.id = v.id then
      some (PLift.up h)
    else
      none
  let st ← SyntaxMatch.stmtEq u.stmt v.stmt
  let receiver ←
    if h : isModuleReceiver u.env.this && isModuleReceiver v.env.this then
      have both : isModuleReceiver u.env.this = true ∧ isModuleReceiver v.env.this = true := by
        simpa only [Bool.and_eq_true] using h
      some (PLift.up ((isModuleReceiver_eq both.1).trans (isModuleReceiver_eq both.2).symm))
    else
      none
  let home ←
    if h : u.env.home == v.env.home then
      some (PLift.up (beq_iff_eq.1 h))
    else
      none
  if names : u.stmt.free.all (fun x => iu.map[x]? == iv.map[x]?) then
    return ⟨tag.down, st.down, ⟨receiver.down, home.down, fun x hx => by
      rw [← hu, ← hv, ← iu.exact, ← iv.exact]
      exact beq_iff_eq.1 (List.all_eq_true.mp names x hx)⟩⟩
  else
    none

/-- Identify the first reason two linked unit lists fail `sameUnits?`. The
check is diagnostic only; `sameUnits?` remains the proof-producing authority. -/
private def firstLinkedScheduleDifferenceFrom (position : Nat)
    (cu cv : Option ScopeIndex) : List LinkedUnit → List LinkedUnit → Option LinkedScheduleDifference
  | [], [] => none
  | source :: sources, candidate :: candidates => Id.run do
    let ⟨is, _⟩ := ScopeIndex.of source.env.vars cu
    let ⟨ic, _⟩ := ScopeIndex.of candidate.env.vars cv
    if source.id != candidate.id then
      return some (.unitOrder position source.id candidate.id)
    if (SyntaxMatch.stmtEq source.stmt candidate.stmt).isNone then
      return some (.statement position source.id)
    if !(isModuleReceiver source.env.this && isModuleReceiver candidate.env.this) then
      return some (.receiver position source.id)
    if source.env.home != candidate.env.home then
      return some (.homeObject position source.id)
    if let some name := source.stmt.free.find? (fun name => is.map[name]? != ic.map[name]?) then
      return some (.scopeBinding position source.id name)
    firstLinkedScheduleDifferenceFrom (position + 1) (some is) (some ic) sources candidates
  | sources, candidates =>
    some (.unitCount (position + sources.length) (position + candidates.length))

def firstLinkedScheduleDifference (source candidate : List LinkedUnit) :
    Option LinkedScheduleDifference :=
  firstLinkedScheduleDifferenceFrom 0 none none source candidate

private def sameUnitsFrom (cu cv : Option ScopeIndex) :
    (u v : List LinkedUnit) → Option (PLift (SameUnits u v))
  | [], [] => some ⟨.nil⟩
  | x :: xs, y :: ys => do
    let ⟨iu, hu⟩ := ScopeIndex.of x.env.vars cu
    let ⟨iv, hv⟩ := ScopeIndex.of y.env.vars cv
    let head ← sameUnit? x y iu iv hu hv
    let tail ← sameUnitsFrom (some iu) (some iv) xs ys
    return ⟨.cons head.down tail.down⟩
  | _, _ => none

def sameUnits? (u v : List LinkedUnit) : Option (PLift (SameUnits u v)) :=
  sameUnitsFrom none none u v

/-- Compare proposals by their original graph-unit identities. Cache the
scope indices in each schedule's own order, where module units share them. -/
def unmatchedUnitIds (source candidate : List LinkedUnit) : Std.HashSet Nat := Id.run do
  let mut byId : Std.HashMap Nat (Σ u : LinkedUnit, { i : ScopeIndex // i.vars = u.env.vars }) := {}
  let mut prev : Option ScopeIndex := none
  for u in source do
    let ⟨i, exactScope⟩ := ScopeIndex.of u.env.vars prev
    byId := byId.insert u.id ⟨u, i, exactScope⟩
    prev := some i
  let mut unmatched : Std.HashSet Nat := {}
  prev := none
  for v in candidate do
    let ⟨iv, hv⟩ := ScopeIndex.of v.env.vars prev
    prev := some iv
    let matched := match byId[v.id]? with
      | none => false
      | some ⟨u, iu, hu⟩ => (sameUnit? u v iu iv hu hv).isSome
    unless matched do
      unmatched := unmatched.insert v.id
  return unmatched

/-- The frame checks for moving a unit ahead of a block in the current
schedule. The prefix must also preserve the frame from the initial linked state. -/
structure CheckedPivot {w : World} (ready : State w) (pre crossed : List LinkedUnit)
    (pivot : LinkedUnit) : Prop where
  access : Access [] (Unprotected (pivot.id + 1) (fun _ => False)) ready
  scope : ∀ u ∈ pre ++ crossed, IsolatedUnit (pivot.id + 1) u

/-- Check the initial heap and every environment that runs before the pivot has crossed the block. -/
def pivotFrameOk {w : World} (ready : State w) (pre crossed : List PreparedUnit)
    (pivot : LinkedUnit) : Bool :=
  accessOk ready [] (outsideRegion (pivot.id + 1)) &&
    (pre ++ crossed).all (unitEnvOk (pivot.id + 1))

theorem pivotFrameOk_sound {w : World} {ready : State w} {pre crossed : List PreparedUnit}
    {pivot : LinkedUnit} (ok : pivotFrameOk ready pre crossed pivot = true) :
    CheckedPivot ready (pre.map (·.unit)) (crossed.map (·.unit)) pivot := by
  simp only [pivotFrameOk, Bool.and_eq_true] at ok
  exact
    ⟨accessOk_outsideRegion ok.1, by simpa only [List.map_append] using isolatedUnits_of_check ok.2⟩

/-- A record outside region `r` in a region the index lists as entering `r`,
which `s` confirms points into `r`. -/
private def exposedThrough {w} (s : State w) (index : IncomingRegions s) (r : Nat) : Bool :=
  let into (n : HeapNode) := n.addr.region == r
  (index.incoming.getD r {}).toList.any fun q =>
    q != r && (((s.heap[q]?).getD #[]).any (·.nodes.any into) ||
      ((s.cells[q]?).getD #[]).any (·.nodes.any into))

/-- `accessOk ready [] (outsideRegion r)`. The index settles it when no region
enters `r`, or when it names a record the state confirms enters `r`; otherwise
the heap is scanned. -/
def outsideAccess? {w : World} (ready : State w) (incoming : Thunk (Option (IncomingRegions ready)))
    (r : Nat) : Option (PLift (Access [] (Unprotected r (fun _ => False)) ready)) :=
  let scan (_ : Unit) : Option (PLift (Access [] (Unprotected r (fun _ => False)) ready)) :=
    if access : accessOk ready [] (outsideRegion r) = true then
      some ⟨accessOk_outsideRegion access⟩
    else
      none
  match incoming.get with
  | none => scan ()
  | some index =>
    if handed : ready.world.handed.all (fun a => outsideRegion r (.obj a)) = true then
      if sealed : (index.incoming.getD r {}).toList.all (· == r) = true then
        some ⟨{
          handed := fun a ha => (outsideRegion_iff r _).mp
            (Array.all_eq_true_iff_forall_mem.mp handed a ha)
          supplied := fun _ h => by cases h
          closed := fun src dst hsrc edge => by
            rw [← outsideRegion_iff] at hsrc ⊢
            simp only [outsideRegion, bne_iff_ne] at hsrc ⊢
            intro hdst
            have entering := index.complete edge
            rw [hdst] at entering
            exact hsrc (beq_iff_eq.mp
              (List.all_eq_true.mp sealed _ (Std.HashSet.mem_toList.mpr entering))) }⟩
      else if exposedThrough ready index r then none
      else scan ()
    else
      none

/-- Match the actual captured node to a binding, receiver, or home object. -/
private def envCaptureOf? (env : Env) (node : HeapNode) : Option RegionCapture :=
  match node with
  | .cell addr =>
    (env.vars.find? (·.2 == addr)).map fun (name, _) => .binding ⟨name, addr⟩
  | .obj addr =>
    if env.home == some addr then some (.homeObject addr)
    else if env.this.nodes.contains node then some (.receiver addr)
    else none

def _root_.CoreJS.LinkedUnit.captureOf? (u : LinkedUnit) (node : HeapNode) : Option RegionCapture :=
  envCaptureOf? (u.env.capture u.stmt.free) node

/-- The root-to-region path keeps the exact nodes traversed by the checker.
When an object edge comes from its closure, also identify the capture. -/
def regionAccessPath {w : World} (ready : State w) (root : RegionPathRoot)
    (nodes : List HeapNode) : RegionAccessPath :=
  let rec steps (src : HeapNode) : List HeapNode → List RegionPathStep
    | [] => []
    | node :: rest =>
      let capture : Option RegionPathStep := do
        let .obj addr := src | none
        let code ← (ready.objAt addr).bind (·.code)
        match code with
        | .closure _ env _ | .derivedFields env _ | .derivedBody _ _ _ env _ | .awaitResume _ env _ _ _ =>
          (envCaptureOf? env node).map .closureCapture
        | .awaitContinuation .. => none
        | .opaque _ _ cells _ => do
          let .cell addr := node | none
          let slot ← cells.findIdx? (· == some addr)
          return .opaqueCapture slot addr
        | .derived | .host _ => none
      capture.getD (.record node) :: steps node rest
  { root, steps := steps root.node nodes }

/-- Produce an exact witness for the whole-region frame failure. The source
record may be outside the current window, which has its own reachability check. -/
def linkedRegionExposure? {w : World} (ready : State w) (r : Nat) :
    Option RegionAccessPath := do
  let enters (node : HeapNode) := node.addr.region == r
  if let some addr := ready.world.handed.find? (fun addr => enters (.obj addr)) then
    return regionAccessPath ready (.handedObject addr) []
  for (row, q) in ready.heap.zipIdx do
    if q != r then
      for (obj, i) in row.zipIdx do
        if let some dst := obj.nodes.find? enters then
          return regionAccessPath ready (.linkedRecord (.obj ⟨q, i⟩)) [dst]
  for (row, q) in ready.cells.zipIdx do
    if q != r then
      for (cell, i) in row.zipIdx do
        if let some dst := cell.nodes.find? enters then
          return regionAccessPath ready (.linkedRecord (.cell ⟨q, i⟩)) [dst]
  none

def movedRegionSubject (pivot : LinkedUnit) : ProtectedRegion :=
  let names : List Name := match pivot.stmt with
    | .decl _ name _ => [name]
    | .opaque _ decls _ _ (.closures _) => decls.map (fun (name, _) => name)
    | _ => []
  .movedAllocation pivot.id (names.filterMap fun name => do
    let addr ← pivot.env.vars.lookup name
    guard (addr.region == pivot.id + 1)
    return ⟨name, addr⟩)

def unitRegionAccess? (r : Nat) (u : PreparedUnit) : Option UnitRegionAccess :=
  if u.unit.id + 1 == r then some .runsInRegion
  else (u.nodes.get.find? (fun node => !(outsideRegion r node))).map fun node =>
    .captures node (u.unit.captureOf? node)

/-- Locate the first way a unit enters the protected region. The prefix
remains ahead of this pivot in both schedules for the current check. -/
def firstMovedRegionAccess? (r : Nat) (pre crossed : List PreparedUnit) :
    Option (RegionWindowUnit × UnitRegionAccess) :=
  let find (position : MovedRegionAccessPosition) (units : List PreparedUnit) :=
    units.findSome? fun u =>
      (unitRegionAccess? r u).map fun access => (⟨u.unit.id, position⟩, access)
  (find .alreadyEvaluated pre).orElse fun _ => find .wouldBeCrossed crossed

/-- Preserve the existing refusal prefix while stating where the implicated
unit sits relative to the current pivot. -/
def movedRegionAccessReason (ordinal : Nat) (offender : Option RegionWindowUnit) : String :=
  let offenderId := (offender.map (·.id)).getD ordinal
  let existing := s!"unit {offenderId} has access to the moved region of unit {ordinal}"
  match offender with
  | some ⟨_, .alreadyEvaluated⟩ =>
    s!"{existing}; unit {offenderId} is already evaluated in the candidate prefix before unit {ordinal}"
  | some ⟨id, .wouldBeCrossed⟩ =>
    s!"{existing}; unit {ordinal} would move ahead of unit {id}"
  | none => existing

/-- `pivotFrameOk`, with the heap question answered by `outsideAccess?`. -/
def checkPivot {w : World} (ready : State w) (incoming : Thunk (Option (IncomingRegions ready)))
    (pre crossed : List PreparedUnit) (pivot : LinkedUnit) :
    Except StructuralRefusal
      (PLift (CheckedPivot ready (pre.map (·.unit)) (crossed.map (·.unit)) pivot)) :=
  do
  let ordinal := pivot.id
  let r := ordinal + 1
  let exposed (_ : Unit) := StructuralRefusal.region
    ⟨movedRegionSubject pivot, .linkedState none⟩
    s!"the linked state already exposes the region of unit {ordinal}"
  let offender (_ : Unit) :=
    match firstMovedRegionAccess? r pre crossed with
    | some (unit, access) => StructuralRefusal.region
        ⟨movedRegionSubject pivot, .windowScope unit access⟩
        (movedRegionAccessReason ordinal (some unit))
    | none => StructuralRefusal.coded .movedRegionAccess (movedRegionAccessReason ordinal none)
  if (incoming.get).isNone then
    if ok : pivotFrameOk ready pre crossed pivot = true then
      return ⟨pivotFrameOk_sound ok⟩
    else if accessOk ready [] (outsideRegion r) then
      throw (offender ())
    else
      throw (exposed ())
  let some ⟨access⟩ := outsideAccess? ready incoming r | throw (exposed ())
  if scopes : (pre ++ crossed).all (unitEnvOk r) = true then
    return ⟨access, by simpa only [List.map_append] using isolatedUnits_of_check scopes⟩
  else
    throw (offender ())

/-- One candidate per object row with a direct edge into the pivot. The
move checker must still prove that each candidate is isolated. -/
def observerRegions {w} (ready : State w) (r : Nat) : List Nat :=
  ready.heap.zipIdx.toList.filterMap fun (row, q) =>
    if q != r && row.any (fun o => o.nodes.any (fun n => n.addr.region == r)) then some q else none

/-- Index foreign incoming regions once, including both closure captures in objects
and object values in binding cells. Multiple references from one row give one predecessor. -/
private def addIncoming {α} (rows : Array (Array α)) (edges : α → List HeapNode)
    (incoming : Std.HashMap Nat (List Nat)) : Std.HashMap Nat (List Nat) :=
  Id.run do
    let mut incoming := incoming
    for (row, src) in rows.zipIdx do
      let mut seen : Std.HashSet Nat := {}
      for item in row do
        for node in edges item do
          let dst := node.addr.region
          unless src == dst || seen.contains dst do
            seen := seen.insert dst
            incoming := incoming.insert dst (src :: incoming.getD dst [])
    return incoming

/-- An observer may itself be captured by another hoist. Propose masking the
incoming closure in dependency order: peel outer observers before their targets.
This is only a bounded hint; each removal still needs an isolation proof on
the current linked state. Cycles have no first isolated row. -/
def observerClosure? {w} (ready : State w) (r : Nat) : Option (List Nat) := do
  let incoming := addIncoming ready.cells Binding.nodes (addIncoming ready.heap Obj.nodes {})
  let rec visit (fuel : Nat) (q : Nat) (active done_ : Std.HashSet Nat) (rev : List Nat) :
    Option (Std.HashSet Nat × List Nat) := do
    if done_.contains q then
      return (done_, rev)
    guard (!active.contains q && active.size + done_.size ≤ 32)
    match fuel with
    | 0 =>
      none
    | fuel + 1 =>
      let active := active.insert q
      let mut st := (done_, rev)
      for p in incoming.getD q [] do
        st ← visit fuel p active st.1 st.2
      return (st.1.insert q, q :: st.2)
  let mut st : Std.HashSet Nat × List Nat := ({}, [])
  for q in incoming.getD r [] do
    st ← visit 32 q ({r} : Std.HashSet Nat) st.1 st.2
  return st.2.reverse

def checkIsolated? {w} (s : State w) (q : Nat) (units : List PreparedUnit) :
    Option
      (PLift
        (q ≠ 0 ∧
          Access [] (Unprotected q (fun _ => False)) s ∧
          ∀ u ∈ units.map PreparedUnit.unit, IsolatedUnit q u)) :=
  do
  if hq : q ≠ 0 then
    if access : accessOk s [] (outsideRegion q) = true then
      if scopes : units.all (unitEnvOk q) = true then
        return ⟨hq, accessOk_outsideRegion access, isolatedUnits_of_check scopes⟩
  none

end CoreJS.LinkedBehavior
