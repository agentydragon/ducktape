module

public import EsmSplit.CoreJS.OpaqueFrame

@[expose] public section

/-!
# What an opaque request can reach

Objects and bindings occupy separate stores, even when their numeric addresses coincide. The graph follows every
stored pointer, including accessors and closure captures. Its roots are the supplied bindings and previously handed
objects. These roots suffice for binding requests and own keys; operations that introduce built-in objects need
additional roots. No assertion about callback execution or prototype-search fuel is made here.
-/

namespace CoreJS

variable {W : World}

inductive HeapNode where
  | obj (addr : Addr)
  | cell (addr : Addr)
  deriving DecidableEq, Hashable, Repr

def HeapNode.addr : HeapNode → Addr
  | .obj a | .cell a => a

/-- Only object values grant access to heap records. Symbol addresses carry identity only. -/
def Val.nodes : Val → List HeapNode
  | .obj a => [.obj a]
  | _ => []

def Env.nodes (env : Env) : List HeapNode :=
  env.vars.map (fun p => .cell p.2) ++ (env.home.toList.map .obj ++ env.this.nodes)

/-- All heap nodes directly referenced by the environment lie in the allowed set. -/
def Env.Safe (A : HeapNode → Prop) (env : Env) : Prop :=
  ∀ node ∈ env.nodes, A node

def Flow.nodes : Flow → List HeapNode
  | .ret v => v.nodes
  | _ => []

def Ref.nodes : Ref → List HeapNode
  | .prop base key => base.nodes ++ key.nodes
  | .superProp home parent receiver key => .obj home :: (parent.toList.map .obj ++ receiver.nodes ++ key.nodes)
  | .name _ | .frozen _ => []

def IteratorCursor.nodes : IteratorCursor → List HeapNode
  | .array source _ => [.obj source]
  | .object receiver next => .obj receiver :: next.nodes

/-- What a paused activation's frame references. -/
def Frame.nodes : Machine.Frame → List HeapNode
  | .objectDone a => [.obj a]
  | .arrayDone => []
  | .baseClassMembers env _ _ _ _ c closed => env.nodes ++ [.obj c] ++ closed.nodes
  | .derivedParent env _ _ _ _ => env.nodes
  | .derivedMembers env _ _ _ _ c ctorEnv => env.nodes ++ [.obj c] ++ ctorEnv.nodes
  | .getBase env _ => env.nodes
  | .getKey base => base.nodes
  | .superGetKey env => env.nodes
  | .chainBase env _ _ => env.nodes
  | .chainGet env _ value => env.nodes ++ value.nodes
  | .chainCall env _ value receiver => env.nodes ++ value.nodes ++ receiver.nodes
  | .hasKey env _ => env.nodes
  | .hasBase key => key.nodes
  | .deleteBase env _ => env.nodes
  | .deleteKey base => base.nodes
  | .assignTarget env _ => env.nodes
  | .assignPut env r => env.nodes ++ r.nodes
  | .assignOpTarget env _ _ => env.nodes
  | .assignOpRhs env r _ old => env.nodes ++ r.nodes ++ old.nodes
  | .assignLogicalTarget env _ _ => env.nodes
  | .updateTarget env _ _ => env.nodes
  | .callCallee env _ => env.nodes
  | .callArgs callee this => callee.nodes ++ this.nodes
  | .methodBase env _ _ => env.nodes
  | .methodKey env base _ => env.nodes ++ base.nodes
  | .superCallKey env _ => env.nodes
  | .newCallee env _ => env.nodes
  | .newArgs callee => callee.nodes
  | .primArgs _ => []
  | .unaryOperand _ => []
  | .binaryLeft env _ _ => env.nodes
  | .binaryRight _ x => x.nodes
  | .logicalLeft env _ _ => env.nodes
  | .condTest env _ _ => env.nodes
  | .seqLeft env _ => env.nodes
  | .argHead env _ _ => env.nodes
  | .argTail vs => vs.flatMap Val.nodes
  | .targetBase env _ => env.nodes
  | .targetKey base => base.nodes
  | .targetSuperKey env => env.nodes
  | .propsRest env a _ => env.nodes ++ [.obj a]
  | .propKey env a _ => env.nodes ++ [.obj a]
  | .propValue a _ => [.obj a]
  | .propSpread a _ => [.obj a]
  | .propProto a => [.obj a]
  | .memberKey env proto c _ _ => env.nodes ++ [.obj proto] ++ [.obj c]
  | .membersCons _ => []
  | .fieldValue env a _ _ _ => env.nodes ++ [.obj a]
  | .bindPropKey env _ _ _ value => env.nodes ++ value.nodes
  | .bindPropsRest env _ _ value => env.nodes ++ value.nodes
  | .bindElemGuard env _ _ cursor _ => env.nodes ++ cursor.toList.flatMap IteratorCursor.nodes
  | .bindDefault env _ _ => env.nodes
  | .exprStmt => []
  | .declStmt env _ _ => env.nodes
  | .bindStmt env _ _ => env.nodes
  | .unitNormal => []
  | .retStmt => []
  | .iteTest env _ _ => env.nodes
  | .loopInit env _ _ _ _ _ => env.nodes
  | .loopTest env _ _ _ _ _ => env.nodes
  | .loopBody env _ _ _ _ _ => env.nodes
  | .loopPostTest env _ _ _ _ _ => env.nodes
  | .loopUpdate env _ _ _ _ _ => env.nodes
  | .breakScope => []
  | .forOfSource env _ _ _ => env.nodes
  | .forOfBound env _ => env.nodes
  | .forOfTurn env _ _ _ cursor => env.nodes ++ cursor.nodes
  | .labelScope _ => []
  | .labelContinue _ => []
  | .throwStmt => []
  | .catch env _ _ => env.nodes
  | .finally env _ => env.nodes
  | .afterFinally body => (match body with | .ok f => f.nodes | .error v => v.nodes)
  | .stmtsRest env _ => env.nodes

