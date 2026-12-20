module

public import Operations.Machine.PathArray

public section

namespace EsmSplit.Approaches.Operations.MachinePathRecord

open CoreJS CoreJS.Machine CoreJS.LinkedBehavior MachinePathArray MachineProjection

variable {w : World} {r peer : Nat} {s u : State World.probe} {t : State w}

/-- Transport one local write, keeping the private state relation for
the next field's binding and property reads. -/
theorem advance {keep : Nat → Prop} {α : Type} {m : M w α} {v : α} (d : Display)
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

def fill (a : Addr) : List (String × Val) → M w Unit
  | [] => pure ()
  | (k,v) :: tail => createData a (.str k) v >>= fun _ => fill a tail

theorem localFill {a : Addr} (own : a.region = r) (fields : List (String × Val)) :
    Local r (fun _ => False) (fill a fields : M w Unit) := by
  induction fields with
  | nil => exact local_pure _
  | cons field _ ih =>
    exact (local_defineOwn own (.str field.1) _).bind' fun _ => ih

structure Input (keep : Nat → Prop) (s : State World.probe) (env : Env) (e : Expr) where
  cost : Nat
  value : Val
  read : ∀ {w} (t : State w), PreservedOn keep s t → Reads t env e cost value

def input? (keep : Nat → Prop) [DecidablePred keep] (s : State World.probe) (env : Env) (e : Expr) : Option (Input keep s env e) := do
  if let some ⟨v,hit⟩ := e.literalValue?.attach then
    return ⟨1,v,fun _ _ => Reads.literal hit⟩
  let path ← MachineProjection.path? (fun a => keep a.region) s env e
  let .isTrue safe := (inferInstance : Decidable (keep path.root.region)) | none
  return ⟨pathExtra e+1,path.value,fun t h => path.replay t (h.cells path.root safe) h.heap⟩

structure Fields (peer : Nat) (s : State World.probe) (a : Addr) (env : Env) (ps : List PropDef) where
  values : List (String × Val)
  cost : Nat
  next : State World.probe
  run : ∀ w d, fill a values (linkState w d s) = .ok () (linkState w d next)
  replay : ∀ w (_d : Display) (t : State w), Preserved peer s t → t.region = a.region →
    ∃ z, fill a values t = .ok () z ∧ ∀ n k,
      Machine.run (n+cost) (.props env a ps,k) t = Machine.run n (.props env a [],k) z

def fields? (peer : Nat) (s : State World.probe) (a : Addr) (env : Env)
    (away : Private peer a) (reg : s.region = a.region) :
    (ps : List PropDef) → Option (Fields peer s a env ps)
  | [] => some ⟨[],0,s,fun _ _ => rfl,fun _ _ t _ _ => ⟨t,rfl,fun _ _ => rfl⟩⟩
  | .init (.str text) rhs :: ps => do
    let ⟨key,decoded⟩ ← text.toString?.attach
    let v ← input? (privateRegion peer) s env rhs
    match made : createData a (.str key) v.value s with
    | .ok () mid =>
      let .isTrue nextReg := (inferInstance : Decidable (mid.region = a.region)) | none
      let rest ← fields? peer mid a env away nextReg ps
      return ⟨(key,v.value) :: rest.values,v.cost+5+rest.cost,rest.next,by
        intro w d
        rw [fill,M.bind_apply,createData_from_probe away.1 made w d]
        exact rest.run w d,by
        intro w d t holds region
        obtain ⟨z,wrote,next,inside,_⟩ := advance (m := createData a (.str key) v.value) d away reg (local_defineOwn rfl (.str key) _)
          (createData_from_probe away.1 made w d) holds region
        obtain ⟨final,done,tail⟩ := rest.replay w d z next inside
        refine ⟨final,?_,?_⟩
        · rw [fill,M.bind_apply,wrote]
          exact done
        intro n k
        rw [MachineObject.initStep decoded (fun k n => v.read t holds k n) wrote,
          ite_eq_right (by omega),show n+(v.cost+5+rest.cost)-(v.cost+5) = n+rest.cost by omega]
        exact tail n k⟩
    | _ => none
  | _ => none

