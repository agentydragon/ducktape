module

public import Operations.GraphTrace
public import EsmSplit.CoreJS.WritableGlobal
public import EsmSplit.CoreJS.Runtime.ECMAScript.Array.Prototype

@[expose] public section

namespace EsmSplit.Approaches.Operations.IntrinsicMove

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink CoreJS.DirectCallSchedule

variable {w : World}

/-- Two consecutive declarations immediately after the direct callback.
The ids, scopes and names come from the captured linked schedule. -/
structure Lookups where
  globalId : Nat
  globalEnv : Env
  globalName : Name
  kind : IntegerViewKind
  methodId : Nat
  methodEnv : Env
  methodName : Name
  receiver : Name

def Lookups.global (l : Lookups) : LinkedUnit :=
  (l.globalId, .decl .const l.globalName (.get (.prim .globalObject []) (.str l.kind.name)), l.globalEnv)

def Lookups.method (l : Lookups) : LinkedUnit :=
  (l.methodId, .decl .const l.methodName (.get (.var l.receiver) (.str "next")), l.methodEnv)

/-- Both fields are live data properties *after* the callback. An inherited or
accessor replacement needs another lookup proof. -/
def Own (s : State w) (addr : Addr) (key : String) (v : Val) (enumerable : Bool) : Prop :=
  ∃ o, s.objAt addr = some o ∧ o.proxy = none ∧
    o.props.lookup (.str key) = some (.data v true enumerable true)

def checkOwn (s : State w) (addr : Addr) (key : String) (v : Val) (e : Bool) :
    Option (PLift (Own s addr key v e)) := do
  match found : s.objAt addr with
  | none => none
  | some o =>
    if h : o.proxy = none ∧ o.props.lookup (.str key) = some (.data v true e true) then
      some ⟨⟨o, found, h⟩⟩
    else none

/-- Enter a declaration's region and initialize its actual lexical cell. -/
def write (cell : Addr) (value : Val) : M w Unit := do
  setCell cell value
  modifyState fun s => { s with region := 0 }

theorem globalStep {s : State w} (l : Lookups) {cell : Addr} {v : Val} (n : Nat)
    (dest : l.globalEnv.vars.lookup l.globalName = some cell)
    (field : Own s globalObject l.kind.name v false) :
    run callFn (n + 4) [l.global] s = write cell v s := by
  obtain ⟨o, obj, plain, data⟩ := field
  have read := WritableGlobal.read (s := {s with region := l.globalId + 1})
    l.kind l.globalEnv n obj plain data
  rw [run_callFn]
  simp only [Lookups.global, runUnits, runUnit, CoreJS.inRegion, M.bind_apply, modifyState, execStmt,
    read, initVar, dest]
  rfl

theorem methodStep {s : State w} (l : Lookups) {cell receiver : Addr} {v : Val} (n : Nat)
    (dest : l.methodEnv.vars.lookup l.methodName = some cell)
    (bound : linkedValue s l.methodEnv l.receiver = some (.obj receiver))
    (field : Own s receiver "next" v true) :
    run callFn (n + 4) [l.method] s = write cell v s := by
  obtain ⟨o, obj, plain, data⟩ := field
  let t := {s with region := l.methodId + 1}
  have get := getProp_ownData (s := t) (callFn (n + 2)) obj plain data
  have read := read_linked (s := t) (env := l.methodEnv) (x := l.receiver) (v := .obj receiver) bound
  have expr : evalExpr (n + 3) l.methodEnv (.get (.var l.receiver) (.str "next")) t = .ok v t := by
    simp only [evalExpr, M.bind_apply, read]
    exact get
  rw [run_callFn]
  simp only [Lookups.method, runUnits, runUnit, CoreJS.inRegion, M.bind_apply, modifyState, execStmt,
    show evalExpr (n + 3) l.methodEnv (.get (.var l.receiver) (.str "next"))
      {s with region := l.methodId + 1} = .ok v t from expr, initVar, dest]
  rfl

def put (s : State w) (cell : Addr) (v : Val) : State w :=
  { s with
    region := 0
    cells := s.cells.modify cell.region (·.modify cell.index fun b => { b with value := some v }) }