def Code.nodes : Code → List HeapNode
  | .derived => []
  | .closure _ env _ | .derivedFields env _ | .derivedBody _ _ _ env _ => env.nodes
  | .opaque _ _ cells _ => cells.filterMap (fun a => a.map HeapNode.cell)
  | .host _ => []
  | .awaitResume _ env _ promise _ => env.nodes ++ [.obj promise]
  | .awaitContinuation frames promise _ => frames.flatMap Frame.nodes ++ [.obj promise]

def Property.nodes : Property → List HeapNode
  | .data v _ _ _ => v.nodes
  | .accessor get set _ _ => get.nodes ++ set.nodes
  | .named .. | .unobserved => []

/-- A `name` property `SetFunctionName` gives references no heap node. -/
@[simp 1100] theorem DisplayName.nodes_property (name : DisplayName) : name.property.nodes = [] := by
  cases name <;> rfl

def PromiseCapability.nodes (c : PromiseCapability) : List HeapNode :=
  c.promise.nodes ++ c.resolve.nodes ++ c.reject.nodes

def PromiseReaction.nodes (r : PromiseReaction) : List HeapNode :=
  r.capability.toList.flatMap PromiseCapability.nodes ++ r.onFulfilled.toList.flatMap Val.nodes ++
    r.onRejected.toList.flatMap Val.nodes

def PromiseSlot.nodes : PromiseSlot → List HeapNode
  | .pending reactions => reactions.flatMap PromiseReaction.nodes
  | .fulfilled value | .rejected value => value.nodes

def ProxySlots.nodes (p : ProxySlots) : List HeapNode :=
  [.obj p.target, .obj p.handler]

def SuspendedStart.nodes (g : SuspendedStart) : List HeapNode :=
  .obj g.callee :: (g.this.nodes ++ g.args.flatMap Val.nodes)

@[simp] def Obj.internalNodes (o : Obj) : List HeapNode :=
  o.setData.toList.flatMap (fun entries => entries.flatMap fun key => key.val.nodes) ++
    o.mapData.toList.flatMap (fun entries => entries.flatMap fun entry => entry.1.val.nodes ++ entry.2.nodes) ++
    o.promise.toList.flatMap PromiseSlot.nodes ++
    o.mapValueCursor.toList.flatMap (fun cursor => cursor.source.toList.map HeapNode.obj) ++
    o.proxy.toList.flatMap ProxySlots.nodes ++
    o.generator.toList.flatMap SuspendedStart.nodes

def Obj.nodes (o : Obj) : List HeapNode :=
  o.proto.toList.map HeapNode.obj ++ o.props.flatMap (fun p => p.2.nodes) ++
    o.code.toList.flatMap Code.nodes ++ o.internalNodes

/-- A fresh array (including a frozen template) reaches just its prototype and property edges. -/
theorem Obj.array_nodes (proto : Addr) (props : List (PropertyKey × Property)) (ext : Bool) :
    ({ proto := some proto, props := props, kind := .array, extensible := ext } : Obj).nodes =
      .obj proto :: props.flatMap (fun p => p.2.nodes) := by
  simp [Obj.nodes, Obj.internalNodes]

/-- The strict arguments marker contributes no heap edges. -/
theorem Obj.strictArguments_nodes (proto : Addr) (props : List (PropertyKey × Property)) :
    ({ proto := some proto, props := props, kind := .strictArguments } : Obj).nodes =
      .obj proto :: props.flatMap (fun p => p.2.nodes) := by
  simp [Obj.nodes, Obj.internalNodes]

