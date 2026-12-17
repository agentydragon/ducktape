module

public import Operations.LiveClosureSource
public import Operations.MachineOuter
public import EsmSplit.CoreJS.MachineCall

@[expose] public section

namespace EsmSplit.Approaches.Operations.ReturnArgument

open CoreJS CoreJS.Machine ModuleFiles LiveClosureSource

variable {W : World} {p : CallableReceiver.Plan} {tree : Readback}

/-- Only a plain local closure with a single return can expose its body.
The machine still binds the actual arguments in the stored scope. -/
def activation? (n : Nat) (a : Addr) (this : Val) (args : List Val) (s : State W) :
    Option { start : (Config → M W Ret) → Res W Val //
      start (Machine.run n) = Machine.call (n + 1) (.obj a) this args s } := do
  match found : s.objAt a with
  | none => none
  | some o =>
    if plain : o.proxy = none then
      match code : o.code with
      | some (.closure (.mk name .normal false params [.ret e] site) closed []) =>
        let f := Func.mk name .normal false params [.ret e] site
        return ⟨fun body => suspendingLocalCall (Machine.call n) body f closed this args s,
          (Machine.call_local found plain code rfl rfl n this args).symm⟩
      | _ => none
    else none

/-- Require the entire return continuation. The operands, prefix and
suffix run with ordinary hooks. A spread still leaves one argument frame. -/
def select (stock convert nested : Call W) : Config → Call W
  | (.ret (.val _), [.binaryRight .., .retStmt, .stmtsRest _ []])
  | (.ret (.val _), [.binaryRight .., .argHead _ false _, .argTail _, .callArgs _ .undef,
      .retStmt, .stmtsRest _ []]) => convert
  | (.ret (.vals _), [.callArgs _ .undef, .retStmt, .stmtsRest _ []]) => nested
  | _ => stock

private theorem select_stock (call : Call W) (c : Config) : select call call call c = call := by
  unfold select
  split <;> rfl

mutual
def invoke (convert : Nat → Call W) : Nat → Call W
  | 0 => Machine.call 0
  | n+1 => fun callee this args s =>
    match callee with
    | .obj a =>
      match activation? n a this args s with
      | some start => start.val (advance convert n)
      | none => Machine.call (n+1) callee this args s
    | _ => Machine.call (n+1) callee this args s

/-- Follow returned direct calls with the residual budget of their
dispatch step. Keep the machine's argument and exception frames intact. -/
def advance (convert : Nat → Call W) : Nat → Config → M W Ret
  | 0, _ => outOfFuel
  | n+1, c =>
    match c.stop? with
    | some done => done
    | none =>
      let call := select (Machine.call n) (convert n) (invoke convert n) c
      Machine.step { Machine.hooks W n with call } c >>= advance convert n
end

theorem stock (n : Nat) :
    invoke (W := W) Machine.call n = Machine.call n ∧ advance (W := W) Machine.call n = Machine.run n := by
  induction n with
  | zero => exact ⟨rfl, rfl⟩
  | succ n ih =>
    constructor
    · funext callee this args s
      simp only [invoke, ih.2]
      split
      · split
        · rename_i start _
          exact start.property
        · rfl
      · rfl
    · funext c
      rw [advance, Machine.run, ih.1, ih.2, select_stock]
      rfl

def machineRun (v : Option (View p tree)) (W : World) (d : Display) (fuel : Nat)
    (program : Program) : Res W Unit :=
  let convert : Nat → Call W := match v with
    | some view => dispatchWith view
    | none => Machine.call
  (do
    let units := unitsOf (← link program)
    MachineOuter.run (invoke convert) fuel units
    Machine.drainJobs fuel fuel) (initialState W program.regions d)

theorem machineRun_stock (W : World) (d : Display) (fuel : Nat) (program : Program) :
    machineRun (p := p) (tree := tree) none W d fuel program = Machine.runProgram W d fuel program := by
  have same : invoke (W := W) Machine.call = Machine.call := funext fun n => (stock n).1
  simp only [machineRun, same, MachineOuter.run_machine, Machine.runProgram]

end EsmSplit.Approaches.Operations.ReturnArgument

end
