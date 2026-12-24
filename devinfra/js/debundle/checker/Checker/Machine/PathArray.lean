module

public import Checker.Machine.DenseSpread
public import Checker.Machine.Projection
public import Checker.Machine.Object
public import Checker.Ordered.Execution

public section

namespace Debundle.Checker.MachinePathArray

open CoreJS CoreJS.Machine CoreJS.LinkedBehavior MachineProjection

variable {w : World} {s : State World.probe} {env : Env}

abbrev privateRegion (peer r : Nat) := r ≠ 0 ∧ r ≠ peer+1

abbrev Private (peer : Nat) (a : Addr) := privateRegion peer a.region

structure PreservedOn (keep : Nat → Prop) (s : State World.probe) (t : State w) : Prop where
  kept : ∀ r, keep r → t.cells[r]? = s.cells[r]? ∧ t.heap[r]? = s.heap[r]?

theorem PreservedOn.cells {keep} {t : State w} (h : PreservedOn keep s t) (a : Addr)
    (ok : keep a.region) : t.cellAt a = s.cellAt a := by
  unfold State.cellAt
  rw [(h.kept a.region ok).1]

theorem PreservedOn.heap {keep} {t : State w} (h : PreservedOn keep s t) (a : Addr)
    (ok : keep a.region) : t.objAt a = s.objAt a := by
  unfold State.objAt
  rw [(h.kept a.region ok).2]

/-- Transport one local write, keeping the private state relation for
the next field's binding and property reads. -/
theorem advance {t : State w} {r : Nat} {u : State World.probe} {keep : Nat → Prop} {α : Type} {m : M w α} {v : α} (d : Display)
    (away : keep r) (own : s.region = r)
    (loc : Local r (fun _ => False) m)
    (hit : m (linkState w d s) = .ok v (linkState w d u))
    (before : PreservedOn keep s t) (reg : t.region = r) :
    ∃ z, m t = .ok v z ∧ PreservedOn keep u z ∧ z.region = r ∧ u.region = r := by
  have eq := before.kept r away
  have sees : Sees r (fun _ => False) (linkState w d s) t :=
    ⟨own,reg,eq.2.symm,eq.1.symm,by simp⟩
  obtain ⟨heap,cells,wrote,ran⟩ := loc _ _ _ _ sees hit
  refine ⟨_,ran,?_,reg,?_⟩
  · constructor
    intro i keptRegion
    change _ = (linkState w d u).cells[i]? ∧ _ = (linkState w d u).heap[i]?
    rw [wrote]
    by_cases same : r = i
    · subst i
      have kept := sees.put heap cells
      exact ⟨kept.cells.symm,kept.heap.symm⟩
    simp only [State.put,set!_getElem?,same,↓reduceIte]
    exact before.kept i keptRegion
  · change (linkState w d u).region = r
    rw [wrote]
    exact own

/-- Evaluate the operand with ordinary GetValue and arithmetic laws.
Every read, including intermediate receivers, must be inside the frame. -/
structure Input (keep : Nat → Prop) (s : State World.probe) (env : Env) (e : Expr) where
  cost : Nat
  value : Val
  read : ∀ {w} (t : State w), PreservedOn keep s t → Reads t env e cost value

def input? (keep : Nat → Prop) [DecidablePred keep] (s : State World.probe) (env : Env) (e : Expr)
    (lookup : Lookup env := MachineProjection.direct env) :
    Option (Input keep s env e) := do
  let operand ← derive? (fun a => keep a.region) [] [] s env e lookup
  let .isTrue safe := (inferInstance : Decidable (∀ a ∈ operand.cells, keep a.region)) | none
  return ⟨operand.cost, operand.value, fun _ h =>
    operand.derivation.replay (by simp [StableIntrinsic.Worlds]) (fun a mem => h.cells a (safe a mem)) fun
      | .object a, ok => h.heap a ok
      | .rootAbsent _, listed => (List.not_mem_nil listed).elim⟩