theorem Obj.mapEntry_nodes {o : Obj} {entries : List (SetKey × Val)} {entry : SetKey × Val}
    (found : o.mapData = some entries) (mem : entry ∈ entries) {node : HeapNode}
    (edge : node ∈ entry.1.val.nodes ∨ node ∈ entry.2.nodes) : node ∈ o.nodes := by
  simp only [Obj.nodes, Obj.internalNodes, List.mem_append, found, Option.toList_some, List.flatMap_cons,
    List.flatMap_nil, List.append_nil]
  have h : node ∈ entries.flatMap (fun entry => entry.1.val.nodes ++ entry.2.nodes) :=
    List.mem_flatMap.2 ⟨entry, mem, List.mem_append.2 edge⟩
  simp only [h, or_true, true_or]

theorem Obj.promise_nodes {o : Obj} {slot : PromiseSlot} (found : o.promise = some slot) {node : HeapNode}
    (mem : node ∈ slot.nodes) : node ∈ o.nodes := by
  simp only [Obj.nodes, Obj.internalNodes, List.mem_append, found, Option.toList_some, List.flatMap_cons,
    List.flatMap_nil, List.append_nil]
  simp only [mem, or_true, true_or]

/-- Updating a Promise's slot adds only the new slot's edges. -/
theorem Obj.mapPromise_nodes {f : PromiseSlot → PromiseSlot} {o : Obj} {node : HeapNode}
    (h : node ∈ (o.mapPromise f).nodes) :
    node ∈ o.nodes ∨ ∃ slot, o.promise = some slot ∧ node ∈ (f slot).nodes := by
  unfold Obj.mapPromise at h
  split at h
  case h_1 slot kind =>
    simp only [Obj.nodes, Obj.internalNodes, List.mem_append, Obj.setData, Obj.mapData, Obj.promise,
      Obj.mapValueCursor, Obj.proxy, Obj.generator, ObjKind.setData?, ObjKind.mapData?, ObjKind.promise?,
      ObjKind.mapValueCursor?, ObjKind.proxy?, ObjKind.generator?, ObjKind.promise?, Option.toList_some, Option.toList_none,
      List.flatMap_cons, List.flatMap_nil, List.append_nil, List.nil_append] at h
    rcases h with (old | promise)
    · exact Or.inl (by simp only [Obj.nodes, List.mem_append]; exact Or.inl old)
    · exact Or.inr ⟨slot, by simp [Obj.promise, kind], promise⟩
  case h_2 => exact Or.inl h

/-- Test capture cells in place. Opaque hoists often share long capture lists. -/
def Code.allNodes (code : Code) (p : HeapNode → Bool) : Bool :=
  match code with
  | .opaque _ _ cells _ => cells.all fun cell => cell.all fun a => p (.cell a)
  | code => code.nodes.all p

private theorem Code.allNodes_eq (code : Code) (p : HeapNode → Bool) :
    code.allNodes p = code.nodes.all p := by
  cases code <;> simp [Code.allNodes, Code.nodes]
  case «opaque» _ _ cells _ =>
    apply congrArg (List.all cells)
    funext cell
    cases cell <;> rfl

def Obj.allNodes (o : Obj) (p : HeapNode → Bool) : Bool :=
  o.proto.toList.all (p ∘ HeapNode.obj) &&
    o.props.all (fun prop => prop.2.nodes.all p) &&
    o.code.toList.all (fun code => code.allNodes p) &&
    o.setData.toList.all (fun entries => entries.all fun key => key.val.nodes.all p) &&
    o.mapData.toList.all (fun entries => entries.all fun entry => entry.1.val.nodes.all p && entry.2.nodes.all p) &&
    o.promise.toList.all (fun slot => slot.nodes.all p) &&
    o.mapValueCursor.toList.all (fun cursor => cursor.source.toList.all (p ∘ HeapNode.obj)) &&
    o.proxy.toList.all (fun proxy => proxy.nodes.all p) &&
    o.generator.toList.all (fun generator => generator.nodes.all p)

theorem Obj.allNodes_eq (o : Obj) (p : HeapNode → Bool) :
    o.allNodes p = o.nodes.all p := by
  simp [Obj.allNodes, Obj.nodes, Code.allNodes_eq, Bool.and_assoc]

def Binding.nodes (b : Binding) : List HeapNode :=
  b.value.toList.flatMap Val.nodes

inductive Edge (s : State W) : HeapNode → HeapNode → Prop where
  | obj {a o node} : s.objAt a = some o → node ∈ o.nodes → Edge s (.obj a) node
  | cell {a b node} : s.cellAt a = some b → node ∈ b.nodes → Edge s (.cell a) node

