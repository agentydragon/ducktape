module

public import Operations.Machine.Object
public import EsmSplit.CoreJS.Footprint.Frame

public section

namespace EsmSplit.Approaches.Operations.ReachedRecord

open CoreJS CoreJS.LinkedBehavior

/-- Only one-step field expressions. Resolve a lexical read against the
actual record environment and require an initialized cell at this step. -/
inductive Input (env : Env) (s : State World.probe) : Expr → Val → Prop where
  | literal {e v} (hit : e.literalValue? = some v) : Input env s e v
  | binding {x v} (read : ∀ w d, readVar env x (linkState w d s) = .ok v (linkState w d s)) :
      Input env s (.var x) v

private def input? (env : Env) (s : State World.probe) :
    (e : Expr) → Option ((v : Val) × PLift (Input env s e v))
  | .var x => do
    let ⟨addr, bound⟩ ← SharedPrefix.binding? env none x
    match live : s.cellAt addr with
    | some ⟨some v, _⟩ =>
      return ⟨v, ⟨.binding (by
        intro w d
        have cell : (linkState w d s).cellAt addr = _ := live
        simp only [readVar, bound, M.bind_apply, getState, cell]
        rfl)⟩⟩
    | _ => none
  | e => do
    let ⟨v, hit⟩ ← e.literalValue?.attach
    return ⟨v, ⟨.literal hit⟩⟩

/-- Ordered definitions on one fresh object. A repeated name uses the state
left by the preceding definition, as does the eventual descriptor lookup. -/
inductive Definitions (env : Env) (a : Addr) : State World.probe → List PropDef → State World.probe → Prop where
  | nil {s} : Definitions env a s [] s
  | cons {s mid t : State World.probe} {text : JSString} {key : String} {rhs : Expr} {v : Val} {ps : List PropDef}
      (decoded : text.toString? = some key) (input : Input env s rhs v)
      (wrote : createData a (.str key) v s = .ok () mid) (rest : Definitions env a mid ps t) :
      Definitions env a s (.init (.str text) rhs :: ps) t

def definitions? (env : Env) (a : Addr) (s : State World.probe) : (ps : List PropDef) →
    Option ((t : State World.probe) × PLift (Definitions env a s ps t))
  | [] => some ⟨s,⟨.nil⟩⟩
  | .init (.str text) rhs :: ps => do
    let ⟨key,decoded⟩ ← text.toString?.attach
    let ⟨v,⟨input⟩⟩ ← input? env s rhs
    match wrote : createData a (.str key) v s with
    | .ok () mid =>
      let ⟨t,⟨rest⟩⟩ ← definitions? env a mid ps
      return ⟨t,⟨.cons decoded input wrote rest⟩⟩
    | _ => none
  | _ => none

/-- Successive definitions on a fresh receiver leave the original bindings
and objects in place, even when a later definition replaces an earlier one. -/
theorem Definitions.frame {base s t : State World.probe} (defs : Definitions env a s ps t)
    (fresh : base.objAt a = none) (before : Extends base s) : Extends base t := by
  induction defs with
  | nil => exact before
  | cons _ _ wrote _ ih => exact ih (before.afterCreateData fresh wrote)

abbrev Publish (kind : DeclKind) (env : Env) (x : Name) (dest a : Addr) (s : State World.probe) :=
  ∀ w d, (if kind == .var then writeVar env x (.obj a) else initVar env x (.obj a))
    (linkState w d s) = .ok () (linkState w d (s.assign dest (.obj a)))

private def publish? (kind : DeclKind) (env : Env) (x : Name) (dest a : Addr) (s : State World.probe)
    (bound : env.vars.lookup x = some dest) (b : Binding) (cell : s.cellAt dest = some b) :
    Option (PLift (Publish kind env x dest a s)) :=
  if mutable : kind == .var then
    match b with
    | ⟨some old,true⟩ => some ⟨by
        intro w d
        rw [ite_eq_left mutable]
        have live : (linkState w d s).cellAt dest = some ⟨some old,true⟩ := cell
        exact SharedPrefix.writeLive bound live _⟩
    | _ => none
  else some ⟨by intro w d; simp only [ite_eq_right mutable, initVar, bound]; rfl⟩

@[expose] def width (u : LinkedUnit) : Nat :=
  match u.stmt with
  | .decl _ _ (.obj ps) => ps.length
  | _ => 0

inductive Built (s : State World.probe) : LinkedUnit → State World.probe → Addr → Prop where
  | record {id env kind name dest a p ps allocated defined}
      (made : alloc { proto := some objectProto, props := [] } {s with region := id+1} = .ok a allocated)
      (own : a.region ≠ 0) (defs : Definitions env a allocated (p :: ps) defined)
      (published : Publish kind env name dest a defined) :
      Built s (id, .decl kind name (.obj (p :: ps)), env) {defined.assign dest (.obj a) with region := 0} a