structure Arguments (keep : Nat → Prop) (s : State World.probe) (env : Env) (es : List Expr) (native : Bool) where
  values : List Val
  frames : Nat
  need : Nat
  run : ∀ {w} (t : State w), PreservedOn keep s t → (native → NativeArrayIteration t) → ∀ n k, need ≤ n →
    Machine.run (n+frames+1) (.args env es,k) t =
      Machine.run n (.ret (.vals values),k) t

def check? (keep : Nat → Prop) [DecidablePred keep] (s : State World.probe) (env : Env) (native : Bool) :
    (es : List Expr) → Option (Arguments keep s env es native)
  | [] => some ⟨[],0,0,fun _ _ _ _ _ _ => rfl⟩
  | .spreadArg (.var x) :: es => do
    let .isTrue enabled := (inferInstance : Decidable (native = true)) | none
    let path ← MachineProjection.path? (fun a => keep a.region) s env (.var x)
    let .isTrue safe := (inferInstance : Decidable (keep path.root.region)) | none
    match value : path.value with
    | .obj a =>
      let .isTrue away := (inferInstance : Decidable (keep a.region ∧ a.region ≠ 0)) | none
      let ⟨o,found⟩ ← (s.objAt a).attach
      let snapshot ← denseStringSnapshot? o
      let tail ← check? keep s env native es
      return ⟨snapshot.texts.map Val.str ++ tail.values,tail.frames+4,
        max (snapshot.texts.length+1) tail.need,by
        intro w t holds iteration n k enough
        have read := path.replay t (holds.cells path.root safe) holds.heap
        rw [value] at read
        rw [show n+(tail.frames+4)+1 = n+1+tail.frames+1+1+1+1 by omega]
        change Machine.run (n+1+tail.frames+1+1+(pathExtra (.var x)+1))
          (.expr env (.var x),.argHead env true es :: k) t = _
        rw [read, MachineDenseSpread.spreadHead _ _ _ _ _ _ _
          (snapshot.iterate ((holds.heap a away.1).trans found) (iteration enabled) _ _),
          ite_eq_left (by omega), tail.run t holds iteration _ _ (by omega)]
        match tail.values with
        | [] | [_] | _ :: _ :: _ => rfl⟩
    | _ => none
  | e :: es => do
    let .isTrue plain := (inferInstance : Decidable (e.argument.1 = false)) | none
    have same : e.argument.2 = e := by cases e <;> first | rfl | contradiction
    let tail ← check? keep s env native es
    let item ← input? keep s env e
    return ⟨item.value :: tail.values,tail.frames+item.cost+3,tail.need,by
      intro w t holds iteration n k enough
      have read := item.read t holds
      rw [show n+(tail.frames+item.cost+3)+1 = n+1+tail.frames+1+1+item.cost+1 by omega]
      change Machine.run (n+1+tail.frames+1+1+item.cost)
        (.expr env e.argument.2,.argHead env e.argument.1 es :: k) t = _
      rw [plain,same, read]
      change Machine.run (n+1+tail.frames+1) (.args env es,.argTail [item.value] :: k) t = _
      rw [tail.run t holds iteration _ _ (by omega)]
      match tail.values with
      | [] | [_] | _ :: _ :: _ => rfl⟩

def publish (env : Env) (kind : DeclKind) (x : Name) (values : List Val) : M w Flow :=
  alloc (arrayObject values) >>= fun a =>
    (if kind == .var then writeVar env x (.obj a) else initVar env x (.obj a)) >>= fun _ => pure .normal