/-- Least reachability closure, rooted only in the capabilities this request family actually uses. -/
inductive Reachable (s : State W) (cells : List (Option Addr)) : HeapNode → Prop where
  | handed {a} : a ∈ s.world.handed → Reachable s cells (.obj a)
  | supplied {a} : some a ∈ cells → Reachable s cells (.cell a)
  | edge {a b} : Reachable s cells a → Edge s a b → Reachable s cells b

/-- Either side of a stored entry may be the only path to another object. -/
theorem Reachable.mapEntry {s : State W} {cells : List (Option Addr)} {a : Addr} {o : Obj}
    {entries : List (SetKey × Val)} {entry : SetKey × Val} (root : Reachable s cells (.obj a))
    (atMap : s.objAt a = some o) (found : o.mapData = some entries) (mem : entry ∈ entries)
    {node : HeapNode} (edge : node ∈ entry.1.val.nodes ∨ node ∈ entry.2.nodes) :
    Reachable s cells node :=
  root.edge (.obj atMap (Obj.mapEntry_nodes found mem edge))

/-- A closed envelope of reachable nodes. Keeping this witness fixed makes mutation proofs compositional. -/
structure Access (cells : List (Option Addr)) (A : HeapNode → Prop) (s : State W) : Prop where
  handed : ∀ a ∈ s.world.handed, A (.obj a)
  supplied : ∀ a, some a ∈ cells → A (.cell a)
  closed : ∀ a b, A a → Edge s a b → A b

/-- Transport a closed envelope when every target edge from an envelope node
also exists in the source graph. Unrelated rows may change; destination handed
objects must be roots of the envelope. -/
theorem Access.transport {cells : List (Option Addr)} {A : HeapNode → Prop} {s : State W}
    {V : World} {t : State V} (access : Access cells A s)
    (handed : ∀ a ∈ t.world.handed, A (.obj a))
    (edges : ∀ src dst, A src → Edge t src dst → Edge s src dst) :
    Access cells A t := by
  refine ⟨handed, access.supplied, ?_⟩
  intro src dst hsrc edge
  exact access.closed _ _ hsrc (edges src dst hsrc edge)

/-- Replacing the supplied binding roots keeps the same graph envelope. -/
theorem Access.withCells {cells other : List (Option Addr)} {A : HeapNode → Prop} {s : State W}
    (access : Access cells A s) (roots : ∀ a, some a ∈ other → A (.cell a)) : Access other A s :=
  ⟨access.handed, roots, access.closed⟩

/-- Selecting an allocation region leaves the stored graph and its roots intact. -/
theorem Access.withRegion {cells : List (Option Addr)} {A : HeapNode → Prop} {s : State W}
    (access : Access cells A s) (region : Nat) : Access cells A { s with region := region } := by
  apply access.transport (by simpa using access.handed)
  intro src dst hsrc edge
  cases edge with
  | obj ho hn => exact .obj (by simpa [State.objAt] using ho) hn
  | cell hc hn => exact .cell (by simpa [State.cellAt] using hc) hn

/-- Enumerate the allocated records by their real addresses. -/
def rowsCheck (rows : Array (Array α)) (check : Addr → α → Bool) : Bool :=
  rows.zipIdx.all fun (row, region) => row.zipIdx.all fun (item, index) => check ⟨region, index⟩ item

private theorem rowsCheck_entry {rows : Array (Array α)} {check}
    (ok : rowsCheck rows check = true) {a : Addr} {item : α}
    (found : (rows[a.region]?).bind (·[a.index]?) = some item) : check a item = true := by
  obtain ⟨row, hr, hi⟩ := Option.bind_eq_some_iff.mp found
  have allRows := Array.all_eq_true_iff_forall_mem.mp ok
  have allItems := allRows (row, a.region) (Array.mem_zipIdx_iff_getElem?.2 hr)
  exact Array.all_eq_true_iff_forall_mem.mp allItems (item, a.index)
    (Array.mem_zipIdx_iff_getElem?.2 hi)

def rowsClosed (rows : Array (Array α)) (node : Addr → HeapNode) (edges : α → List HeapNode)
    (allowed : HeapNode → Bool) : Bool :=
  rowsCheck rows fun a item => !allowed (node a) || (edges item).all allowed

private theorem rowsClosed_edges {rows : Array (Array α)} {node edges allowed}
    (ok : rowsClosed rows node edges allowed = true) {a : Addr} {item : α}
    (found : (rows[a.region]?).bind (·[a.index]?) = some item) (src : allowed (node a) = true) :
    ∀ n ∈ edges item, allowed n = true := by
  simpa [src, List.all_eq_true] using rowsCheck_entry ok found

