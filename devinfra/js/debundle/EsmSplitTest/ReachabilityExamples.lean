module

public import EsmSplit.CoreJS.Machine.Machine
public import EsmSplit.CoreJS.ReadOnceWorld
public import EsmSplit.CoreJS.Request.ConversationFrame
import Std.Data.String.ToNat

public section

namespace CoreJS

namespace ReachabilityExamples

@[expose] def external : Addr :=
  ⟨0, 0⟩

def protectedAddr : Addr :=
  ⟨1, 0⟩

def objectState (o : Obj) : State readOnceWorld where
  heap := #[#[o], #[]]
  cells := #[#[], #[]]
  region := 0
  out := #[]
  world := { state := false, handed := #[external] }
  display := []

private theorem fromHanded (o : Obj) (node : HeapNode) (h : node ∈ o.nodes) :
    Reachable (objectState o) [] node :=
  .edge (.handed (a := external) (by simp [objectState])) (.obj rfl h)

def prototypeObject : Obj :=
  { proto := some protectedAddr, props := [] }

def accessorObject : Obj :=
  { proto := none, props := [("get", .accessor (.obj protectedAddr) .undef true true)] }

def setObject : Obj :=
  { proto := none, props := [], kind := .set [.prim .undef, .obj protectedAddr] }

def capturedObject : Obj :=
  { proto := none, props := [],
    code :=
      some
        (.closure (.mk (.fixed "callback") .arrow false [] [])
          { vars := [("x", protectedAddr)], this := .undef } []) }

def capturedThisObject : Obj :=
  { proto := none, props := [],
    code :=
      some
        (.closure (.mk (.fixed "callback") .arrow false [] []) { vars := [], this := .obj protectedAddr }
          []) }

def opaqueObject : Obj :=
  { proto := none, props := [], code := some (.opaque 0 1 [some protectedAddr] false) }

/-- Prototype edges count even if no property has yet been read. -/
theorem prototype_reachable : Reachable (objectState prototypeObject) [] (.obj protectedAddr) :=
  fromHanded _ _ (by simp [prototypeObject, Obj.nodes])

/-- Accessor functions are reachable pointers, not data values that may be ignored. -/
theorem accessor_reachable : Reachable (objectState accessorObject) [] (.obj protectedAddr) :=
  fromHanded _ _ (by simp [accessorObject, Obj.nodes, Property.nodes, Val.nodes])

/-- The only path to this object is through the Set's internal entries. -/
theorem set_key_reachable : Reachable (objectState setObject) [] (.obj protectedAddr) :=
  fromHanded _ _ (by simp [setObject, Obj.nodes, Obj.setData, SetKey.val, Primitive.val, Val.nodes])

theorem closure_cell_reachable : Reachable (objectState capturedObject) [] (.cell protectedAddr) :=
  fromHanded _ _ (by simp [capturedObject, Obj.nodes, Code.nodes, Env.nodes, Val.nodes])

theorem closure_this_reachable :
    Reachable (objectState capturedThisObject) [] (.obj protectedAddr) :=
  fromHanded _ _ (by simp [capturedThisObject, Obj.nodes, Code.nodes, Env.nodes, Val.nodes])

theorem opaque_cell_reachable : Reachable (objectState opaqueObject) [] (.cell protectedAddr) :=
  fromHanded _ _ (by simp [opaqueObject, Obj.nodes, Code.nodes])

/-- Hidden closure capture prevents separation even though the request's supplied-cell list is empty. -/
theorem hidden_capture_not_away :
    ¬Away 1 (fun _ => False) (Reachable (objectState capturedObject) []) := by
  intro h
  exact h.region _ closure_cell_reachable rfl

private def hoistedProgram (kind : OpaqueHoistKind) (free : List Name) : Program :=
  Program.single [.decl .var "pivot" .undef, .opaque 17 [] [("callback", 0, kind)] free .world]

private def outsidePivot (node : HeapNode) : Bool :=
  node.addr.region != 1

/-- Region 0 holds the realm (`builtins`), several hundred objects that `outsidePivot` allows and these checks do
not exercise, so it is emptied before the check and never evaluated. -/
def linkedHoistCheck (W : World) (kind : OpaqueHoistKind) (free : List Name) :
    Option Bool :=
  let p := hoistedProgram kind free
  match link p (initialState W p.regions []) with
  | .ok _ s => some (accessOk { s with heap := s.heap.set! 0 #[] } [] outsidePivot)
  | _ => none

attribute [local cbv_opaque] builtins

-- The linker sorts a pair of statements and checks rows by their array indices.
attribute [local cbv_eval] List.mergeSort_pair

@[local cbv_eval] private theorem all_zero {α : Type} (xs : Array α) (p : α → Bool) :
    xs.all p 0 0 = true := by
  simp [Array.all_iff_forall]

@[local cbv_eval] private theorem rowsCheck_list {α : Type} (rows : Array (Array α))
    (check : Addr → α → Bool) :
    rowsCheck rows check = (rows.toList.zipIdx.all fun (row, region) =>
      row.toList.zipIdx.all fun (item, index) => check ⟨region, index⟩ item) := by
  simp only [rowsCheck, ← Array.all_toList, Array.toList_zipIdx]

@[local cbv_eval] private theorem initFunction_opaqueCons {W : World} (id code : Nat)
    (decls : List (Name × DeclKind)) (hoist : OpaqueHoist) (rest : List OpaqueHoist)
    (free : List Name) (run : OpaqueRun) (env : Env) :
    (initFunction (id, .opaque code decls (hoist :: rest) free run, env) : M W Unit) =
      inRegion id (initOpaque code (opaqueCells env decls (hoist :: rest) free) env (hoist :: rest) 1) :=
  rfl

set_option maxRecDepth 2048 in
/-- The actual linker creates a constructible opaque callback in its own region,
including its prototype cycle. Adding a capture of the pivot binding breaks separation. -/
theorem hoisted_capture_check (W : World) :
    linkedHoistCheck W (.ordinary true) [] = some true ∧
      linkedHoistCheck W (.ordinary true) ["pivot"] = some false := by
  constructor <;> cbv <;> rfl

set_option maxRecDepth 2048 in
/-- Async hoists also retain actual capture cells before any top-level body executes. -/
theorem async_hoisted_capture_check (W : World) :
    linkedHoistCheck W .asyncFn [] = some true ∧
      linkedHoistCheck W .asyncFn ["pivot"] = some false := by
  constructor <;> cbv <;> rfl

@[expose] def bindingState (value : Option Val) (mutable : Bool) : State readOnceWorld where
  heap := #[#[], #[]]
  cells := #[#[{ value, mutable }], #[]]
  region := 0
  out := #[]
  world := { state := false, handed := #[] }
  display := []

def onlyBinding (node : HeapNode) : Prop :=
  node = .cell external

private theorem bindingAccess :
    Access [some external] onlyBinding (bindingState (some (.bool false)) true) := by
  constructor
  · intro a ha; simp [bindingState] at ha
  · intro a ha
    simp only [List.mem_singleton, Option.some.injEq] at ha
    subst a; rfl
  · intro node target hn he
    change node = .cell external at hn
    subst node
    cases he with
    | cell hb
      hm =>
      have hb' : ({ value := some (.bool false), mutable := true } : Binding) = _ :=
        Option.some.inj hb
      subst hb'
      simp [Binding.nodes, Val.nodes] at hm

private theorem bindingAway : Away 1 (fun a => a.region = 1) onlyBinding := by
  constructor
  · intro node h; change node = .cell external at h; subst node; decide
  · intro a h; change HeapNode.cell a = .cell external at h; cases h; decide

/-- Object and binding nodes with the same numeric address are distinct; supplying a binding grants no object. -/
theorem same_address_not_object :
    ¬Reachable (bindingState (some (.bool false)) true) [some external] (.obj external) := by
  intro h
  have ha := bindingAccess.reachable h
  cases ha

/-- Region separation alone is insufficient: a supplied binding may be one the initializer reads. -/
theorem initializer_read_not_away :
    ¬Away 1 (fun a => a = external) (Reachable (bindingState none true) [some external]) := by
  intro h
  exact h.reads external (.supplied (by simp)) rfl

/-- This concrete separated state is covered by the actual request theorem, including mutation and returned handles. -/
theorem separated_request (req : Request) (hreq : req.bindingOrKeys = true) :
    (perform (Machine.call 0) (fun f => Machine.construct 0 f f) 0 [some external] req
          (bindingState (some (.bool false)) true)).Accessible
      [some external] onlyBinding (fun _ => True) :=
  (perform_bindingOrKeys (G := fun _ => True) bindingAway (Machine.call 0) (fun f => Machine.construct 0 f f) 0 req
    hreq).accessible _ bindingAccess ⟨by decide, trivial⟩

theorem mutable_write :
    perform (Machine.call 0) (fun f => Machine.construct 0 f f) 0 [some external] (.writeVar 0 (.prim (.bool true)))
        (bindingState (some (.bool false)) true) =
      .ok (.value (.prim .undef)) (bindingState (some (.bool true)) true) :=
  rfl

theorem immutable_write :
    perform (Machine.call 0) (fun f => Machine.construct 0 f f) 0 [some external] (.writeVar 0 (.prim (.bool true)))
        (bindingState (some (.bool false)) false) =
      .throw (.error .type "assignment to constant variable")
        (bindingState (some (.bool false)) false) :=
  rfl

theorem initialize_tdz :
    perform (Machine.call 0) (fun f => Machine.construct 0 f f) 0 [some external] (.initVar 0 (.prim (.bool true)))
        (bindingState none false) =
      .ok (.value (.prim .undef)) (bindingState (some (.bool true)) false) :=
  rfl

theorem tdz_read_caught :
    attempt (perform (Machine.call 0) (fun f => Machine.construct 0 f f) 0 [some external] (.readVar 0))
        (bindingState none false) =
      .ok (.error (.error .reference "cannot access a binding before initialization"))
        (bindingState none false) :=
  rfl

theorem forged_handle :
    perform (Machine.call 0) (fun f => Machine.construct 0 f f) 0 [some external] (.initVar 0 (.handle 0))
        (bindingState none true) =
      .unknown (.model "the world names an object it was not handed") (bindingState none true) :=
  rfl

theorem missing_binding :
    perform (Machine.call 0) (fun f => Machine.construct 0 f f) 0 [some external] (.readVar 1) (bindingState none true) =
      .unknown (.model "the world names a binding the code was not handed") (bindingState none true) :=
  rfl

def keysObject : Obj :=
  { proto := none,
    props :=
      [("z", .data .undef true true true),
        ("accessor", .accessor (.host "must not run") .undef true true),
        ("a", .data .null true true true)] }

/-- Own-key enumeration returns keys in order without executing a getter. -/
theorem keys_without_callback :
    perform (Machine.call 0) (fun f => Machine.construct 0 f f) 0 [] (.keys (.handle 0)) (objectState keysObject) =
      .ok (.keys ["z", "accessor", "a"]) (objectState keysObject) := by
  have notIndex (key : String) (c : Char) (mem : c ∈ key.toList)
      (invalid : ¬ (c.isDigit = true ∨ c = '_')) : arrayIndex? key = none := by
    have h : key.toNat? = none := by
      rw [String.toNat?_eq_none_iff, ← Bool.not_eq_true, String.isNat_iff]
      exact fun h => invalid (h.2.1 c mem)
    simp [arrayIndex?, h]
  have hz := notIndex "z" 'z' (by decide) (by decide)
  have haccessor := notIndex "accessor" 'a' (by decide) (by decide)
  have ha := notIndex "a" 'a' (by decide) (by decide)
  have hkeys : ownPropertyKeys keysObject.props = [.str "z", .str "accessor", .str "a"] := by
    simp [ownPropertyKeys, keysObject, PropertyKey.string?, hz, haccessor, ha]
  have get :
    fromW (.handle 0) (objectState keysObject) = .ok (.obj external) (objectState keysObject) := rfl
  have own :
    ownKeys (.obj external) (objectState keysObject) =
      .ok (ownPropertyKeys keysObject.props) (objectState keysObject) :=
    rfl
  simp only [perform, M.bind_apply, get, own, hkeys] <;> rfl

@[expose] def aliasState (initialized : Bool) : State readOnceWorld where
  heap := #[#[{ proto := none, props := [] }], #[]]
  cells :=
    #[#[{ value := some (.obj external), mutable := false },
        { value := if initialized then some (.obj external) else none, mutable := false }],
      #[]]
  region := 0
  out := #[]
  world := { state := false, handed := if initialized then #[external] else #[] }
  display := []

/-- A reachable object is still not a valid world handle until the interpreter has actually handed it out. -/
theorem forged_existing_object :
    perform (Machine.call 0) (fun f => Machine.construct 0 f f) 0 [some external, some ⟨0, 1⟩] (.initVar 1 (.handle 0))
        (aliasState false) =
      .unknown (.model "the world names an object it was not handed") (aliasState false) :=
  rfl

def outside (node : HeapNode) : Prop :=
  node.addr.region = 0

private theorem aliasAccess : Access [some external, some ⟨0, 1⟩] outside (aliasState false) := by
  constructor
  · intro a ha; simp [aliasState] at ha
  · intro a ha
    simp only [List.mem_cons, List.not_mem_nil, or_false, Option.some.injEq] at ha
    rcases ha with ha | ha <;> subst a <;> rfl
  · intro node target hn he
    cases he with
    | @obj a o target ho hm =>
      rcases a with ⟨region, index⟩
      change region = 0 at hn
      subst region
      cases index with
      | zero =>
        have heq : ({ proto := none, props := [] } : Obj) = o := Option.some.inj ho
        subst o
        simp [Obj.nodes] at hm
      | succ index => simp [State.objAt, aliasState] at ho
    | @cell a b target hb hm =>
      rcases a with ⟨region, index⟩
      change region = 0 at hn
      subst region
      cases index with
      | zero =>
        have heq : ({ value := some (.obj external), mutable := false } : Binding) = b :=
          Option.some.inj hb
        subst b
        simp only [Binding.nodes, Val.nodes, Option.toList_some, List.flatMap_cons,
          List.flatMap_nil, List.append_nil, List.mem_singleton] at hm
        subst target
        rfl
      | succ index =>
        cases index with
        | zero =>
          have heq : ({ value := none, mutable := false } : Binding) = b := Option.some.inj hb
          subst b
          simp [Binding.nodes] at hm
        | succ index => simp [State.cellAt, aliasState] at hb

private theorem outsideAway : Away 1 (fun a => a.region = 1) outside := by
  constructor
  · intro node hn; change node.addr.region = 0 at hn; rw [hn]; decide
  · intro a hn; change a.region = 0 at hn; rw [hn]; decide

/-- The alias-publication example starts in a separated closed envelope and retains it after all three requests. -/
theorem publish_alias_accessible :
    ((do
            let _ ← perform (Machine.call 0) (fun f => Machine.construct 0 f f) 0 [some external, some ⟨0, 1⟩] (.readVar 0)
            let _ ←
              perform (Machine.call 0) (fun f => Machine.construct 0 f f) 0 [some external, some ⟨0, 1⟩]
                  (.initVar 1 (.handle 0))
            perform (Machine.call 0) (fun f => Machine.construct 0 f f) 0 [some external, some ⟨0, 1⟩] (.readVar 1))
          (aliasState false)).Accessible
      [some external, some ⟨0, 1⟩] outside (fun _ => True) :=
  (publish_alias_frame (G := fun _ => True) outsideAway (Machine.call 0) (fun f => Machine.construct 0 f f) 0 0 1 0).accessible
    _ aliasAccess ⟨by decide, trivial⟩

/-- The composed actual requests publish one handle, store its alias, and reuse that handle on the final read. -/
theorem publish_alias :
    (do
          let _ ← perform (Machine.call 0) (fun f => Machine.construct 0 f f) 0 [some external, some ⟨0, 1⟩] (.readVar 0)
          let _ ←
            perform (Machine.call 0) (fun f => Machine.construct 0 f f) 0 [some external, some ⟨0, 1⟩] (.initVar 1 (.handle 0))
          perform (Machine.call 0) (fun f => Machine.construct 0 f f) 0 [some external, some ⟨0, 1⟩] (.readVar 1))
        (aliasState false) =
      .ok (.value (.handle 0)) (aliasState true) := by
  let handed : State readOnceWorld :=
    { aliasState false with world := { state := false, handed := #[external] } }
  have hread :
    perform (Machine.call 0) (fun f => Machine.construct 0 f f) 0 [some external, some ⟨0, 1⟩] (.readVar 0)
        (aliasState false) =
      .ok (.value (.handle 0)) handed := by
    change (toW (.obj external) >>= fun w => pure (Told.value w)) (aliasState false) = _
    rw [M.bind_apply]
    simp only [toW, aliasState, Bool.false_eq_true, ↓reduceIte, Array.findIdx?_empty]
    rfl
  have hinit :
    perform (Machine.call 0) (fun f => Machine.construct 0 f f) 0 [some external, some ⟨0, 1⟩] (.initVar 1 (.handle 0))
        handed =
      .ok (.value (.prim .undef)) (aliasState true) :=
    rfl
  have halias :
    perform (Machine.call 0) (fun f => Machine.construct 0 f f) 0 [some external, some ⟨0, 1⟩] (.readVar 1) (aliasState true) =
      .ok (.value (.handle 0)) (aliasState true) := by
    change (toW (.obj external) >>= fun w => pure (Told.value w)) (aliasState true) = _
    rw [M.bind_apply]
    simp only [toW, aliasState, ↓reduceIte, Array.findIdx?_singleton, beq_self_eq_true]
    rfl
  rw [bind_of_ok hread, bind_of_ok hinit]
  exact halias

/-- The read-once world can receive an object handle or catch a TDZ error from the
same request. Both outcomes retain the envelope for its final reply. -/
theorem readOnce_conversation {r R cells A} (away : Away r R A) (n code : Nat) (told : Told) :
    ReachFrame G r R cells A (SafeVal A) (Machine.converse n code cells told : M readOnceWorld Val) := by
  induction n generalizing told with
  | zero => exact ReachFrame.of_frames (frames_outOfFuel r R) (fun _ _ _ _ => trivial) fun _ _ _ => trivial
  | succ n ih =>
    rw [Machine.converse]
    refine conversationStep_reachFrame _ _ told ?_ ih
    rintro req ⟨seen, issued⟩
    cases seen
    · have h : req = .readVar 0 := issued.symm
      subst req
      exact perform_bindingOrKeys away _ _ _ _ rfl
    · have h : req = .done (.prim .undef) := issued.symm
      subst req
      exact reachFrame_unknown r R cells A _ _

end ReachabilityExamples

end CoreJS

end