theorem Built.nonempty {s u next a} (built : Built s u next a) : 0 < width u := by
  cases built; simp [width]

def build? (s : State World.probe) : (u : LinkedUnit) →
    Option ((next : State World.probe) × (a : Addr) × PLift (Built s u next a))
  | (id, .decl kind name (.obj (p :: ps)), env) => do
    let ⟨dest, bound⟩ ← (env.vars.lookup name).attach
    let ⟨b, present⟩ ← (s.cellAt dest).attach
    match made : alloc { proto := some objectProto, props := [] } {s with region := id+1} with
    | .ok a allocated =>
      let .isTrue own := (inferInstance : Decidable (a.region ≠ 0)) | none
      let ⟨defined,⟨defs⟩⟩ ← definitions? env a allocated (p :: ps)
      have start := alloc_ok made
      have kept := defs.frame start.1 start.2
      let ⟨published⟩ ← publish? kind env name dest a defined bound b (kept.cells dest b present)
      return ⟨_, a, ⟨.record made own defs published⟩⟩
    | _ => none
  | _ => none

private theorem Definitions.machine {env a s ps t} (defs : Definitions env a s ps t) (own : a.region ≠ 0)
    (kind : DeclKind) (x : Name) (dest : Addr) (pub : Publish kind env x dest a t)
    (w : World) (d : Display) (n : Nat) :
    (Machine.run n (.props env a ps, [.objectDone a, .declStmt env kind x]) >>= Machine.Ret.flow?)
      (linkState w d s) = if n < ps.length * 6 + 4 then .fuel
      else .ok .normal (linkState w d (t.assign dest (.obj a))) := by
  induction defs generalizing n with
  | nil =>
    match n with
    | 0 | 1 | 2 => rfl
    | k+3 =>
      change ((Machine.Next.over [] <$> Machine.guarded (do
        if kind == .var then writeVar env x (.obj a) else initVar env x (.obj a)
        Machine.give (.flow .normal))) >>= Machine.run k >>= Machine.Ret.flow?) _ = _
      have stored := pub w d
      by_cases isVar : (kind == .var) = true
      · rw [ite_eq_left isVar] at stored ⊢
        simp only [map_eq_pure_bind, Machine.guarded, attempt, M.bind_apply, stored]
        cases k <;> rfl
      · rw [ite_eq_right isVar] at stored ⊢
        simp only [map_eq_pure_bind, Machine.guarded, attempt, M.bind_apply, stored]
        cases k <;> rfl
  | @cons s mid t text key rhs v ps decoded input wrote rest ih =>
    have step : MachineProjection.Reads (linkState w d s) env rhs 1 v := by
      cases input with
      | literal hit => exact MachineProjection.Reads.literal hit
      | binding read => exact MachineProjection.Reads.named (read w d)
    rw [M.bind_apply, MachineObject.initStep decoded
      (fun k n => step k n) (createData_from_probe own wrote w d)]
    simp only [List.length_cons]
    by_cases short : n < 6
    · rw [ite_eq_left short, ite_eq_left (by omega)]
    · rw [ite_eq_right short, ← M.bind_apply, ih pub (n-6)]
      simp only [show n-6 < ps.length*6+4 ↔ n < (ps.length+1)*6+4 by omega]

theorem Built.machine {s u next a} (built : Built s u next a) (w : World) (d : Display) (fuel : Nat) :
    CoreJS.inRegion u.id (Machine.execStmt fuel u.env u.stmt) (linkState w d s) =
      if fuel < width u * 6 + 6 then .fuel else .ok .normal (linkState w d next) := by
  cases built with
  | @record id env kind name dest a p ps allocated defined made own defs pub =>
    match fuel with
    | 0 | 1 => rw [ite_eq_left (by omega)] <;> rfl
    | n+2 =>
      have linked := wi_alloc (display := d) w { proto := some objectProto, props := [] } {s with region := id+1}
      rw [made, transportResult] at linked
      have ran := MachineObject.objectRun (kind := kind) (env := env) (ps := p :: ps) (x := name) linked n
      rw [defs.machine own kind name dest pub w d n] at ran
      change Machine.execStmt (n+2) env _ {linkState w d s with region := id+1} = _ at ran
      simp only [LinkedUnit.id, LinkedUnit.env, LinkedUnit.stmt, CoreJS.inRegion, modifyState, M.bind_apply, ran, width]
      by_cases low : n < (p :: ps).length * 6 + 4 <;>
        simp only [low, show n+2 < (p :: ps).length * 6 + 6 ↔ n < (p :: ps).length * 6 + 4 by omega, ↓reduceIte] <;> rfl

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