private theorem rowsClosed_of_edges {rows : Array (Array α)} {node edges allowed}
    (closed :
      ∀ (a : Addr) item,
        (rows[a.region]?).bind (·[a.index]?) = some item →
          allowed (node a) = true → ∀ n ∈ edges item, allowed n = true) :
    rowsClosed rows node edges allowed = true := by
  unfold rowsClosed rowsCheck
  apply Array.all_eq_true_iff_forall_mem.mpr
  intro (row, region) hrow
  apply Array.all_eq_true_iff_forall_mem.mpr
  intro (item, index) hitem
  have hr : rows[region]? = some row := Array.mem_zipIdx_iff_getElem?.1 hrow
  have hi : row[index]? = some item := Array.mem_zipIdx_iff_getElem?.1 hitem
  cases h : allowed (node ⟨region, index⟩) with
  | false => simp [h]
  | true =>
    simp only [h, Bool.not_true, Bool.false_or]
    exact List.all_eq_true.mpr (closed ⟨region, index⟩ item (by simp [hr, hi]) h)

/-- Check the actual handed and supplied capabilities and all outgoing edges in a concrete heap.
The world's private state is never inspected, so the same check works on a linked state for arbitrary worlds. -/
def accessOk (s : State W) (cells : List (Option Addr)) (allowed : HeapNode → Bool) : Bool :=
  s.world.handed.all (fun a => allowed (.obj a)) &&
    cells.all (fun cell => cell.all (fun a => allowed (.cell a))) &&
    rowsClosed s.heap .obj Obj.nodes allowed &&
    rowsClosed s.cells .cell Binding.nodes allowed

def accessOkFused (s : State W) (cells : List (Option Addr)) (allowed : HeapNode → Bool) :
    Bool :=
  s.world.handed.all (fun a => allowed (.obj a)) &&
    cells.all (fun cell => cell.all (fun a => allowed (.cell a))) &&
    rowsCheck s.heap (fun a obj => !allowed (.obj a) || obj.allNodes allowed) &&
    rowsClosed s.cells .cell Binding.nodes allowed

@[csimp]
theorem accessOk_eq_fused : @accessOk = @accessOkFused := by
  funext w s cells allowed
  simp [accessOk, accessOkFused, rowsClosed, Obj.allNodes_eq]

theorem accessOk_sound {s : State W} {cells allowed} (ok : accessOk s cells allowed = true) :
    Access cells (fun n => allowed n = true) s := by
  simp only [accessOk, Bool.and_eq_true] at ok
  obtain ⟨⟨⟨handed, supplied⟩, objects⟩, bindings⟩ := ok
  refine ⟨Array.all_eq_true_iff_forall_mem.mp handed, ?_, ?_⟩
  · intro a ha; exact List.all_eq_true.mp supplied (some a) ha
  · intro src dst hsrc edge
    cases edge with
    | obj ho hm => exact rowsClosed_edges objects ho hsrc _ hm
    | cell hc hm => exact rowsClosed_edges bindings hc hsrc _ hm

/-- Incoming regions of the linked heap. Collapsing records to regions may add paths.
It cannot lose an actual heap edge. -/
structure IncomingRegions (s : State W) where
  incoming : Std.HashMap Nat (Std.HashSet Nat)
  complete : ∀ {src dst}, Edge s src dst →
    src.addr.region ∈ incoming.getD dst.addr.region {}

def objectTargets (targets : Std.HashSet Nat) (o : Obj) : Std.HashSet Nat := Id.run do
  let mut targets := targets
  if let some proto := o.proto then
    targets := targets.insert proto.region
  for (_, p) in o.props do
    for node in p.nodes do
      targets := targets.insert node.addr.region
  if let some code := o.code then
    match code with
    | .opaque _ _ cells _ =>
      for cell in cells do
        if let some addr := cell then
          targets := targets.insert addr.region
    | code =>
      for node in code.nodes do
        targets := targets.insert node.addr.region
  for node in o.internalNodes do
    targets := targets.insert node.addr.region
  return targets

/-- The capture list of an opaque function. -/
def Obj.opaqueCells? (o : Obj) : Option (List (Option Addr)) :=
  match o.code with
  | some (.opaque _ _ cells _) => some cells
  | _ => none

/-- Whether `cells` is the list `last` (a pointer comparison when it is). -/
def sameCells (cells : List (Option Addr)) : Option (List (Option Addr)) → Bool
  | some last => withPtrEq cells last (fun _ => cells == last) (fun h => by simp [h])
  | none => false

def addRegions (rows : Array (Array α)) (collect : Std.HashSet Nat → α → Std.HashSet Nat)
    (incoming : Std.HashMap Nat (Std.HashSet Nat)) : Std.HashMap Nat (Std.HashSet Nat) := Id.run do
  let mut incoming := incoming
  for (row, src) in rows.zipIdx do
    let mut targets : Std.HashSet Nat := {}
    for item in row do
      targets := collect targets item
    for dst in targets do
      incoming := incoming.insert dst ((incoming.getD dst {}).insert src)
  return incoming