/-- The cells named by the two declarations, and the receiver selected by
the actual environment. The first write cannot be ignored when looking up
the receiver for the second declaration. -/
structure Fresh (l : Lookups) (s : State w) (constructor method : Val)
    (ctorCell methodCell receiver : Addr) : Prop where
  first : l.globalEnv.vars.lookup l.globalName = some ctorCell
  second : l.methodEnv.vars.lookup l.methodName = some methodCell
  globalField : Own s globalObject l.kind.name constructor false
  bound : linkedValue (put s ctorCell constructor) l.methodEnv l.receiver = some (.obj receiver)
  methodField : Own s receiver "next" method true

theorem Fresh.steps {l : Lookups} {s : State w} {constructor method : Val} {a b receiver : Addr}
    (live : Fresh l s constructor method a b receiver) (n : Nat) (tail : List LinkedUnit) :
    run callFn (n + 4) (l.global :: l.method :: tail) s =
      run callFn (n + 4) tail (put (put s a constructor) b method) := by
  rw [show l.global :: l.method :: tail = [l.global] ++ ([l.method] ++ tail) from rfl, run_append,
    M.bind_apply, globalStep l n live.first live.globalField]
  change run callFn (n + 4) ([l.method] ++ tail) (put s a constructor) = _
  rw [run_append, M.bind_apply, methodStep l n live.second live.bound live.methodField]
  rfl

/-- This is the actual call, with both lookups *in* the continuation. -/
abbrev AtCall (p : Program) (d : Display) (n : Nat) (site : TerminalCall)
    (l : Lookups) (tail : List LinkedUnit) (s : State w) : Prop :=
  Reaches p d callFn (n + 2) site.id (site.withRest callFn n (l.global :: l.method :: tail)) s

/-- For a returning callback the two lexical writes use the *current*
properties before executing the arbitrary remaining program. -/
theorem returned {p d n site l tail} {s mid : State w} {value ctor method : Val}
    {a b receiver : Addr} (cut : AtCall p d n site l tail s)
    (answer : callFn (n + 2) site.callee .undef [site.argument] s = .ok value mid)
    (live : Fresh l (put mid site.result value) ctor method a b receiver) :
    CoreJS.runProgram w d (n + 4) p =
      run callFn (n + 4) tail (put (put (put mid site.result value) a ctor) b method) := by
  rw [cut.runProgram]
  simp only [OpenCall.invoke, TerminalCall.withRest, M.bind_apply, answer]
  exact live.steps n tail

theorem raised {p d n site l tail} {s mid : State w} {reason : Val}
    (cut : AtCall p d n site l tail s)
    (answer : callFn (n + 2) site.callee .undef [site.argument] s = .throw reason mid) :
    CoreJS.runProgram w d (n + 4) p = .throw reason mid := by
  rw [cut.runProgram]
  simp only [OpenCall.invoke, TerminalCall.withRest, M.bind_apply, answer]

/-- Successful outcomes only. In particular neither unknown nor fuel is
a proof of a completed interaction. -/
def ending (result : Except Val Unit) (s : State w) : Res w Unit :=
  match result with
  | .ok () => .ok () s
  | .error e => .throw e s

/-- Match the result, writes (including the heap, cells and globals), and
the complete effect state. A call that throws bypasses the suffix. -/
def Transfer (p q : Program) (d : Display) (n : Nat) (site : TerminalCall)
    (l : Lookups) (tail : List LinkedUnit) (s : State w) : Prop :=
  let both := fun out => CoreJS.runProgram w d (n + 4) p = out ∧ CoreJS.runProgram w d (n + 4) q = out
  let answer := callFn (n + 2) site.callee .undef [site.argument] s
  AtCall q d n site l tail s ∧
  (∀ e mid, answer = .throw e mid → both (.throw e mid)) ∧
  (∀ value mid ctor method a b receiver result final, answer = .ok value mid →
    Fresh l (put mid site.result value) ctor method a b receiver →
    run callFn (n + 4) tail (put (put (put mid site.result value) a ctor) b method) =
      ending result final → both (ending result final))