def publish (env : Env) (kind : DeclKind) (x : Name) (fields : List (String × Val)) : M w Flow :=
  alloc { proto := some objectProto, props := [] } >>= fun a =>
    fill a fields >>= fun _ =>
      (if kind == .var then writeVar env x (.obj a) else initVar env x (.obj a)) >>= fun _ => pure .normal

theorem localPublish {env : Env} {x : Name} (kind : DeclKind) (fields : List (String × Val))
    (own : ∀ c, env.vars.lookup x = some c → c.region = r) :
    Local r (fun _ => False) (publish env kind x fields : M w Flow) := by
  unfold publish
  refine (local_alloc _).bind ?_
  rintro a ⟨_,_,reg,made⟩
  refine (localFill ((alloc_region made).trans reg) fields).bind' fun _ =>
    Local.bind' ?_ (fun _ => local_pure _)
  split
  · exact local_writeVar own _
  · exact local_initVar own _

theorem reduce {env : Env} {a : Addr} {ps : List PropDef} {mid : State World.probe}
    (fields : Fields peer mid a env ps) (kind : DeclKind) (x : Name)
    (away : Private peer a) (reg : s.region = a.region)
    (made : alloc { proto := some objectProto, props := [] } s = .ok a mid)
    (holds : Preserved peer s t) (region : t.region = a.region) (n : Nat) :
    Machine.execStmt (n+5+fields.cost+2) env (.decl kind x (.obj ps)) t =
      publish env kind x fields.values t := by
  have linked := wi_alloc (display := []) w { proto := some objectProto, props := [] } s
  rw [made,transportResult] at linked
  obtain ⟨z,allocated,next,inside,_⟩ := advance [] away reg (local_alloc _) linked holds region
  obtain ⟨final,done,rest⟩ := fields.replay w [] z next inside
  rw [MachineObject.objectRun allocated, M.bind_apply, rest]
  unfold publish
  rw [M.bind_apply, allocated]
  change _ = (fill a fields.values >>= _) z
  rw [M.bind_apply,done]
  exact congrFun (SharedPrefix.finish env kind x (.obj a) n) final

def plan? (peer : Nat) (s : State World.probe) : (u : LinkedUnit) → Option (Plan peer s u)
  | (id,.decl kind x (.obj ps),env) => do
    let ⟨dest,bound⟩ ← (env.vars.lookup x).attach
    let .isTrue own := (inferInstance : Decidable (dest.region = id+1)) | none
    guard (s.cellAt dest).isSome
    match made : alloc { proto := some objectProto, props := [] } {s with region := id+1} with
    | .ok a t =>
      let .isTrue away := (inferInstance : Decidable (Private peer a)) | none
      let .isTrue inside := (inferInstance : Decidable (t.region = a.region)) | none
      let fields ← fields? peer t a env away inside ps
      let ⟨_,written⟩ ← MachineObject.publish? fields.next kind env x dest (.obj a) bound
      return ⟨fields.cost+7,{fields.next.assign dest (.obj a) with region := 0},by
        intro w
        refine ⟨publish env kind x fields.values, localPublish kind _ ?_, ?_, ?_⟩
        · intro c eq
          rw [bound] at eq
          cases eq
          exact own
        · intro d
          have linked := wi_alloc (display := d) w { proto := some objectProto, props := [] }
            {s with region := id+1}
          rw [made,transportResult] at linked
          change alloc _ {linkState w d s with region := id+1} = .ok a (linkState w d t) at linked
          rw [CoreJS.inRegion_result]
          simp only [LinkedUnit.id,publish,M.bind_apply,linked,fields.run w d,written w d]
          rfl
        · intro z holds _ fuel enough
          obtain ⟨n,rfl⟩ : ∃ n, fuel = n+5+fields.cost+2 := ⟨fuel-(fields.cost+7),by omega⟩
          have same := reduce fields kind x (t := {z with region := id+1}) away
            (alloc_region made).symm made ⟨holds.kept⟩ (alloc_region made).symm n
          simp only [CoreJS.inRegion_result,LinkedUnit.id,LinkedUnit.env,LinkedUnit.stmt,same]⟩
    | _ => none
  | _ => none

end EsmSplit.Approaches.Operations.MachinePathRecord

end
