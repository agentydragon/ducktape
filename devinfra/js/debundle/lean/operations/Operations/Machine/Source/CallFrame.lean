module

public import Operations.Machine.Source.Read
import EsmSplit.CoreJS.Machine.MachineCall

@[expose] public section

namespace EsmSplit.Approaches.Operations.SourceCallFrame

open CoreJS SourceReadFrame

variable {W : World} {rows : List Nat} {s : State W} {r : Nat}

/-- Constrain writes only on success, so an intervening call need not be total. -/
def Bounded (rows : List Nat) (s : State W) (m : M W α) : Prop :=
  ∀ v t, m s = .ok v t → Kept rows s t

theorem confined {m : M W α} (away : r ∉ rows) (here : s.region = r)
    (frame : Local r (fun _ => True) m) : Bounded rows s m := by
  exact fun _ _ ran => Kept.ofLocal away here frame ran

theorem init_kept {t : State W} {env : Env} {x : Name} {dest : Addr} {v : Val}
    (slot : env.vars.lookup x = some dest) (away : dest.region ∉ rows)
    (ran : initVar env x v s = .ok () t) : Kept rows s t := by
  simp only [initVar, slot, setCell] at ran
  cases ran
  refine ⟨?_, fun _ _ => rfl, rfl⟩
  intro a ha
  have diff : a.region ≠ dest.region := fun eq => away (eq ▸ ha)
  simp [State.cellAt, Array.getElem?_modify, Ne.symm diff]

/-- A single return has no block declarations. Even implicit arguments and
new.target bindings stay in the caller's allocation region. -/
theorem entry_local (name : DisplayName) (params : List Name) (e : Expr)
    (site : Option (Nat × Nat)) (closed : Env) (args : List Val) :
    Local r (fun _ => True) (enterFunction (.mk name .normal false params [.ret e] site)
      closed .undef args : M W Env) := by
  unfold enterFunction strictArgumentsBindings
  have implicit : Local r (fun _ => True)
      ((if !FuncKind.normal.isArrow && (freeStmts [.ret e]).contains "arguments" then do
        let a ← alloc (strictArgumentsObject args)
        pure [("arguments", { value := some (.obj a), mutable := true : CoreJS.Binding })]
      else pure []) : M W (List (Name × CoreJS.Binding))) := by
    split
    · exact (local_alloc _).bind' fun _ => local_pure _
    · exact local_pure _
  refine implicit.bind' fun supplied => ?_
  change Local r (fun _ => True)
    ((pure (fixedParameterBindings params args) >>= fun ps =>
      declare { closed with this := .undef }
        (((ps ++ ((varNamesOf [.ret e]).eraseDups.filter (!params.contains ·)).map
          fun x => (x, ({ value := some .undef, mutable := true } : CoreJS.Binding))) ++ supplied) ++
          newTargetBindings (.mk name .normal false params [.ret e] site) .undef) >>= fun env =>
        enterBlock env [.ret e]) : M W Env)
  refine (local_pure _).bind' fun _ => (local_declare _ _).bind' fun env => ?_
  have empty : enterBlock (W := W) env [.ret e] = pure env := by cases env; rfl
  rw [empty]
  exact local_pure _

open Machine MachineRegion in
/-- The return and statement-list frames cannot catch a throw. On success
they pass the value back to the caller without changing the store. -/
theorem return_local {R : Addr → Prop} {inner : Env} {e : Expr}
    (operand : Operand W r R inner e) (n : Nat) :
    Local r R (((Machine.run n (.stmts inner [.ret e], []) >>= Ret.flow?) >>=
      Flow.functionResult) : M W Val) := by
  have body : Local r R (Machine.run n (.stmts inner [.ret e], []) : M W Ret) := by
    match n with
    | 0 | 1 => exact local_outOfFuel
    | m+2 =>
      have empty : Uncaught W [] := by
        intro fuel err s v t
        cases fuel <;> intro h <;> cases h
      have frames := (empty.cons (.stmtsRest inner []) (fun _ _ => rfl)).cons .retStmt (fun _ _ => rfl)
      refine operand frames ?_ m
      intro fuel v
      match fuel with
      | 0 | 1 | 2 => exact local_outOfFuel
      | _+3 => exact local_pure _
  have flow := body.bind' (f := Ret.flow?) (fun v => by
    cases v <;> first | exact local_unknown _ | exact local_pure _)
  exact flow.bind' fun v => by cases v <;> exact local_pure _

/-- Inspect the live closure and enter it with the actual arguments. Only
writes matter here, so the excluded read region is above every allocated
cell. The same certificate works at any call budget. -/
def machineCall? (rows : List Nat) (s : State W) (callee : Addr) (args : List Val) :
    Option (PLift (∀ n, Bounded rows s (Machine.call n (.obj callee) .undef args))) := do
  if away : s.region ∉ rows then
    match found : s.objAt callee with
    | some o =>
      if plain : o.proxy = none then
        match code : o.code with
        | some (.closure (.mk name .normal false params [.ret e] site) closed []) =>
          match entered : enterFunction (.mk name .normal false params [.ret e] site)
              closed .undef args .undef s with
          | .ok inner u =>
            let ⟨allWorlds⟩ ← MachineRegion.check s.region u.cells.size inner e
            return ⟨by
              intro fuel result t ran
              cases fuel with
              | zero => cases ran
              | succ n =>
                rw [Machine.call_local found plain code rfl rfl n .undef args] at ran
                change (enterFunction (.mk name .normal false params [.ret e] site) closed .undef args >>=
                  fun env => (Machine.run n (.stmts env [.ret e], []) >>= Machine.Ret.flow?) >>=
                    Flow.functionResult) s = _ at ran
                rw [M.bind_apply, entered] at ran
                have entry := entry_local (W := W) (r := s.region) name params e site closed args
                have here : u.region = s.region := by
                  obtain ⟨_, _, rfl, _⟩ := entry s s inner u (Sees.refl rfl) entered
                  rfl
                exact (confined away rfl entry _ _ entered).trans
                  (Kept.ofLocal away here (return_local (allWorlds W) n) ran)⟩
          | _ => none
        | _ => none
      else none
    | none => none
  else none

end EsmSplit.Approaches.Operations.SourceCallFrame

end
