module

public import Operations.Machine.Sites

@[expose] public section

namespace EsmSplit.Approaches.Operations.MachineOuter

open CoreJS CoreJS.Machine CoreJS.LinkedBehavior

variable {w : World}

inductive Use where
  | bindResult (env : Env) (x : Name)
  | discard

def Use.frame : Use → Frame
  | .bindResult e x => .declStmt e .const x
  | .discard => .exprStmt

def Use.accept (use : Use) (v : Val) : M w Flow :=
  match use with
  | .bindResult e x => initVar e x v >>= fun _ => pure .normal
  | .discard => pure .normal

structure CallSite where
  use : Use
  callee : Val
  args : List Val

def CallSite.config (a : CallSite) : Config :=
  (.ret (.vals a.args), [.callArgs a.callee .undef, a.use.frame])

/-- Match the entire remaining stack. Calls inside operands must finish
under the regular machine hooks before the outer call can be intercepted. -/
def boundary : (c : Config) → Option { a : CallSite // c = a.config }
  | (.ret (.vals vs), [.callArgs f .undef, .declStmt e .const x]) =>
    some ⟨⟨.bindResult e x, f, vs⟩, rfl⟩
  | (.ret (.vals vs), [.callArgs f .undef, .exprStmt]) =>
    some ⟨⟨.discard, f, vs⟩, rfl⟩
  | _ => none

/-- Keep the actual residual budget even if it cannot unwind a throw
or finish an assignment. All execution after the hook uses normal steps. -/
def Use.resume (use : Use) (n : Nat) (reply : M w Val) : M w Flow :=
  (Next.over [use.frame] <$> guarded (do give (.val (← reply)))) >>=
    Machine.run n >>= Ret.flow?

abbrev CallSite.resume (a : CallSite) := @Use.resume w a.use

theorem Use.resume_eq (use : Use) (n : Nat) (reply : M w Val) :
    use.resume (n+3) reply = (reply >>= use.accept) := by
  cases use with
  | bindResult env x => exact MachineSites.applyCall env x reply n
  | discard =>
    funext s
    simp only [resume, frame, accept, map_eq_pure_bind, guarded, attempt, M.bind_apply]
    cases reply s <;> rfl

theorem CallSite.resume_eq (a : CallSite) (n : Nat) (reply : M w Val) :
    a.resume (n+3) reply = (reply >>= a.use.accept) := a.use.resume_eq n reply

/-- A prefix that ran out of fuel or stopped is data, never an open
request. The hook budget is captured only after all arguments return. -/
inductive Split (w : World) where
  | over (result : Res w Flow)
  | atCall (site : CallSite) (budget : Nat) (state : State w)

def Split.run (dispatch : Nat → Call w) : Split w → Res w Flow
  | .over r => r
  | .atCall a n s => a.resume n (dispatch n a.callee .undef a.args) s

def seek : Nat → Config → State w → Split w
  | 0, _, _ => .over .fuel
  | n+1, c, s =>
    match c.stop? (W := w) with
    | some done => .over ((done >>= Ret.flow?) s)
    | none =>
      match boundary c with
      | some ⟨a, _⟩ => .atCall a n s
      | none =>
        match Machine.step (Machine.hooks w n) c s with
        | .ok next t => seek n next t
        | .fuel => .over .fuel
        | .throw v t => .over (.throw v t)
        | .unknown why t => .over (.unknown why t)
        | .violated why => .over (.violated why)

theorem seek_machine (n : Nat) (c : Config) (s : State w) :
    (seek n c s).run Machine.call = (Machine.run n c >>= Ret.flow?) s := by
  induction n generalizing c s with
  | zero => rfl
  | succ n ih =>
    rw [seek, Machine.run]
    cases h : c.stop? (W := w) with
    | some done => rfl
    | none =>
      change (match boundary c with
        | some ⟨a, _⟩ => Split.atCall a n s
        | none => match Machine.step (Machine.hooks w n) c s with
          | .ok next t => seek n next t
          | .fuel => .over .fuel
          | .throw v t => .over (.throw v t)
          | .unknown why t => .over (.unknown why t)
          | .violated why => .over (.violated why)).run Machine.call =
        (Machine.step (Machine.hooks w n) c >>= Machine.run n >>= Ret.flow?) s
      cases found : boundary c with
      | some a =>
        obtain ⟨a, rfl⟩ := a
        rfl
      | none =>
        simp only [M.bind_apply]
        cases Machine.step (Machine.hooks w n) c s with
        | ok next t => exact ih next t
        | _ => rfl

def inspectStmt (fuel : Nat) (e : Env) (stmt : Stmt) (s : State w) : Split w :=
  match stmt with
  | .decl .const _ (.call ..) | .expr (.call ..) => seek fuel (.stmt e stmt, []) s
  | _ => .over (Machine.execStmt fuel e stmt s)

def exec (dispatch : Nat → Call w) (fuel : Nat) (e : Env) (stmt : Stmt) : M w Flow :=
  fun s => (inspectStmt fuel e stmt s).run dispatch

theorem exec_machine (fuel : Nat) (e : Env) (stmt : Stmt) :
    (exec Machine.call fuel e stmt : M w Flow) = Machine.execStmt fuel e stmt := by
  funext s
  unfold exec inspectStmt
  split <;> first | exact seek_machine _ _ _ | rfl

def run (dispatch : Nat → Call w) (fuel : Nat) : List LinkedUnit → M w Unit
  | [] => pure ()
  | (id, stmt, env) :: rest => do
    let _ ← inRegion id (exec dispatch fuel env stmt)
    run dispatch fuel rest

theorem run_machine (fuel : Nat) (units : List LinkedUnit) :
    (run Machine.call fuel units : M w Unit) = Machine.runUnits fuel units := by
  induction units with
  | nil => rfl
  | cons u us ih =>
    obtain ⟨id, stmt, env⟩ := u
    rw [run, exec_machine, ih]
    rfl

theorem append (dispatch : Nat → Call w) (fuel : Nat) (pre tail : List LinkedUnit) :
    run dispatch fuel (pre ++ tail) = (run dispatch fuel pre >>= fun _ => run dispatch fuel tail) := by
  induction pre with
  | nil => rfl
  | cons u us ih =>
    obtain ⟨id, stmt, env⟩ := u
    simp only [List.cons_append, run, ih, bind_assoc]

end EsmSplit.Approaches.Operations.MachineOuter

end