/-- `objectTargets` over a row. An opaque statement hands its functions one
capture list, often every binding of its module, so a list equal to the
previous function's adds no target and is skipped. -/
def rowTargets (row : Array Obj) : Std.HashSet Nat := Id.run do
  let mut targets : Std.HashSet Nat := {}
  let mut last : Option (List (Option Addr)) := none
  for o in row do
    match o.opaqueCells? with
    | some cells =>
      targets := objectTargets targets (if sameCells cells last then { o with code := none } else o)
      last := some cells
    | none => targets := objectTargets targets o
  return targets

/-- Each object's `allNodes p`, testing a capture list only when it is not the
previous opaque function's (`rowTargets`). -/
def rowAllNodes (p : HeapNode → Bool) :
    List Obj → Option (List (Option Addr)) → Bool
  | [], _ => true
  | o :: os, last =>
    match o.opaqueCells? with
    | some cells =>
      ({ o with code := none }.allNodes p && (sameCells cells last || o.allNodes p)) &&
        rowAllNodes p os (some cells)
    | none => o.allNodes p && rowAllNodes p os last

private theorem Obj.allNodes_split (o : Obj) (p : HeapNode → Bool) :
    o.allNodes p = ({ o with code := none }.allNodes p && o.code.toList.all (·.allNodes p)) := by
  simp [Obj.allNodes, Bool.and_assoc, Bool.and_comm, Bool.and_left_comm]

private theorem Obj.code_allNodes {o : Obj} {p : HeapNode → Bool} {cells : List (Option Addr)}
    (hc : o.opaqueCells? = some cells) :
    o.code.toList.all (·.allNodes p) = cells.all fun cell => cell.all fun a => p (.cell a) := by
  unfold Obj.opaqueCells? at hc
  split at hc
  · rename_i hcode
    cases hc
    simp [hcode, Code.allNodes]
  · cases hc

private theorem Obj.allNodes_of_cells {o : Obj} {p : HeapNode → Bool} {cells : List (Option Addr)}
    (hc : o.opaqueCells? = some cells) (rest : { o with code := none }.allNodes p = true)
    (tested : (cells.all fun cell => cell.all fun a => p (.cell a)) = true) :
    o.allNodes p = true := by
  rw [Obj.allNodes_split, Obj.code_allNodes hc, rest, tested]
  rfl

private theorem Obj.cells_of_allNodes {o : Obj} {p : HeapNode → Bool} {cells : List (Option Addr)}
    (hc : o.opaqueCells? = some cells) (ok : o.allNodes p = true) :
    (cells.all fun cell => cell.all fun a => p (.cell a)) = true := by
  rw [Obj.allNodes_split, Obj.code_allNodes hc, Bool.and_eq_true] at ok
  exact ok.2

private theorem rowAllNodes_sound {p : HeapNode → Bool} :
    ∀ {os : List Obj} {last : Option (List (Option Addr))},
      (∀ l, last = some l → (l.all fun cell => cell.all fun a => p (.cell a)) = true) →
      rowAllNodes p os last = true → ∀ o ∈ os, o.allNodes p = true
  | [], _, _, _, o, h => by cases h
  | o :: os, last, known, ok, x, hx => by
    unfold rowAllNodes at ok
    split at ok
    · rename_i cells hc
      simp only [Bool.and_eq_true, Bool.or_eq_true] at ok
      obtain ⟨⟨rest, tested⟩, tail⟩ := ok
      have cellsOk : (cells.all fun cell => cell.all fun a => p (.cell a)) = true := by
        rcases tested with same | whole
        · cases last with
          | none => simp [sameCells] at same
          | some l =>
            simp only [sameCells, withPtrEq, beq_iff_eq] at same
            subst same
            exact known _ rfl
        · exact Obj.cells_of_allNodes hc whole
      rcases List.mem_cons.mp hx with rfl | hx
      · exact Obj.allNodes_of_cells hc rest cellsOk
      · exact rowAllNodes_sound (fun l hl => by cases hl; exact cellsOk) tail x hx
    · simp only [Bool.and_eq_true] at ok
      rcases List.mem_cons.mp hx with rfl | hx
      · exact ok.1
      · exact rowAllNodes_sound known ok.2 x hx

