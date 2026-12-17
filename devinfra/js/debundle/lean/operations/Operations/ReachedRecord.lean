module

public import Operations.MachineObject

public section

namespace EsmSplit.Approaches.Operations.ReachedRecord

open CoreJS CoreJS.LinkedBehavior

/-- The allocation and definition that produced the record in the common
prefix. Both interpreters can transport these exact state updates to a world. -/
inductive Built (s : State World.probe) : LinkedUnit → State World.probe → Addr → Prop where
  | field {id : Nat} {env : Env} {name : Name} {dest a : Addr} {key : String} {rhs : Expr} {v : Val}
      {allocated defined : State World.probe}
      (linked : env.vars.lookup name = some dest) (literal : rhs.literalValue? = some v)
      (made : alloc { proto := some objectProto, props := [] } {s with region := id+1} = .ok a allocated)
      (own : a.region ≠ 0) (set : createData a (.str key) v allocated = .ok () defined) :
      Built s (id, .decl .const name (.obj [.init (.str (.text key)) rhs]), env)
        {defined.assign dest (.obj a) with region := 0} a

def build? (s : State World.probe) : (u : LinkedUnit) →
    Option ((next : State World.probe) × (a : Addr) × PLift (Built s u next a))
  | (id, .decl .const name (.obj [.init (.str (.text key)) rhs]), env) => do
    let ⟨dest, linked⟩ ← (env.vars.lookup name).attach
    guard (s.cellAt dest).isSome
    let ⟨v, literal⟩ ← rhs.literalValue?.attach
    match made : alloc { proto := some objectProto, props := [] } {s with region := id+1} with
    | .ok a allocated =>
      let .isTrue own := (inferInstance : Decidable (a.region ≠ 0)) | none
      match set : createData a (.str key) v allocated with
      | .ok () defined => return ⟨_, a, ⟨.field linked literal made own set⟩⟩
      | _ => none
    | _ => none
  | _ => none

theorem Built.machine {s u next a} (built : Built s u next a) (w : World) (d : Display) (fuel : Nat) :
    inRegion u.id (Machine.execStmt fuel u.env u.stmt) (linkState w d s) =
      if fuel < 12 then .fuel else .ok .normal (linkState w d next) := by
  cases built with
  | @field id env name dest a key rhs v allocated defined linked lit made own set =>
    have allocW := wi_alloc (display := d) w { proto := some objectProto, props := [] } {s with region := id+1}
    rw [made, transportResult] at allocW
    have wrote := createData_from_probe own set w d
    match fuel with
    | 0 | 1 => rfl
    | n+2 =>
      have run := MachineObject.objectRun (kind := .const) (env := env) (x := name)
        (ps := [.init (.str (.text key)) rhs]) allocW n
      have step := MachineObject.initStep (key := key) (text := .text key) rfl
        (env := env) (rhs := rhs) (fun k n => MachineProjection.Reads.literal lit k n)
        wrote [] [.objectDone a, .declStmt env .const name] n
      change Machine.execStmt (n+2) env _ {linkState w d s with region := id+1} = _ at run
      simp only [CoreJS.inRegion, LinkedUnit.id, LinkedUnit.env, LinkedUnit.stmt, modifyState, M.bind_apply, run, step]
      by_cases short : n < 6
      · simp [short, show n+2 < 12 by omega]
      · rw [ite_eq_right short]
        have finish (k : Nat) :
            (Machine.run k (.props env a [], [.objectDone a, .declStmt env .const name]) >>= Machine.Ret.flow?)
              (linkState w d defined) =
              if k < 4 then .fuel else .ok .normal (linkState w d (defined.assign dest (.obj a))) := by
          match k with
          | 0 | 1 | 2 => rfl
          | k+3 =>
            change ((Machine.Next.over [] <$> Machine.guarded (do initVar env name (.obj a); Machine.give (.flow .normal))) >>=
              Machine.run k >>= Machine.Ret.flow?) _ = _
            simp only [initVar, linked]
            cases k <;> rfl
        have ran := finish (n-6)
        rw [M.bind_apply] at ran
        rw [ran]
        by_cases low : n+2 < 12 <;> simp [low, show (n-6 < 4) ↔ n+2 < 12 by omega] <;> rfl

/-- Read a data descriptor on the particular freshly allocated object. A
different receiver, an inherited slot, an accessor, or a proxy has no witness. -/
structure Field (s : State World.probe) (a : Addr) (env : Env) (root : Name) (key : String) where
  cell : Addr
  value : Val
  linked : env.vars.lookup root = some cell
  binding : ∃ m, s.cellAt cell = some ⟨some (.obj a), m⟩
  descriptor : ∃ o wr en cfg, s.objAt a = some o ∧ o.proxy = none ∧
    o.props.lookup (.str key) = some (.data value wr en cfg)

def field? (s : State World.probe) (a : Addr) (env : Env) (root : Name) (key : String) :
    Option (Field s a env root key) := do
  let ⟨cell, bound⟩ ← (env.vars.lookup root).attach
  match linked : s.cellAt cell with
  | some ⟨some (.obj addr), m⟩ =>
    let .isTrue same := (inferInstance : Decidable (addr = a)) | none
    let ⟨o, found⟩ ← (s.objAt a).attach
    match plain : o.proxy, prop : o.props.lookup (.str key) with
    | none, some (.data v wr en cfg) => return ⟨cell, v, bound, ⟨m, same ▸ linked⟩, ⟨o,wr,en,cfg,found,plain,prop⟩⟩
    | _, _ => none
  | _ => none

end EsmSplit.Approaches.Operations.ReachedRecord

end
