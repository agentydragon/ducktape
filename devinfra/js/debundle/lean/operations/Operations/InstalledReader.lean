module

public import Operations.GraphTrace
public import Operations.MachineCheckpoint
public import Operations.MachineProjection
public import Operations.PublicIdentity
public import EsmSplit.CoreJS.MachineJob

@[expose] public section

namespace EsmSplit.Approaches.Operations.InstalledReader

open CoreJS CoreJS.LinkedBehavior
open PublicIdentity (need requireFact)

variable {w : World} {s : State w} {fn cell : Addr} {v : Val}

/-- A zero-argument arrow returning the binding it captured. The local
spelling, lexical site and display name need not be the public name. -/
def Reader (s : State w) (fn cell : Addr) : Prop :=
  ∃ o name x site closed, s.objAt fn = some o ∧ o.proxy = none ∧
    o.code = some (.closure (.mk name .arrow false [] [.ret (.var x)] site) closed []) ∧
    closed.vars.lookup x = some cell

open CoreJS.Machine in
/-- [GetBindingValue](https://tc39.es/ecma262/#sec-declarative-environment-records-getbindingvalue-n-s)
on each call. Reading before the job leaves the queue and store intact. -/
theorem Reader.call (reader : Reader s fn cell)
    (live : s.cellAt cell = some ⟨some v, true⟩) (n : Nat) :
    Machine.call (n + 7) (.obj fn) .undef [] s = .ok v s := by
  obtain ⟨o, name, x, site, closed, hit, plain, code, bound⟩ := reader
  have read : readVar closed x s = .ok v s := by
    simp only [readVar, bound, M.bind_apply, getState, live]
    rfl
  have dispatch : Machine.call (n + 7) (.obj fn) .undef [] s =
      ((Machine.run (n + 6) (.stmts closed [.ret (.var x)], []) >>= Ret.flow?) >>=
        Flow.functionResult) s := by
    simp only [Machine.call, Machine.dispatch, continuation?, getState, hit, Option.bind_some, code,
      dispatchCall, dispatchCallWithDeferred, proxyCallTarget, inspectProxy, State.proxyOf, plain,
      M.bind_apply, pure, getNonProxyObj, Option.isSome_none, Bool.false_eq_true, ↓reduceIte]
    rfl
  rw [dispatch]
  let rest : List Frame := [.retStmt, .stmtsRest closed []]
  change ((Machine.run (n + 3 + 1) (.expr closed (.var x), rest) >>= Ret.flow?) >>=
    Flow.functionResult) s = _
  rw [M.bind_apply, M.bind_apply, MachineProjection.Reads.named read rest (n + 3)]
  rfl

def readerCell (s : State w) (fn : Addr) : Except String { a // Reader s fn a } := do
  let ⟨o, ⟨hit⟩⟩ ← need (s.objAt fn) "missing reader"
  let ⟨plain⟩ ← requireFact (o.proxy = none) "proxy reader"
  match code : o.code with
  | some (.closure (.mk name .arrow false [] [.ret (.var x)] site) closed []) =>
    let ⟨a, ⟨bound⟩⟩ ← need (closed.vars.lookup x) "unbound reader"
    return ⟨a, o, name, x, site, closed, hit, plain, code, bound⟩
  | _ => throw "expected a captured variable reader"

/-- Hold both exported objects across one fulfillment job. The addresses
of the public bindings are separate from the private mutable cell. -/
structure Pair where
  readSlot : Addr
  writeSlot : Addr
  reader : Addr
  writer : Addr
  live : Addr

structure At (pair : Pair) (s : State w) (value : Val) : Prop where
  read : (s.cellAt pair.readSlot).bind Binding.value = some (.obj pair.reader)
  write : (s.cellAt pair.writeSlot).bind Binding.value = some (.obj pair.writer)
  reader : Reader s pair.reader pair.live
  writer : PublicIdentity.Captured s pair.writer pair.live none
  live : s.cellAt pair.live = some ⟨some value, true⟩

def inspect (pair : Pair) (s : State w) (value : Val) : Except String (PLift (At pair s value)) := do
  let ⟨read⟩ ← requireFact ((s.cellAt pair.readSlot).bind Binding.value = some (.obj pair.reader))
    "changed exported reader"
  let ⟨write⟩ ← requireFact ((s.cellAt pair.writeSlot).bind Binding.value = some (.obj pair.writer))
    "changed exported writer"
  let ⟨a, reader⟩ ← readerCell s pair.reader
  let ⟨same⟩ ← requireFact (a = pair.live) "changed reader capture"
  let ⟨writer⟩ ← PublicIdentity.capture s pair.writer pair.live none
  let ⟨live⟩ ← requireFact (s.cellAt pair.live = some ⟨some value, true⟩) "wrong shared value"
  return ⟨⟨read, write, same ▸ reader, writer, live⟩⟩

variable {p : Program} {d : Display} {fuel : Nat} {pair : Pair} {old new : Val} {t : State w}

/-- [NewPromiseReactionJob](https://tc39.es/ecma262/#sec-newpromisereactionjob)
must reach the new value in the handler's return state, before settlement.
A resolver producing the same final store on its own would not suffice. -/
structure Delivery (pair : Pair) (fuel : Nat) (old new : Val) (s t : State w) : Prop where
  changed : old ≠ new
  before : At pair s old
  calls : ∃ cap : PromiseCapability, ∃ mid value answer,
    s.jobs.toList = [.reaction .fulfill (some cap) (some (.obj pair.writer)) new] ∧
    Machine.call fuel (.obj pair.writer) .undef [new] { s with jobs := #[] } = .ok value mid ∧
    mid.cellAt pair.live = some ⟨some new, true⟩ ∧
    Machine.call fuel cap.resolve .undef [value] mid = .ok answer t
  drain : Machine.drainJobs fuel fuel s = .ok () t
  after : At pair t new

theorem Delivery.reads (h : Delivery pair fuel old new s t) (n : Nat) :
    Machine.call (n + 7) (.obj pair.reader) .undef [] s = .ok old s ∧
    Machine.call (n + 7) (.obj pair.reader) .undef [] t = .ok new t :=
  ⟨h.before.reader.call h.before.live n, h.after.reader.call h.after.live n⟩

def deliver (pair : Pair) (n : Nat) (old new : Val) (s : State w) :
    Except String { t // Delivery pair (n+1) old new s t } := do
  let ⟨changed⟩ ← requireFact (old ≠ new) "expected a change"
  let ⟨pre⟩ ← inspect pair s old
  let [.reaction .fulfill (some cap) _ _] := s.jobs.toList | throw "expected one fulfillment"
  let job := Job.reaction .fulfill (some cap) (some (.obj pair.writer)) new
  let ⟨queue⟩ ← requireFact (s.jobs.toList = [job]) "wrong writer or argument"
  let some step := Machine.checkJobStep (n+1) s job | throw "writer job did not finish"
  match result : step.result.completion with
  | .error _ => throw "writer threw"
  | .ok value =>
    let ⟨written⟩ ← requireFact (step.result.returned.cellAt pair.live = some ⟨some new, true⟩)
      "writer did not update the shared cell"
    let ⟨post⟩ ← inspect pair step.after new
    let ⟨empty⟩ ← requireFact (step.after.jobs = #[]) "remaining jobs"
    let ⟨clean⟩ ← requireFact (step.after.microtaskErrors = #[]) "unhandled error"
    have drain : Machine.drainJobs (n+1) (n+1) s = .ok () step.after := by
      rw [Machine.drainJobs_of_stepJob step.ran]
      cases n <;> simp [Machine.drainJobs, Machine.stepJob, Machine.finishCheckpoint, empty, clean, M.bind_apply]
    return ⟨step.after, ⟨changed, pre, by
      obtain ⟨later, answer, fifo, _, calls⟩ := Machine.stepJob_calls step.ran
      rw [queue] at fifo
      cases fifo
      rw [result] at calls
      exact ⟨cap, step.result.returned, value, answer, queue, calls.1, written, calls.2⟩,
      drain, post⟩⟩

/-- The owner has two different export slots. A second public name for
the reader cannot supply the writer. The shared cell stays private to
this namespace even after moving the declarations. -/
structure Interaction (read write : String) (pair : Pair) (fuel : Nat) (old new : Val)
    (t : State w) (lookup : Name → Option Addr) (s : State w) : Prop where
  readSlot : lookup read = some pair.readSlot
  writeSlot : lookup write = some pair.writeSlot
  separate : pair.readSlot ≠ pair.writeSlot
  hidden : ∀ name, lookup name ≠ some pair.live
  delivery : Delivery pair fuel old new s t

def Run (link : CheckedLink p w d) (owner read write : String) (pair : Pair)
    (fuel : Nat) (old new : Val) (s t : State w) : Prop :=
  CheckpointObservation link owner fuel s (Interaction read write pair fuel old new t)

/-- Discover object and private cell identities in the source checkpoint.
The expected values constrain observations, never the machine's answers. -/
def check (link : CheckedLink p w d) (owner read write : String) (n : Nat) (old new : Val) :
    Except String (Σ pair s t, PLift (Run link owner read write pair (n+1) old new s t)) := do
  let ⟨rows, ⟨resolved⟩⟩ ← PublicIdentity.exportsOf (EntryExports.resolve owner link.linked)
  let ⟨unique⟩ ← requireFact (rows.map Prod.fst).Nodup "duplicate export"
  let ⟨a, ⟨ra⟩⟩ ← need (rows.lookup read) "missing reader export"
  let ⟨b, ⟨wb⟩⟩ ← need (rows.lookup write) "missing writer export"
  let ⟨separate⟩ ← requireFact (a ≠ b) "reader and writer share an export slot"
  match paused : beforeJobs w d (n+1) p with
  | .ok () s =>
    let some (.obj reader) := (s.cellAt a).bind Binding.value | throw "missing reader object"
    let some (.obj writer) := (s.cellAt b).bind Binding.value | throw "missing writer object"
    let ⟨live, _⟩ ← readerCell s reader
    let ⟨hidden⟩ ← requireFact (live ∉ rows.map Prod.snd) "reader cell is public"
    let pair : Pair := ⟨a, b, reader, writer, live⟩
    let ⟨t, delivered⟩ ← deliver pair n old new s
    have run : Run link owner read write pair (n+1) old new s t :=
      ⟨paused, rows, resolved, unique, ra, wb, separate,
        fun name hit => hidden (List.mem_map.mpr ⟨(name, live), lookup_mem hit, rfl⟩), delivered⟩
    return ⟨pair, s, t, ⟨run⟩⟩
  | _ => throw "module evaluation did not return normally"

variable {owner read write : String} {link : CheckedLink p w d}

theorem Run.delivery (h : Run link owner read write pair fuel old new s t) :
    Delivery pair fuel old new s t := by
  obtain ⟨_, _, _, _, seen⟩ := h
  exact seen.delivery

theorem Run.completed (h : Run link owner read write pair fuel old new s t) :
    Machine.runProgram w d fuel p = .ok () t :=
  MachineCheckpoint.of_drain (error := none) h.1 h.delivery.drain

/-- Specialize the CLI observation theorem to this one-job client.
No schedule, target execution or target read premise is needed here. -/
theorem Run.transfer {state : GraphState} {actual output}
    (files : state.CertifiedOutput actual output)
    (startup : StartupAt state.promises state.installed output state.startupDisplay w fuel)
    (source : CheckedLink state.installed w state.startupDisplay)
    (target : CheckedLink output w state.startupDisplay)
    {original : CoreJS.Module} (member : original ∈ state.before.modules)
    (h : Run source original.name read write pair fuel old new s t) :
    Run target original.name read write pair fuel old new s t :=
  files.observe startup source target member (client := Interaction read write pair fuel old new t) h

/-- The ordinary strict readback chooses the admitted world and bound.
Only a source interaction at that checkpoint yields the two reader calls. -/
theorem staged {state : GraphState} {actual output}
    (files : state.CertifiedOutput actual output) :
    ∃ w fuel, StartupAt state.promises state.installed output state.startupDisplay w fuel ∧
      ∀ (source : CheckedLink state.installed w state.startupDisplay)
        (target : CheckedLink output w state.startupDisplay) (original : CoreJS.Module),
        original ∈ state.before.modules →
        ∀ read write pair old new (s t : State w),
          Run source original.name read write pair fuel old new s t →
          Run target original.name read write pair fuel old new s t := by
  obtain ⟨w, fuel, startup⟩ := files.startup
  refine ⟨w, fuel, startup, ?_⟩
  intro source target original member read write pair old new s t h
  exact Run.transfer files startup source target member h

end EsmSplit.Approaches.Operations.InstalledReader

end
