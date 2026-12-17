module

public import Operations.MachineSites

@[expose] public section

namespace EsmSplit.Approaches.Operations.MachineCallBoundary

open CoreJS CoreJS.Machine

variable {w : World}

/-- Stop after evaluating all arguments. Requiring the entire frame stack
keeps a nested call inside an operand from becoming the open request. -/
structure Request (w : World) where
  env : Env
  dest : Name
  callee : Val
  args : List Val
  state : State w
  spare : Nat

def Request.config (a : Request w) : Config :=
  (.ret (.vals a.args), [.callArgs a.callee .undef, .declStmt a.env .const a.dest])

def Request.dispatch (a : Request w) : M w Val :=
  Machine.call (a.spare + 3) a.callee .undef a.args

/-- Each step uses the remaining bound, including nested calls. -/
inductive Reached (a : Request w) : Nat → Config → State w → Prop where
  | here : Reached a (a.spare + 4) a.config a.state
  | next {n : Nat} {c c' : Config} {s t : State w}
      (running : c.stop? = (none : Option (M w Ret)))
      (moved : step (Machine.hooks w n) c s = .ok c' t)
      (later : Reached a n c' t) : Reached a (n + 1) c s

variable {a : Request w} {fuel : Nat} {cfg : Config} {s : State w}

theorem Reached.run (h : Reached a fuel cfg s) :
    Machine.run fuel cfg s = Machine.run (a.spare + 4) a.config a.state := by
  induction h with
  | here => rfl
  | @next n c _ start _ running moved _ ih =>
    rw [Machine.run, running]
    change (step (Machine.hooks w n) c >>= Machine.run n) start = _
    simp only [M.bind_apply, moved]
    exact ih

theorem Reached.initializer {env : Env} {x : Name} {f : Expr} {args : List Expr}
    (h : Reached a fuel (.stmt env (.decl .const x (.call f args)), []) s) :
    Machine.execStmt fuel env (.decl .const x (.call f args)) s =
      (a.dispatch >>= fun v => initVar a.env a.dest v >>= fun _ => pure .normal) a.state := by
  have cut : Machine.execStmt fuel env (.decl .const x (.call f args)) s =
      (Machine.run (a.spare + 4) a.config >>= Ret.flow?) a.state := by
    simp only [Machine.execStmt, M.bind_apply, h.run]
  -- A singleton argument list can also precede an await. Here the next
  -- frame is callArgs, so the machine always takes the dispatch step.
  have running : a.config.stop? = (none : Option (M w Ret)) := by
    unfold Request.config
    cases a.args with
    | nil => rfl
    | cons _ rest => cases rest <;> rfl
  refine cut.trans ?_
  rw [Machine.run, running]
  exact congrFun (MachineSites.applyCall a.env a.dest a.dispatch a.spare) a.state

def boundary : (n : Nat) → (c : Config) → (s : State w) →
    Option { a : Request w // Reached a n c s }
  | n + 4, (.ret (.vals args), [.callArgs callee .undef, .declStmt env .const x]), t =>
    some ⟨⟨env, x, callee, args, t, n⟩, .here⟩
  | _, _, _ => none

def locate : (n : Nat) → (c : Config) → (s : State w) →
    Except String { a : Request w // Reached a n c s }
  | 0, _, _ => throw "initializer exhausted fuel"
  | n + 1, c, t => do
    if let some hit := boundary (n + 1) c t then return hit
    match running : c.stop? (W := w) with
    | some _ => throw "initializer stopped before dispatch"
    | none =>
      match moved : step (Machine.hooks w n) c t with
      | .ok c' u =>
        let ⟨found, later⟩ ← locate n c' u
        return ⟨found, .next running moved later⟩
      | _ => throw "initializer step failed"

open CoreJS.LinkedBehavior

variable {p : Program} {d : Display} {n : Nat}

/-- The count selects a non-inert unit. Both the executed prefix and the
remaining schedule come from this link, including the unit's region. -/
structure Cut (p : Program) (w : World) (d : Display) (n : Nat) where
  link : CheckedLink p w d
  root : link.ready.region = 0
  pre : List LinkedUnit
  id : Nat
  env : Env
  dest : Name
  callee : Expr
  args : List Expr
  rest : List LinkedUnit
  prior : State w
  request : Request w
  split : OrderedMachine.active link = pre ++ (id, .decl .const dest (.call callee args), env) :: rest
  ran : Machine.runUnits (n+2) pre link.ready = .ok () prior
  hit : Reached request (n+2) (.stmt env (.decl .const dest (.call callee args)), [])
    {prior with region := id + 1}

def findCall (link : CheckedLink p w d) (n count : Nat) : Except String (Cut p w d n) := do
  let .isTrue root := (inferInstance : Decidable (link.ready.region = 0)) | throw "not at root"
  let units := OrderedMachine.active link
  let pre := units.take count
  match shape : units.drop count with
  | (id, .decl .const x (.call f args), env) :: rest =>
    match ran : Machine.runUnits (n+2) pre link.ready with
    | .ok () t =>
      let ⟨a, hit⟩ ← locate (n+2) (.stmt env (.decl .const x (.call f args)), []) {t with region := id + 1}
      return ⟨link, root, pre, id, env, x, f, args, rest, t, a,
        (List.take_append_drop count units).symm.trans (congrArg (pre ++ ·) shape), ran, hit⟩
    | _ => throw "initializer prefix did not complete"
  | _ => throw "expected direct const call"

/-- A successful reply binds the value, resets the region, and continues
at the original statement budget. Throws keep the state at the call. -/
def Cut.resume (c : Cut p w d n) (reply : M w Val) : Res w Unit :=
  (do
    let v ← reply
    initVar c.request.env c.request.dest v
    modifyState fun t => {t with region := 0}
    Machine.runUnits (n+2) c.rest) c.request.state

theorem Cut.before (c : Cut p w d n) :
    beforeJobs w d (n+2) p = c.resume c.request.dispatch := by
  simp only [beforeJobs, M.bind_apply, c.link.equation]
  rw [OrderedMachine.filter_inert n _ _ c.root]
  change Machine.runUnits (n+2) (OrderedMachine.active c.link) c.link.ready = _
  rw [c.split, MachineExchange.append, M.bind_apply, c.ran]
  simp only [Machine.runUnits, CoreJS.inRegion, M.bind_apply, modifyState]
  rw [c.hit.initializer]
  simp only [Cut.resume, M.bind_apply, modifyState]
  cases c.request.dispatch c.request.state with
  | ok v t =>
    simp only
    cases initVar c.request.env c.request.dest v t <;> rfl
  | _ => rfl

theorem Cut.program (c : Cut p w d n) :
    Machine.runProgram w d (n+2) p =
      MachineSites.checkpoint (n+2) (c.resume c.request.dispatch) := by
  rw [← c.before]
  exact MachineCheckpoint.finish w d (n+2) p

end EsmSplit.Approaches.Operations.MachineCallBoundary

end
