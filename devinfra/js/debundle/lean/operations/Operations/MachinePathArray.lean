module

public import Operations.MachineDenseSpread
public import Operations.MachineProjection
public import Operations.MachineObject
public import Operations.OrderedExecution

public section

namespace EsmSplit.Approaches.Operations.MachinePathArray

open CoreJS CoreJS.Machine CoreJS.LinkedBehavior MachineProjection

variable {w : World} {s : State World.probe} {env : Env}

abbrev Private (peer : Nat) (a : Addr) := a.region ≠ 0 ∧ a.region ≠ peer+1

structure Preserved (peer : Nat) (s : State World.probe) (t : State w) : Prop where
  kept : ∀ r, r ≠ 0 → r ≠ peer+1 → t.cells[r]? = s.cells[r]? ∧ t.heap[r]? = s.heap[r]?

theorem Preserved.cells {peer} {t : State w} (h : Preserved peer s t) (a : Addr)
    (ok : Private peer a) : t.cellAt a = s.cellAt a := by
  unfold State.cellAt
  rw [(h.kept a.region ok.1 ok.2).1]

theorem Preserved.heap {peer} {t : State w} (h : Preserved peer s t) (a : Addr)
    (ok : Private peer a) : t.objAt a = s.objAt a := by
  unfold State.objAt
  rw [(h.kept a.region ok.1 ok.2).2]

structure Arguments (peer : Nat) (s : State World.probe) (env : Env) (es : List Expr) (native : Bool) where
  values : List Val
  frames : Nat
  need : Nat
  run : ∀ {w} (t : State w), Preserved peer s t → (native → NativeArrayIteration t) → ∀ n k, need ≤ n →
    Machine.run (n+frames+1) (.args env es,k) t =
      Machine.run n (.ret (.vals values),k) t

def check? (peer : Nat) (s : State World.probe) (env : Env) (native : Bool) :
    (es : List Expr) → Option (Arguments peer s env es native)
  | [] => some ⟨[],0,0,fun _ _ _ _ _ _ => rfl⟩
  | .spreadArg (.var x) :: es => do
    let .isTrue enabled := (inferInstance : Decidable (native = true)) | none
    let path ← MachineProjection.path? (Private peer) s env (.var x)
    let .isTrue safe := (inferInstance : Decidable (Private peer path.root)) | none
    match value : path.value with
    | .obj a =>
      let .isTrue away := (inferInstance : Decidable (Private peer a)) | none
      let ⟨o,found⟩ ← (s.objAt a).attach
      let snapshot ← denseStringSnapshot? o
      let tail ← check? peer s env native es
      return ⟨snapshot.texts.map Val.str ++ tail.values,tail.frames+4,
        max (snapshot.texts.length+1) tail.need,by
        intro w t holds iteration n k enough
        have read := path.replay t (holds.cells path.root safe) holds.heap
        rw [value] at read
        rw [show n+(tail.frames+4)+1 = n+1+tail.frames+1+1+1+1 by omega]
        change Machine.run (n+1+tail.frames+1+1+(pathExtra (.var x)+1))
          (.expr env (.var x),.argHead env true es :: k) t = _
        rw [read, MachineDenseSpread.spreadHead _ _ _ _ _ _ _
          (snapshot.iterate ((holds.heap a away).trans found) (iteration enabled) _ _),
          ite_eq_left (by omega), tail.run t holds iteration _ _ (by omega)]
        match tail.values with
        | [] | [_] | _ :: _ :: _ => rfl⟩
    | _ => none
  | e :: es => do
    let .isTrue plain := (inferInstance : Decidable (e.argument.1 = false)) | none
    have same : e.argument.2 = e := by cases e <;> first | rfl | contradiction
    let tail ← check? peer s env native es
    if let some ⟨v,hit⟩ := e.literalValue?.attach then
      return ⟨v :: tail.values,tail.frames+4,tail.need,by
        intro w t holds iteration n k enough
        rw [show n+(tail.frames+4)+1 = n+1+tail.frames+1+1+2 by omega,
          OrderedMachine.literalHead hit,tail.run t holds iteration _ _ (by omega)]
        match tail.values with
        | [] | [_] | _ :: _ :: _ => rfl⟩
    let path ← MachineProjection.path? (Private peer) s env e
    let .isTrue safe := (inferInstance : Decidable (Private peer path.root)) | none
    return ⟨path.value :: tail.values,tail.frames+(pathExtra e+1)+3,tail.need,by
      intro w t holds iteration n k enough
      have read := path.replay t (holds.cells path.root safe) holds.heap
      rw [show n+(tail.frames+(pathExtra e+1)+3)+1 = n+1+tail.frames+1+1+(pathExtra e+1)+1 by omega]
      change Machine.run (n+1+tail.frames+1+1+(pathExtra e+1))
        (.expr env e.argument.2,.argHead env e.argument.1 es :: k) t = _
      rw [plain,same, read]
      change Machine.run (n+1+tail.frames+1) (.args env es,.argTail [path.value] :: k) t = _
      rw [tail.run t holds iteration _ _ (by omega)]
      match tail.values with
      | [] | [_] | _ :: _ :: _ => rfl⟩

def publish (env : Env) (kind : DeclKind) (x : Name) (values : List Val) : M w Flow :=
  alloc (arrayObject values) >>= fun a =>
    (if kind == .var then writeVar env x (.obj a) else initVar env x (.obj a)) >>= fun _ => pure .normal

theorem reduce {peer es native} (args : Arguments peer s env es native) (kind : DeclKind) (x : Name)
    {t : State w} (holds : Preserved peer s t) (iteration : native → NativeArrayIteration t)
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

structure Plan (peer : Nat) (s : State World.probe) (u : LinkedUnit) (native : Bool := false) where
  ticks : Nat
  next : State World.probe
  proof : ∀ w, ∃ act : M w Flow, Local (u.id+1) (fun _ => False) act ∧
    (∀ d, CoreJS.inRegion u.id act (linkState w d s) = .ok .normal (linkState w d next)) ∧
    (∀ (t : State w), Preserved peer s t → (native → NativeArrayIteration t) → ∀ n, ticks ≤ n →
      CoreJS.inRegion u.id act t = CoreJS.inRegion u.id (Machine.execStmt n u.env u.stmt) t)

def planFor? (native : Bool) (peer : Nat) (s : State World.probe) : (u : LinkedUnit) → Option (Plan peer s u native)
  | (id,.decl kind x (.arr es),env) => do
    let ⟨dest,bound⟩ ← (env.vars.lookup x).attach
    let .isTrue own := (inferInstance : Decidable (dest.region = id+1)) | none
    guard (s.cellAt dest).isSome
    let args ← check? peer s env native es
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

def plan? := planFor? false

end EsmSplit.Approaches.Operations.MachinePathArray

end