def IncomingRegions.prepare? (s : State W) : Option (IncomingRegions s) := do
  let collectBinding := fun targets (b : Binding) =>
    b.nodes.foldl (fun targets node => targets.insert node.addr.region) targets
  let incoming := addRegions s.cells collectBinding
    (s.heap.zipIdx.foldl (init := {}) fun incoming (row, src) =>
      (rowTargets row).fold (init := incoming) fun incoming dst =>
        incoming.insert dst ((incoming.getD dst {}).insert src))
  let valid (src : Addr) (dst : HeapNode) :=
    (incoming.getD dst.addr.region {}).contains src.region
  if objects :
      s.heap.zipIdx.all (fun (row, q) => rowAllNodes (valid ⟨q, 0⟩) row.toList none) = true then
    if bindings : rowsCheck s.cells (fun a b => b.nodes.all (valid a)) = true then
      return ⟨incoming, by
        intro src dst edge
        cases edge with
        | @obj a o dst found mem =>
          have ok : o.allNodes (valid ⟨a.region, 0⟩) = true := by
            obtain ⟨row, hr, hi⟩ := Option.bind_eq_some_iff.mp found
            have rowOk := Array.all_eq_true_iff_forall_mem.mp objects (row, a.region)
              (Array.mem_zipIdx_iff_getElem?.2 hr)
            exact rowAllNodes_sound (fun _ h => by cases h) rowOk o
              (Array.mem_toList_iff.mpr (Array.mem_of_getElem? hi))
          rw [Obj.allNodes_eq] at ok
          exact List.all_eq_true.mp ok dst mem
        | cell found mem =>
          exact List.all_eq_true.mp (rowsCheck_entry bindings found) _ mem⟩
  none

theorem accessOk_iff {s : State W} {cells allowed} :
    accessOk s cells allowed = true ↔ Access cells (fun n => allowed n = true) s := by
  refine ⟨accessOk_sound, fun hs => ?_⟩
  simp only [accessOk, Bool.and_eq_true]
  refine ⟨⟨⟨Array.all_eq_true_iff_forall_mem.mpr hs.handed, List.all_eq_true.mpr ?_⟩, ?_⟩, ?_⟩
  · intro cell hc;
    cases cell with
    | none => rfl
    | some a => exact hs.supplied a hc
  · exact rowsClosed_of_edges fun _ _ ho ha _ hm => hs.closed _ _ ha (.obj ho hm)
  · exact rowsClosed_of_edges fun _ _ hc ha _ hm => hs.closed _ _ ha (.cell hc hm)

/-- The envelope excludes the changed region and every binding an allocation initializer reads. -/
structure Away (r : Nat) (R : Addr → Prop) (A : HeapNode → Prop) : Prop where
  region : ∀ node, A node → node.addr.region ≠ r
  reads : ∀ a, A (.cell a) → ¬R a

def SafeVal (A : HeapNode → Prop) (v : Val) : Prop :=
  ∀ node ∈ v.nodes, A node

theorem safeVal_obj {A : HeapNode → Prop} {a : Addr} : SafeVal A (.obj a) ↔ A (.obj a) := by
  simp [SafeVal, Val.nodes]

theorem Access.reachable {cells : List (Option Addr)} {A : HeapNode → Prop} {s : State W}
    (h : Access cells A s) {node : HeapNode} (hr : Reachable s cells node) : A node := by
  induction hr with
  | handed ha => exact h.handed _ ha
  | supplied ha => exact h.supplied _ ha
  | edge _ he ih => exact h.closed _ _ ih he

theorem access_reachable (s : State W) (cells : List (Option Addr)) :
    Access cells (Reachable s cells) s :=
  ⟨fun _ h => .handed h, fun _ h => .supplied h, fun _ _ h e => .edge h e⟩

theorem Access.value {cells : List (Option Addr)} {A : HeapNode → Prop} {s : State W}
    (h : Access cells A s) {a : Addr} {b : Binding} {v : Val} (ha : A (.cell a))
    (hb : s.cellAt a = some b) (hv : b.value = some v) : SafeVal A v := by
  intro node hn
  apply h.closed (.cell a) node ha
  apply Edge.cell hb
  simpa only [Binding.nodes, hv, Option.toList_some, List.flatMap_cons, List.flatMap_nil,
    List.append_nil] using hn

/-- Replacing an unreachable region does not introduce new reachable nodes. -/
theorem Access.put {cells : List (Option Addr)} {A : HeapNode → Prop} {s : State W} {r : Nat}
    {R : Addr → Prop} (h : Access cells A s) (away : Away r R A) (H : Array Obj)
    (C : Array Binding) : Access cells A (s.put r H C) := by
  refine ⟨h.handed, h.supplied, fun a b ha he => h.closed a b ha ?_⟩
  cases he with
  | obj ho hn =>
    have hr := away.region _ ha
    simp only [HeapNode.addr] at hr
    rw [State.objAt_put, ite_eq_right hr] at ho
    exact .obj ho hn
  | cell hc hn =>
    have hr := away.region _ ha
    simp only [HeapNode.addr] at hr
    rw [State.cellAt_put, ite_eq_right hr] at hc
    exact .cell hc hn

