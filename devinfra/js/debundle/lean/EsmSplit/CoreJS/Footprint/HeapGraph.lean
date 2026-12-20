module

public import EsmSplit.CoreJS.Footprint.HeapNode
public import EsmSplit.CoreJS.State

@[expose] public section

/-! Heap edges and the objects and values they retain. This vocabulary is independent of execution semantics. -/

namespace CoreJS

variable {W : World}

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

end CoreJS

end
