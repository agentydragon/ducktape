module

public import Operations.LiveClosureSource
public import Operations.Machine.Outer.Basic
public import EsmSplit.CoreJS.Machine.MachineCall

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

inductive Site where
  | conversion
  | method
  | outerMethod

/-- Match the entire continuation. A method lookup and its arguments
finish under ordinary hooks before the call sees its saved receiver.
A spread still leaves one argument frame for a returned conversion. -/
def select (stock read nested : Call W) : Site → Config → Call W
  | .conversion, (.ret (.val _), [.binaryRight .., .retStmt, .stmtsRest _ []])
  | .conversion, (.ret (.val _), [.binaryRight .., .argHead _ false _, .argTail _, .callArgs _ .undef,
      .retStmt, .stmtsRest _ []]) => read
  | .method, (.ret (.vals _), [.callArgs _ .undef, .declStmt _ .const _])
  | _, (.ret (.vals _), [.callArgs _ .undef, .retStmt, .stmtsRest _ []]) => nested
  | .method, (.ret (.vals _), [.callArgs .., .retStmt, .stmtsRest _ []])
  | .method, (.ret (.vals _), [.callArgs .., .declStmt _ .const _])
  | .outerMethod, (.ret (.vals _), [.callArgs .., .declStmt _ .const _]) => read
  | _, _ => stock

private theorem select_stock (call : Call W) (site : Site) (c : Config) :
    select call call call site c = call := by
  unfold select
  split <;> rfl

mutual
def invoke (site : Site) (read : Nat → Call W) : Nat → Call W
  | 0 => Machine.call 0
  | n+1 => fun callee this args s =>
    match callee with
    | .obj a =>
      match activation? n a this args s with
      | some start => start.val (advance site read n)
      | none => Machine.call (n+1) callee this args s
    | _ => Machine.call (n+1) callee this args s

/-- Follow returned direct calls with the residual budget of their
dispatch step. Keep the machine's argument and exception frames intact. -/
def advance (site : Site) (read : Nat → Call W) : Nat → Config → M W Ret
  | 0, _ => outOfFuel
  | n+1, c =>
    match c.stop? with
    | some done => done
    | none =>
      let call := select (Machine.call n) (read n) (invoke site read n) site c
      Machine.step { Machine.hooks W n with call } c >>= advance site read n
end

theorem stock (site : Site) (n : Nat) :
    invoke (W := W) site Machine.call n = Machine.call n ∧ advance (W := W) site Machine.call n = Machine.run n := by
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
    MachineOuter.run (invoke .conversion convert) fuel units
    Machine.drainJobs fuel fuel) (initialState W program.regions d)

theorem machineRun_stock (W : World) (d : Display) (fuel : Nat) (program : Program) :
    machineRun (p := p) (tree := tree) none W d fuel program = Machine.runProgram W d fuel program := by
  have same : invoke (W := W) .conversion Machine.call = Machine.call :=
    funext fun n => (stock .conversion n).1
  simp only [machineRun, same, MachineOuter.run_machine, Machine.runProgram]

end EsmSplit.Approaches.Operations.ReturnArgument

end