theorem reduce {keep es native} (args : Arguments keep s env es native) (kind : DeclKind) (x : Name)
    {t : State w} (holds : PreservedOn keep s t) (iteration : native → NativeArrayIteration t)
    (n : Nat) (enough : args.need ≤ n+4) :
    Machine.execStmt (n+4+args.frames+1+2) env (.decl kind x (.arr es)) t =
      publish env kind x args.values t := by
  change (Machine.run (n+4+args.frames+1) (.args env es, [.arrayDone,.declStmt env kind x]) >>= Ret.flow?) t = _
  rw [M.bind_apply, args.run t holds iteration _ _ enough, ← M.bind_apply, OrderedMachine.arrayValuesKind, OrderedMachine.arrayRun, bind_assoc]
  unfold publish
  exact congrFun (M.bind_congr (Eq.refl (alloc (arrayObject args.values) : M w Addr))
    fun a => SharedPrefix.finish env kind x (.obj a) n) t

theorem localPublish {x : Name} {r : Nat} (kind : DeclKind) (vs : List Val)
    (own : ∀ c, env.vars.lookup x = some c → c.region = r) :
    Local r (fun _ => False) (publish env kind x vs : M w Flow) := by
  unfold publish
  refine (local_alloc _).bind' fun a => Local.bind' ?_ (fun _ => local_pure _)
  split
  · exact local_writeVar own _
  · exact local_initVar own _

structure PlanOn (keep : Nat → Prop) (s : State World.probe) (u : LinkedUnit) (native : Bool := false) where
  ticks : Nat
  next : State World.probe
  proof : ∀ w, ∃ act : M w Flow, Local (u.id+1) (fun _ => False) act ∧
    (∀ d, CoreJS.inRegion u.id act (linkState w d s) = .ok .normal (linkState w d next)) ∧
    (∀ (t : State w), PreservedOn keep s t → (native → NativeArrayIteration t) → ∀ n, ticks ≤ n →
      CoreJS.inRegion u.id act t = CoreJS.inRegion u.id (Machine.execStmt n u.env u.stmt) t)

def planOn? (native : Bool) (keep : Nat → Prop) [DecidablePred keep] (s : State World.probe) : (u : LinkedUnit) → Option (PlanOn keep s u native)
  | (id,.decl kind x (.arr es),env) => do
    let ⟨dest,bound⟩ ← (env.vars.lookup x).attach
    let .isTrue own := (inferInstance : Decidable (dest.region = id+1)) | none
    guard (s.cellAt dest).isSome
    let args ← check? keep s env native es
    match made : alloc (arrayObject args.values) {s with region := id+1} with
    | .ok a t =>
      let ⟨_,written⟩ ← MachineObject.publish? t kind env x dest (.obj a) bound
      return ⟨args.need+args.frames+7,{t.assign dest (.obj a) with region := 0},by
        intro w
        refine ⟨publish env kind x args.values, localPublish kind _ ?_, ?_, ?_⟩
        · intro c eq
          rw [bound] at eq
          cases eq
          exact own
        · intro d
          have linked := wi_alloc (display := d) w (arrayObject args.values) {s with region := id+1}
          rw [made, transportResult] at linked
          change alloc _ {linkState w d s with region := id+1} = .ok a (linkState w d t) at linked
          rw [CoreJS.inRegion_result]
          simp only [LinkedUnit.id, publish, M.bind_apply, linked, written w d]
          rfl
        · intro z holds iteration fuel enough
          obtain ⟨n,rfl⟩ : ∃ n, fuel = n+4+args.frames+1+2 := ⟨fuel-(args.frames+7),by omega⟩
          have same := reduce args kind x (t := {z with region := id+1}) ⟨holds.kept⟩ iteration n (by omega)
          simp only [CoreJS.inRegion_result,LinkedUnit.id,LinkedUnit.env,LinkedUnit.stmt,same]⟩
    | _ => none
  | _ => none

abbrev Preserved (peer : Nat) (s : State World.probe) (t : State w) := PreservedOn (privateRegion peer) s t
abbrev Plan (peer : Nat) (s : State World.probe) (u : LinkedUnit) (native : Bool := false) :=
  PlanOn (privateRegion peer) s u native

end Debundle.Checker.MachinePathArray

end