/-- A strict log (including any final rename) identifies the reread
installation. For every world and reached call, the target has the very
same closure, argument, saved cells, heap and continuation. -/
theorem installed {ps entry input} {state next : GraphState} {ops : List Operation}
    {existing : List String} {actual : Except String Program}
    (initialized : GraphState.init ps entry input = .ok state)
    (accepted : applyAll (·.apply · existing) state ops = .ok next)
    (ordered : (next.layout.proof matches .ordered _) = true)
    (decoded : actual = .ok next.checked.program) :
    ∃ output, (actual >>= (LinkedInput.installTemplates · next.templates)) = .ok output ∧
      PreservesPublicExports state.before.modules state.installed output ∧
      ∀ {world : World} {n site l tail} {s : State world},
        AtCall state.installed next.startupDisplay n site l tail s →
          Transfer state.installed output next.startupDisplay n site l tail s := by
  refine ⟨next.layout.installed, ?_, ?_, ?_⟩
  · rw [decoded]
    exact GraphState.applyAll_installation initialized accepted
  · have ctx := GraphState.applyAll_context accepted
    rw [← ctx.1, ← ctx.2.1]
    intro world display
    exact next.preservesPublicExports
  · intro world n site l tail s cut
    have target := (GraphState.applyAll_orderedLinks accepted ordered).openCall cut
    refine ⟨target, ?_, ?_⟩
    · intro e mid reply
      exact ⟨raised cut reply, raised target reply⟩
    · intro v mid ctor method a b receiver result final reply live done
      exact ⟨(returned cut reply live).trans done, (returned target reply live).trans done⟩


/-- Moving the global lookup across a returning callback can flip the
observable identity test. Both the replacement and the saved handle come
from the linked states, even if later code restores the original global. -/
theorem hoistGlobal {s t : State w} {kind : IntegerViewKind} {env : Env}
    {saved : Name} {new : Addr} (n : Nat)
    (before : Own s globalObject kind.name (.obj (integerViewConstructor kind)) false)
    (after : Own t globalObject kind.name (.obj new) false)
    (captured : linkedValue s env saved = some (.obj (integerViewConstructor kind)))
    (kept : linkedValue t env saved = some (.obj (integerViewConstructor kind)))
    (changed : integerViewConstructor kind ≠ new) :
    let test := Expr.binary .strictEq (.var saved) (.get (.prim .globalObject []) (.str kind.name))
    evalExpr (n + 4) env test s = .ok (.bool true) s ∧
    evalExpr (n + 4) env test t = .ok (.bool false) t := by
  have compare {state : State w} {addr : Addr}
      (field : Own state globalObject kind.name (.obj addr) false)
      (cell : linkedValue state env saved = some (.obj (integerViewConstructor kind))) :
      evalExpr (n + 4) env (.binary .strictEq (.var saved)
        (.get (.prim .globalObject []) (.str kind.name))) state =
          .ok (.bool (integerViewConstructor kind == addr)) state := by
    obtain ⟨obj, record, plain, prop⟩ := field
    have read : evalExpr (n + 3) env (.var saved) state =
        .ok (.obj (integerViewConstructor kind)) state := read_linked cell
    rw [evalExpr, M.bind_apply, read]
    simp only [M.bind_apply, WritableGlobal.read kind env n record plain prop]
    rfl
  exact ⟨by simpa using compare before captured,
    by simpa only [beq_eq_false_iff_ne.mpr changed] using compare after kept⟩

/-- Observable result at a named live binding, including the address of
the export and all effects of normal or exceptional completion. -/
def Observed {p : Program} {d : Display} (link : CheckedLink p w d)
    (n : Nat) (entry name : String) (cell : Addr) (value : Val)
    (result : Except Val Unit) (final : State w) : Prop :=
  CoreJS.runProgram w d (n + 4) p = ending result final ∧
    ∃ cells, EntryExports.resolve entry link.linked = .ok cells ∧ (name, cell) ∈ cells ∧
      (final.cellAt cell).bind (·.value) = some value

/-- At the shared call boundary, any completed observation transports in
both directions. No assumption on the reply's writes is needed here. -/
theorem Transfer.observed {p q d n site l tail originals} {s : State w}
    (transfer : Transfer p q d n site l tail s)
    (cut : AtCall p d n site l tail s)
    (exports : PreservesPublicExports originals p q)
    (source : CheckedLink p w d) (target : CheckedLink q w d)
    {entry : CoreJS.Module} (present : entry ∈ originals)
    {cells : EntryExports.Bindings} (resolved : EntryExports.resolve entry.name source.linked = .ok cells)
    (name : Name) (cell : Addr) (value : Val) (result : Except Val Unit) (final : State w) :
    Observed source n entry.name name cell value result final ↔
      Observed target n entry.name name cell value result final := by
  obtain ⟨published, output, perm⟩ := exports source target entry present cells resolved
  unfold Observed
  rw [cut.runProgram, transfer.1.runProgram, resolved, output]
  simp [perm.mem_iff]

end EsmSplit.Approaches.Operations.IntrinsicMove

end
