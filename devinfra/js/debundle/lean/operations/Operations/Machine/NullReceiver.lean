module

public import Operations.Machine.NestedArray
public import EsmSplit.CoreJS.AllocationShape
public import EsmSplit.CoreJS.Footprint.Frame
public import EsmSplit.CoreJS.FreshReceiver
public import EsmSplit.CoreJS.Machine.MachineExpression

public section

namespace EsmSplit.Approaches.Operations.MachineNullReceiver

open CoreJS CoreJS.Machine CoreJS.FreshPropertyWrite CoreJS.LinkedBehavior

variable {w : World} {s t u : State w} {env : Env} {a : Addr}

theorem literalStep (made : allocate s = .ok a t) :
    Evaluates s env literal 7 (.obj a) t := by
  obtain ⟨b,mid,allocates,rest⟩ := bind_ok made
  obtain ⟨_,_,initialized,eq⟩ := bind_ok rest
  cases eq
  intro k n
  let enter : M w Next := do
    let addr ← alloc emptyObject
    pure (.props env addr [.proto .null], [.objectDone addr])
  change ((Next.over k <$> guarded enter) >>= Machine.run (n+6)) s = _
  simp only [enter,map_eq_pure_bind,guarded,attempt,M.bind_apply,allocates]
  change ((Next.over (.propsRest env a [] :: .objectDone a :: k) <$> guarded (do
    initializeObj a withoutPrototype
    give .unit)) >>= Machine.run (n+3)) mid = _
  simp only [map_eq_pure_bind,guarded,attempt,M.bind_apply,initialized]
  rfl

theorem receiver (made : allocate s = .ok a t) :
    t.objAt a = some (withoutPrototype emptyObject) ∧ a.region = s.region := by
  obtain ⟨b,mid,allocates,rest⟩ := bind_ok made
  obtain ⟨unit,final,initialized,eq⟩ := bind_ok rest
  cases eq
  cases unit
  have same : a.region = mid.region := by
    unfold alloc at allocates
    split at allocates <;> cases allocates
    rfl
  rw [initializeObj, if_pos same] at initialized
  exact ⟨modifyObj_self (alloc_objAt allocates) initialized,alloc_region allocates⟩

theorem assignment {text : JSString} {key : String} {value : JSString}
    (decoded : text.toString? = some key) (made : allocate s = .ok a t)
    (put : writeObj a (insertField (.str key) (.str value)) t = .ok () u) :
    Evaluates s env (expression text value) 15 (.str value) u := by
  refine Evaluates.assignMember (literalStep made) (j := 1) (fun _ _ => rfl) ?_
  intro n
  rw [firstWrite _ decoded value (receiver made).1]
  exact put

def replay {peer r : Nat} {src mid final : State World.probe} {text value : JSString} {key : String}
    (decoded : text.toString? = some key) (away : r ≠ 0 ∧ r ≠ peer+1) (reg : src.region = r)
    (made : allocate src = .ok a mid) (inside : mid.region = r)
    (put : writeObj a (insertField (.str key) (.str value)) mid = .ok () final) (last : final.region = r) :
    MachineNestedArray.Replay peer r src (.expr env (expression text value)) (.val (.str value)) := by
  let f := insertField (.str key) (.str value)
  have own := (receiver made).2.trans reg
  have start (w : World) (d : Display) :
      allocate (linkState w d src) = .ok a (linkState w d mid) := by
    have eq : WorldIndependent w d allocate allocate :=
      (wi_alloc w emptyObject).bind fun addr => (wi_initializeObj w addr withoutPrototype).bind fun _ => wi_pure w addr
    have h := eq src
    rw [made,transportResult] at h
    exact h
  have written (w : World) (d : Display) :
      writeObj a f (linkState w d mid) = .ok () (linkState w d final) := by
    have nz : a.region ≠ 0 := own ▸ away.1
    rw [writeObj_of_region nz] at put ⊢
    cases put
    rfl
  refine ⟨15,final,last,fun _ => allocate >>= fun _ => writeObj a f,
    fun _ => local_allocate.bind' fun _ => local_writeObj own f,?_,?_⟩
  · intro w d
    simp only [M.bind_apply,start,written]
  intro w d t kept region
  obtain ⟨u,allocates,next,inside',_⟩ := MachinePathRecord.advance d away reg local_allocate (start w d) kept region
  obtain ⟨z,done,stable,ok,_⟩ := MachinePathRecord.advance d away inside (local_writeObj own f)
    (written w d) next inside'
  refine ⟨z,?_,stable,ok,fun n k => assignment decoded allocates done k n⟩
  simp only [M.bind_apply,allocates,done]

def plan? (peer : Nat) (s : State World.probe) :
    (u : LinkedUnit) → Option (MachinePathArray.Plan peer s u)
  | (id,.decl kind x (.assign (.member (.obj [.proto .null]) (.str text)) (.str value)),env) => do
    let ⟨key,decoded⟩ ← text.toString?.attach
    let .isTrue diff := (inferInstance : Decidable (id+1 ≠ peer+1)) | none
    match made : allocate {s with region := id+1} with
    | .ok a mid =>
      let .isTrue inside := (inferInstance : Decidable (mid.region = id+1)) | none
      match put : writeObj a (insertField (.str key) (.str value)) mid with
      | .ok () final =>
        let .isTrue last := (inferInstance : Decidable (final.region = id+1)) | none
        MachineNestedArray.publish? (s := s) kind x
          (replay decoded ⟨Nat.succ_ne_zero _,diff⟩ rfl made inside put last)
      | _ => none
    | _ => none
  | _ => none

end EsmSplit.Approaches.Operations.MachineNullReceiver

end
