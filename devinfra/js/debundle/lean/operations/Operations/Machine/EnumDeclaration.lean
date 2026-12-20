module

public import Operations.Machine.Initializer
public import EsmSplit.CoreJS.Machine.MachineEnumBody

public section

namespace EsmSplit.Approaches.Operations.MachineEnumDeclaration

open CoreJS CoreJS.Machine CoreJS.OrdinaryEnum CoreJS.OrdinaryEnum.Factory

variable {w : World}

def action (p : Site) : M w Flow := do
  let _ ← alloc (closure p.env (factory p.display p.param p.body))
  let a ← alloc empty
  let _ ← newCell ⟨some (.obj a),true⟩
  modifyState (p.body.update a)
  writeVar p.env p.self (p.body.result a)
  return .normal

theorem localAction (p : Site) :
    Local (p.id+1) (fun _ => False) (action p : M w Flow) := by
  unfold action
  refine (local_alloc _).bind' fun _ => (local_alloc _).bind ?_
  rintro a ⟨s,t,hr,ha⟩
  exact (local_newCell _).bind' fun _ =>
    (p.body.update_local ((alloc_region ha).trans hr)).bind' fun _ =>
      (local_writeVar (x := p.self) (fun c h => by rw [p.linked] at h; cases h; exact p.owned) _).bind'
        fun _ => local_pure _

private theorem allocations (p : Site) (s : State w) (reg : s.region = p.id+1) (rows : p.LinkedRows s) :
    ∃ fn m a t c u, alloc (closure p.env (factory p.display p.param p.body)) s = .ok fn m ∧
      alloc empty m = .ok a t ∧ newCell ⟨some (.obj a),true⟩ t = .ok c u := by
  obtain ⟨os,objects⟩ := Option.isSome_iff_exists.mp rows.heap
  obtain ⟨bs,cells⟩ := Option.isSome_iff_exists.mp rows.cells
  have lt := (Array.getElem?_eq_some_iff.mp objects).1
  let o := closure p.env (factory p.display p.param p.body)
  let m := {s with heap := s.heap.set! s.region (os.push o)}
  have second : m.heap[m.region]? = some (os.push o) := by
    simp [m,reg,Array.set!,lt]
  let a : Addr := ⟨m.region,(os.push o).size⟩
  let t := {m with heap := m.heap.set! m.region ((os.push o).push empty)}
  refine ⟨⟨s.region,os.size⟩,m,a,t,⟨t.region,bs.size⟩,
    {t with cells := t.cells.set! t.region (bs.push ⟨some (.obj a),true⟩)},?_,?_,?_⟩
  · simp [alloc,reg,objects,m,o]
  · simp only [alloc,second]; rfl
  · have found : t.cells[t.region]? = some bs := by simpa [t,m,reg] using cells
    simp only [newCell,found]

theorem completes (p : Site) (s : State w) (reg : s.region = p.id+1) (rows : p.LinkedRows s) :
    ∃ t, action p s = .ok .normal t := by
  obtain ⟨_,_,a,_,_,u,made,object,cell⟩ := allocations p s reg rows
  have kept := ((alloc_ok made).2.trans (alloc_ok object).2).trans (newCell_ok cell).2
  have live := kept.cells _ _ rows.undef
  have unchanged (b : Body) (s : State w) : (b.update a s).cells = s.cells := by
    induction b generalizing s with
    | receiver | field | numeric => rfl
    | seq _ _ hl hr => exact (hr _).trans (hl _)
  have same : (p.body.update a u).cellAt p.cell = some ⟨some .undef,true⟩ := by
    simpa only [State.cellAt,unchanged] using live
  simp only [action,M.bind_apply,made,object,cell,modifyState,writeVar,p.linked,getState,same]
  exact ⟨_,rfl⟩

theorem reduce (p : Site) (s : State w) (reg : s.region = p.id+1) (rows : p.LinkedRows s)
    (roots : p.roots s) (fuel : Nat) (enough : p.body.cost+24 ≤ fuel) :
    Machine.execStmt fuel p.unit.env p.unit.stmt s = action p s := by
  obtain ⟨n,rfl⟩ : ∃ n, fuel = n+3+p.body.cost+6+14+1 := ⟨fuel-(p.body.cost+24),by omega⟩
  obtain ⟨_,_,a,_,_,u,made,object,cell⟩ := allocations p s reg rows
  have run := Factory.evaluates p.linked rows.undef (by omega) roots p.distinct made object cell
    [.declStmt p.env .var p.self] (n+3)
  change (Machine.run (n+3+p.body.cost+6+14)
    (.expr p.env (.call (.func (factory p.display p.param p.body))
      [.logical .or (.var p.self) (.obj [])]),[.declStmt p.env .var p.self]) >>= Ret.flow?) s = _
  rw [M.bind_apply,run,← M.bind_apply,show n+3+p.body.cost+6 = n+p.body.cost+6+3 by omega,SharedPrefix.finish]
  simp only [action,M.bind_apply,made,object,cell,modifyState]
  rfl

end EsmSplit.Approaches.Operations.MachineEnumDeclaration

end