/-- Updating only the world's private state or its handle table does not change graph edges. -/
theorem Access.world {cells : List (Option Addr)} {A : HeapNode → Prop} {s : State W}
    (h : Access cells A s) (host : Host W) (hh : ∀ a ∈ host.handed, A (.obj a)) :
    Access cells A { s with world := host } := by
  apply h.transport hh
  intro src dst hsrc edge
  cases edge with
  | obj ho hn => exact .obj (by simpa [State.objAt] using ho) hn
  | cell hc hn => exact .cell (by simpa [State.cellAt] using hc) hn

/-- The actual state update used by `setCell`. It cannot create a binding at a missing address. -/
def State.assign (s : State W) (a : Addr) (v : Val) : State W :=
  { s with cells := s.cells.modify a.region (·.modify a.index fun b => { b with value := some v }) }

theorem State.cellAt_assign_self (s : State W) (a : Addr) (v : Val) :
    (s.assign a v).cellAt a = (s.cellAt a).map (fun b => { b with value := some v }) := by
  simp only [State.assign, State.cellAt, Array.getElem?_modify, ↓reduceIte]
  cases s.cells[a.region]? <;> simp [Array.getElem?_modify]

theorem State.cellAt_assign_other (s : State W) (a : Addr) (v : Val) (c : Addr) (hne : c ≠ a) :
    (s.assign a v).cellAt c = s.cellAt c :=
  cellAt_modify s a _ c hne

theorem State.assign_writable (s : State W) (a : Addr) (v : Val) (c : Addr)
    (h : Writable s c) : Writable (s.assign a v) c := by
  obtain ⟨old, found⟩ := h
  by_cases same : c = a
  · subst c
    exact ⟨v, by simp [State.cellAt_assign_self, found]⟩
  · exact ⟨old, (State.cellAt_assign_other _ _ _ _ same).trans found⟩

/-- Writing a reachable value into a reachable binding keeps the same closed envelope. -/
theorem Access.assign {cells : List (Option Addr)} {A : HeapNode → Prop} {s : State W}
    (h : Access cells A s) (a : Addr) (v : Val) (hv : SafeVal A v) :
    Access cells A (s.assign a v) := by
  refine ⟨h.handed, h.supplied, fun node target hn he => ?_⟩
  cases he with
  | obj ho hm => exact h.closed _ _ hn (.obj ho hm)
  | @cell c binding target hb hm =>
    by_cases hc : c = a
    · subst c
      rw [State.cellAt_assign_self] at hb
      cases hcell : s.cellAt a with
      | none => simp [hcell] at hb
      | some b =>
        simp only [hcell, Option.map_some, Option.some.injEq] at hb
        subst hb
        exact hv target (by simpa [Binding.nodes] using hm)
    · rw [State.cellAt_assign_other _ _ _ _ hc] at hb
      exact h.closed _ _ hn (.cell hb hm)

/-- The store update frames every other region and each separately protected read binding. -/
theorem State.assign_preserves {r : Nat} {R : Addr → Prop} {A : HeapNode → Prop} (away : Away r R A)
    {a : Addr} (ha : A (.cell a)) (s : State W) (v : Val) : Preserves r R s (s.assign a v) := by
  have har : a.region ≠ r := away.region _ ha
  refine ⟨rfl, ?_, fun c hc => ?_, rfl, ?_, fun _ _ _ => rfl, fun _ _ _ _ h => h,
    State.assign_writable s a v, ⟨rfl, by simp [State.assign]⟩⟩
  · simp [State.assign, Array.getElem?_modify, har]
  · apply State.cellAt_assign_other
    intro hca
    exact away.reads a ha (hca ▸ hc)
  · intro c hc
    by_cases eq : c = a
    · subst c; simpa [State.cellAt_assign_self] using hc
    · simpa [State.cellAt_assign_other _ _ _ _ eq] using hc

/-- An update outside a replaced region commutes with that replacement. -/
theorem State.assign_put {r : Nat} (s : State W) (a : Addr) (v : Val) (ha : a.region ≠ r)
    (H : Array Obj) (C : Array Binding) : (s.put r H C).assign a v = (s.assign a v).put r H C := by
  have hh : (s.cells.set! r C)[a.region]? = s.cells[a.region]? := by simp [Ne.symm ha]
  have he :
    (s.cells.set! r C).modify a.region (·.modify a.index fun b => { b with value := some v }) =
      (s.cells.modify a.region (·.modify a.index fun b => { b with value := some v })).set! r
        C := by
    rw [modify_eq_set! _ _ _ #[], modify_eq_set! _ _ _ #[], hh, set!_comm _ (Ne.symm ha)]
  simp only [State.assign, State.put]
  rw [he]

end CoreJS

end
