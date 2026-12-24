module

public import Checker.Machine.Scope.Check
public import EsmSplit.CoreJS.Machine.MachineCallIsolation
import EsmSplit.CoreJS.Machine.Frame.MachineEntryFrame
import EsmSplit.CoreJS.Machine.Frame.MachineResumeFrame
import EsmSplit.CoreJS.ExpressionFrame
import EsmSplit.CoreJS.Machine.Frame.MachineUnwindFrame
import EsmSplit.CoreJS.Request.Property

public section

/-! An evaluation may read a protected binding while its scope still
mentions it. A frame alone cannot say this: its envelope treats every
reachable cell as writable, so it must exclude the protected cells.
Here [GetValue](https://tc39.es/ecma262/#sec-getvalue) on a protected cell
yields the value it held at the start, because the frame around all
other work keeps that cell fixed. -/

namespace Debundle.Checker.MachineLexicalRead

open CoreJS CoreJS.Machine MachineScope

variable {w : World} {G : Nat → Prop} {r : Nat} {R : Addr → Prop} {A : HeapNode → Prop}
  {base : Addr → Option Binding} {env : Env} {α β : Type}

@[expose] def Fixed (R : Addr → Prop) (base : Addr → Option Binding) (s : State w) : Prop :=
  ∀ c, R c → s.cellAt c = base c

open Classical in
/-- Restrict a computation to states where the protected bindings are fixed. -/
noncomputable def during (R : Addr → Prop) (base : Addr → Option Binding) (m : M w α) : M w α :=
  fun s => if Fixed R base s then m s else .fuel

abbrev FrameOn (G : Nat → Prop) (r : Nat) (R : Addr → Prop) (base : Addr → Option Binding)
    (A : HeapNode → Prop) (P : α → Prop) (m : M w α) : Prop :=
  ReachFrame G r R [] A P (during R base m)

theorem during_of {m : M w α} {s : State w} (fixed : Fixed R base s) : during R base m s = m s :=
  ite_eq_left fixed

theorem Fixed.put (outside : ∀ c, R c → c.region ≠ r) (s : State w) (H : Array Obj) (C : Array Binding) :
    Fixed R base (s.put r H C) ↔ Fixed R base s := by
  refine forall_congr' fun c => forall_congr' fun hc => ?_
  rw [State.cellAt_put, ite_eq_right (outside c hc)]

private theorem congrFrame {P : α → Prop} {m m' : M w α} (away : Away r R A)
    (same : ∀ s, Access [] A s → Runs G r s.region → m s = m' s)
    (frame : ReachFrame G r R [] A P m) : ReachFrame G r R [] A P m' := by
  constructor
  · intro s H C access runs
    rw [← same _ (access.put away H C) runs, ← same s access runs]
    exact frame.replace s H C access runs
  all_goals intro s access runs; rw [← same s access runs]
  · exact frame.preserves s access runs
  · exact frame.accessible s access runs
  · exact frame.checkpoint s access runs

theorem FrameOn.congr {P : α → Prop} {m m' : M w α} (away : Away r R A)
    (frame : FrameOn G r R base A P m) (same : ∀ s, Fixed R base s → m s = m' s) :
    FrameOn G r R base A P m' := by
  refine congrFrame away (fun s _ _ => ?_) frame
  unfold during
  split
  · exact same s (by assumption)
  · rfl

theorem FrameOn.of {P : α → Prop} {m : M w α} (outside : ∀ c, R c → c.region ≠ r)
    (frame : ReachFrame G r R [] A P m) : FrameOn G r R base A P m := by
  constructor
  · intro s H C access runs
    by_cases fixed : Fixed R base s
    · rw [during_of fixed, during_of ((Fixed.put outside s H C).mpr fixed)]
      exact frame.replace s H C access runs
    · rw [during, during, ite_eq_right fixed, ite_eq_right (fun h => fixed ((Fixed.put outside s H C).mp h))]
      rfl
  all_goals intro s access runs; unfold during; split
  · exact frame.preserves s access runs
  · trivial
  · exact frame.accessible s access runs
  · trivial
  · exact frame.checkpoint s access runs
  · exact fun _ => trivial

theorem FrameOn.bind {P : α → Prop} {Q : β → Prop} {m : M w α} {f : α → M w β} (away : Away r R A)
    (head : FrameOn G r R base A P m) (tail : ∀ a, P a → FrameOn G r R base A Q (f a)) :
    FrameOn G r R base A Q (m >>= f) := by
  refine congrFrame away (fun s access runs => ?_) (ReachFrame.bind head tail)
  by_cases fixed : Fixed R base s
  · have kept := head.preserves s access runs
    rw [M.bind_apply, during_of fixed, during_of fixed, M.bind_apply]
    rw [during_of fixed] at kept
    cases ran : m s with
    | ok a t =>
      rw [ran] at kept
      exact during_of fun c hc => (kept.reads c hc).trans (fixed c hc)
    | _ => rfl
  · simp only [M.bind_apply, during, ite_eq_right fixed]

/-- Expressions whose own steps only read the protected bindings. Every
subexpression outside these forms, including any closure it creates and
any assignment target, must capture nothing outside the envelope. -/
inductive Reads (R : Addr → Prop) (base : Addr → Option Binding) (A : HeapNode → Prop) (env : Env) :
    Expr → Prop
  | closed {a} : Scoped a → Env.Safe A (env.capture a.free) → Reads R base A env a
  | source {x c v flag} : env.vars.lookup x = some c → R c → base c = some ⟨some v, flag⟩ → SafeVal A v →
      Reads R base A env (.var x)
  | call {f args} : Reads R base A env f → (∀ a ∈ args, Reads R base A env a.argument.2) →
      Reads R base A env (.call f args)
  | method {o key args} : Reads R base A env o → Reads R base A env key →
      (∀ a ∈ args, Reads R base A env a.argument.2) → Reads R base A env (.callMethod o key args)
  | new {f args} : Reads R base A env f → (∀ a ∈ args, Reads R base A env a.argument.2) →
      Reads R base A env (.new f args)
  | prim {p args} : (∀ a ∈ args, Reads R base A env a.argument.2) → Reads R base A env (.prim p args)
  | array {args} : (∀ a ∈ args, Reads R base A env a.argument.2) → Reads R base A env (.arr args)
  | get {o key} : Reads R base A env o → Reads R base A env key → Reads R base A env (.get o key)
  | binary {op a b} : Reads R base A env a → Reads R base A env b → Reads R base A env (.binary op a b)
  | logical {op a b} : Reads R base A env a → Reads R base A env b → Reads R base A env (.logical op a b)
  | cond {c a b} : Reads R base A env c → Reads R base A env a → Reads R base A env b →
      Reads R base A env (.cond c a b)
  | seq {a b} : Reads R base A env a → Reads R base A env b → Reads R base A env (.seq a b)

/-- A frame waiting for a value: either everything it saved is in the
envelope, or it saved the scope of operands that only read. -/
private inductive Saves (R : Addr → Prop) (base : Addr → Option Binding) (A : HeapNode → Prop) :
    Machine.Frame → Prop
  | safe {f} : (∀ node ∈ CoreJS.Frame.nodes f, A node) → Saves R base A f
  | args {env spread rest} : (∀ a ∈ rest, Reads R base A env a.argument.2) →
      Saves R base A (.argHead env spread rest)
  | call {env args} : (∀ a ∈ args, Reads R base A env a.argument.2) → Saves R base A (.callCallee env args)
  | new {env args} : (∀ a ∈ args, Reads R base A env a.argument.2) → Saves R base A (.newCallee env args)
  | methodBase {env key args} : Reads R base A env key → (∀ a ∈ args, Reads R base A env a.argument.2) →
      Saves R base A (.methodBase env key args)
  | methodKey {env this args} : SafeVal A this → (∀ a ∈ args, Reads R base A env a.argument.2) →
      Saves R base A (.methodKey env this args)
  | get {env key} : Reads R base A env key → Saves R base A (.getBase env key)
  | binary {env op b} : Reads R base A env b → Saves R base A (.binaryLeft env op b)
  | logical {env op b} : Reads R base A env b → Saves R base A (.logicalLeft env op b)
  | cond {env a b} : Reads R base A env a → Reads R base A env b → Saves R base A (.condTest env a b)
  | seq {env b} : Reads R base A env b → Saves R base A (.seqLeft env b)
  | decl {env kind x} : (∀ c, env.vars.lookup x = some c → A (.cell c)) → Saves R base A (.declStmt env kind x)

private inductive Enters (R : Addr → Prop) (base : Addr → Option Binding) (A : HeapNode → Prop) : Control → Prop
  | safe {c} : ControlSafe A c → Enters R base A c
  | expr {env a} : Reads R base A env a → Enters R base A (.expr env a)
  | args {env args} : (∀ a ∈ args, Reads R base A env a.argument.2) → Enters R base A (.args env args)

private def Ready (R : Addr → Prop) (base : Addr → Option Binding) (A : HeapNode → Prop) (c : Config) : Prop :=
  Enters R base A c.1 ∧ ∀ f ∈ c.2, Saves R base A f

/-- A pause keeps the reading scopes, but no statement returns one. -/
private def Done (A : HeapNode → Prop) : Ret → Prop
  | .paused _ _ => True
  | out => ResultSafe A out

private theorem done {out : Ret} (safe : ResultSafe A out) : Done A out := by
  cases out <;> first | trivial | exact safe

private theorem saves {k : List Machine.Frame} (roots : SavedRoots A k) : ∀ f ∈ k, Saves R base A f :=
  fun f mem => .safe fun node hn => roots node (List.mem_flatMap.mpr ⟨f, mem, hn⟩)

section
variable (away : Away r R A) (outside : ∀ c, R c → c.region ≠ r)
  (objects : ∀ a : Addr, Runs G r a.region → A (.obj a))
  (cell : ∀ a : Addr, Runs G r a.region → A (.cell a)) (intrinsic : ∀ i, A (.obj ⟨0, i⟩))
include away objects cell intrinsic

private theorem resumeReads {n : Nat} {f : Machine.Frame} {out : Ret} (safe : ResultSafe A out)
    (saved : Saves R base A f) :
    ReachFrame G r R [] A (Ready R base A) (resume (hooks w n) out f) := by
  have frames := machineFrames (W := w) n away objects cell intrinsic
  have calls := frames.calls [] (by simp)
  have next {c : Next} (h : Ready R base A c) : ReachFrame G r R [] A (Ready R base A) (pure c : M w Next) :=
    reachFrame_pure r R [] A c h
  have one {f : Machine.Frame} (h : Saves R base A f) : ∀ g ∈ [f], Saves R base A g := by simpa using h
  have value {f : Machine.Frame} (h : ∀ node ∈ CoreJS.Frame.nodes f, A node) : ∀ g ∈ [f], Saves R base A g :=
    one (.safe h)
  cases saved with
  | safe roots =>
    exact weakenFrame (resume_frame away objects cell intrinsic n frames (by simp) out f safe roots)
      fun _ h => ⟨.safe h.1, saves h.2⟩
  | @args env spread rest h =>
    apply safe.val_frame.bind
    intro v hv
    cases spread with
    | false => exact next ⟨.args h, value (by simpa [CoreJS.Frame.nodes, SafeVal] using hv)⟩
    | true =>
      apply (iteratorValues_reachFrame away _ calls (intrinsic _) (intrinsic _) intrinsic (intrinsic _) _ _ hv).bind
      exact fun vs hvs => next ⟨.args h, value ((valuesNodes_safe vs).mpr hvs)⟩
  | call h | new h =>
    apply safe.val_frame.bind
    exact fun v hv => next ⟨.args h, value (by simpa [CoreJS.Frame.nodes, SafeVal, Val.nodes] using hv)⟩
  | methodBase key h =>
    apply safe.val_frame.bind
    exact fun v hv => next ⟨.expr key, one (.methodKey hv h)⟩
  | methodKey this h =>
    apply safe.val_frame.bind
    intro v hv
    apply (reachFrame_getProp away _ calls (intrinsic _) (intrinsic _) intrinsic _ _ this).bind
    intro callee hc
    exact next ⟨.args h, value (List.forall_mem_append.mpr ⟨hc, this⟩)⟩
  | get h | binary h =>
    apply safe.val_frame.bind
    exact fun v hv => next ⟨.expr h, value (by simpa [CoreJS.Frame.nodes, SafeVal] using hv)⟩
  | logical h =>
    apply safe.val_frame.bind
    intro v hv
    apply (reachFrame_shortCircuits _ v).bind
    intro short _
    cases short
    · exact next ⟨.expr h, by simp⟩
    · exact next ⟨.safe hv, by simp⟩
  | cond yes no =>
    apply safe.val_frame.bind
    intro v _
    apply (reachFrame_lift (P := fun _ => True) _ (fun _ _ => trivial)).bind
    intro test _
    cases test
    · exact next ⟨.expr no, by simp⟩
    · exact next ⟨.expr yes, by simp⟩
  | seq h =>
    apply safe.val_frame.bind
    exact fun _ _ => next ⟨.expr h, by simp⟩
  | @decl env kind x h =>
    -- Only the destination of the declaration is looked up again.
    let e : Env := { vars := (env.vars.lookup x).toList.map (x, ·), this := .undef }
    have here : e.vars.lookup x = env.vars.lookup x := by
      cases found : env.vars.lookup x <;> simp [e, found]
    have closed (dest : Option Addr) (h : ∀ c, dest = some c → A (.cell c)) : ∀ node ∈ CoreJS.Frame.nodes
        (.declStmt { vars := dest.toList.map (x, ·), this := .undef } kind x), A node := by
      cases dest <;> simp_all [CoreJS.Frame.nodes, Env.nodes, Val.nodes]
    have same : resume (hooks w n) out (.declStmt env kind x) = resume (hooks w n) out (.declStmt e kind x) := by
      simp only [resume, writeVar, initVar, here]
    rw [same]
    exact weakenFrame (resume_frame away objects cell intrinsic n frames (by simp) out _ safe (closed _ h))
      fun _ h => ⟨.safe h.1, saves h.2⟩

include outside

/-- One step of a configuration in the envelope, over frames that may
have saved a reading scope. -/
private theorem overReads {n : Nat}
    (ih : ∀ c, Ready R base A c → FrameOn G r R base A (Done A) (Machine.run (W := w) n c))
    {c : Config} (safe : ConfigSafe A c) (going : c.finished? = (none : Option (M w Ret)))
    {k : List Machine.Frame} (saved : ∀ f ∈ k, Saves R base A f) :
    FrameOn G r R base A (Done A) (Machine.run (W := w) (n+1) (c.under k)) := by
  have frames := machineFrames (W := w) n away objects cell intrinsic
  cases hp : c.pause? (W := w) with
  | some p =>
    obtain ⟨read, fs⟩ := p
    have stop : c.stop? (W := w) = some ((fun v => Ret.paused v fs) <$> read) := by
      simp only [Config.stop?, going, hp]
    have frame := stop_frame away (nativeErrorsFramed (cells := []) objects intrinsic) safe stop
    have same : Machine.run (n+1) (c.under k) =
        (((fun v => Ret.paused v fs) <$> read) >>= fun out =>
          pure (match out with | .paused v fs => .paused v (fs ++ k) | out => out)) := by
      rw [Machine.run]
      unfold Config.stop?
      rw [Config.finished?_under going, pause_under going, hp]
      simp only [Option.map_some, map_eq_pure_bind, bind_assoc, pure_bind]
    rw [same]
    refine .of outside (frame.bind fun out ok => reachFrame_pure r R [] A _ ?_)
    cases out <;> first | trivial | exact ok
  | none =>
    have moving : c.stop? (W := w) = none := by simp only [Config.stop?, going, hp]
    have same : Machine.run (n+1) (c.under k) =
        (step (hooks w n) c >>= fun d => Machine.run n (d.under k)) := by
      rw [Machine.run]
      unfold Config.stop?
      rw [Config.finished?_under going, pause_under going, hp]
      change (step (hooks w n) (c.under k) >>= Machine.run n) = _
      rw [step_under _ _ _ going, map_eq_pure_bind, bind_assoc]
      simp only [pure_bind]
    rw [same]
    refine FrameOn.bind away (.of outside (step_of_enter_resume away (hooks w n) (frames.calls [] (by simp))
      intrinsic cell (fun c safe _ _ => enter_frame n frames away objects cell intrinsic [] (by simp) c safe)
      (resume_frame away objects cell intrinsic n frames (by simp)) c safe moving)) fun d ok => ih _ ⟨.safe ok.1, ?_⟩
    exact List.forall_mem_append.mpr ⟨saves ok.2, saved⟩

/-- Every outcome keeps the protected bindings and the row, at each step
bound. Work before a protected read cannot change what it returns. -/
private theorem run (n : Nat) (c : Config) (ready : Ready R base A c) :
    FrameOn G r R base A (Done A) (Machine.run (W := w) n c) := by
  induction n generalizing c with
  | zero => exact .of outside reachFrame_fuel
  | succ n ih =>
    have over {c : Config} (safe : ConfigSafe A c) (going : c.finished? = (none : Option (M w Ret)))
        {k : List Machine.Frame} (saved : ∀ f ∈ k, Saves R base A f) :=
      overReads (w := w) away outside objects cell intrinsic ih safe going saved
    have push {f : Machine.Frame} {k : List Machine.Frame} (h : Saves R base A f) (rest : ∀ f ∈ k, Saves R base A f) :
        ∀ g ∈ f :: k, Saves R base A g := List.forall_mem_cons.mpr ⟨h, rest⟩
    obtain ⟨control, stack⟩ := c
    obtain ⟨entry, saved⟩ := ready
    have safely {control : Control} (safe : ControlSafe A control) :
        FrameOn G r R base A (Done A) (Machine.run (W := w) (n+1) (control, stack)) := by
      cases stack with
      | nil =>
        exact .of outside (weakenFrame ((machineFrames (n+1) away objects cell intrinsic).execute [] (by simp)
          (control, []) ⟨safe, savedRoots_nil⟩) fun _ => done)
      | cons f k =>
        obtain ⟨head, tail⟩ := List.forall_mem_cons.mp saved
        cases control
        case ret out =>
          by_cases roots : ∀ node ∈ CoreJS.Frame.nodes f, A node
          · exact over (c := (.ret out, [f])) ⟨safe, savedRoots_cons.mpr ⟨roots, savedRoots_nil⟩⟩ rfl tail
          have same : (Machine.run (n+1) (.ret out, f :: k) : M w Ret) =
              (Next.over k <$> guarded (resume (hooks w n) out f) >>= Machine.run n) := by
            cases head <;> first | contradiction | skip
            all_goals
              cases out
              case vals vs => match vs with | [] | [_] | _ :: _ :: _ => rfl
              all_goals rfl
          rw [same]
          refine FrameOn.bind away (.of outside (guardedOverCases_frame k
            (resumeReads away objects cell intrinsic safe head)
            (Q := Ready R base A) ?_ fun v hv => ⟨.safe hv, tail⟩)) ih
          exact fun next h => ⟨h.1, List.forall_mem_append.mpr ⟨h.2, tail⟩⟩
        case raise v =>
          by_cases roots : ∀ node ∈ CoreJS.Frame.nodes f, A node
          · exact over (c := (.raise v, [f])) ⟨safe, savedRoots_cons.mpr ⟨roots, savedRoots_nil⟩⟩ rfl tail
          cases head <;> first | contradiction | exact ih (.raise v, k) ⟨.safe safe, tail⟩
        all_goals exact over (c := (_, [])) ⟨safe, savedRoots_nil⟩ rfl saved
    cases entry with
    | safe h => exact safely h
    | @args env args h =>
      cases args with
      | nil => exact ih (.ret (.vals []), stack) ⟨.safe (by simp [ControlSafe, ResultSafe]), saved⟩
      | cons a rest =>
        obtain ⟨head, tail⟩ := List.forall_mem_cons.mp h
        exact ih (.expr env a.argument.2, .argHead env a.argument.1 rest :: stack) ⟨.expr head, push (.args tail) saved⟩
    | @expr env a h =>
      have enter {e : Expr} {f : Machine.Frame} (h : Reads R base A env e) (hf : Saves R base A f) :=
        ih (.expr env e, f :: stack) ⟨.expr h, push hf saved⟩
      have operands {args : List Expr} {f : Machine.Frame} (h : ∀ a ∈ args, Reads R base A env a.argument.2)
          (hf : ∀ node ∈ CoreJS.Frame.nodes f, A node) :=
        ih (.args env args, f :: stack) ⟨.args h, push (.safe hf) saved⟩
      cases h with
      | closed scope roots =>
        rw [← scope (Agree.capture env _) (k := stack) (l := stack) ⟨fun _ _ => rfl, fun _ _ => rfl⟩]
        exact safely roots
      | @source x c v flag found hc live safe =>
        refine FrameOn.congr away (ih (.ret (.val v), stack) ⟨.safe safe, saved⟩) fun s fixed => ?_
        have read : readVar env x s = .ok v s := by
          simp only [readVar, found, M.bind_apply, getState, fixed c hc, live]
          rfl
        change _ = (Next.over stack <$> guarded (do give (.val (← readVar env x))) >>= Machine.run n) s
        simp only [map_eq_pure_bind, guarded, attempt, M.bind_apply, read]
        rfl
      | call f h => exact enter f (.call h)
      | method o key h => exact enter o (.methodBase key h)
      | new f h => exact enter f (.new h)
      | prim h => exact operands (f := .primArgs _) h (by simp [CoreJS.Frame.nodes])
      | array h => exact operands (f := .arrayDone) h (by simp [CoreJS.Frame.nodes])
      | get o key => exact enter o (.get key)
      | binary a b => exact enter a (.binary b)
      | logical a b => exact enter a (.logical b)
      | cond c a b => exact enter c (.cond a b)
      | seq a b => exact enter a (.seq b)

end

inductive ReadsStmt (R : Addr → Prop) (base : Addr → Option Binding) (A : HeapNode → Prop) (env : Env) :
    Stmt → Prop
  | closed {st} : supported st = true → Env.Safe A (env.capture st.free) → ReadsStmt R base A env st
  | expr {a} : enters a = true → Reads R base A env a → ReadsStmt R base A env (.expr a)
  | decl {kind x a} : (∀ c, env.vars.lookup x = some c → A (.cell c)) → Reads R base A env a →
      ReadsStmt R base A env (.decl kind x a)

theorem statement {st : Stmt} (away : Away r R A) (outside : ∀ c, R c → c.region ≠ r)
    (objects : ∀ a : Addr, Runs G r a.region → A (.obj a))
    (cell : ∀ a : Addr, Runs G r a.region → A (.cell a)) (intrinsic : ∀ i, A (.obj ⟨0, i⟩))
    (reads : ReadsStmt R base A env st) (n : Nat) :
    FrameOn G r R base A (FlowSafe A) (Machine.execStmt (n+2) env st : M w Flow) := by
  have finish {c : Config} (ready : Ready R base A c) :
      FrameOn G r R base A (FlowSafe A) (Machine.run (W := w) (n+1) c >>= Ret.flow?) := by
    refine FrameOn.bind away (run away outside objects cell intrinsic (n+1) c ready) fun out ok => .of outside ?_
    cases out <;> first | exact reachFrame_unknown r R [] A _ _ | exact reachFrame_pure r R [] A _ ok
  cases reads with
  | closed scope roots =>
    rw [← MachineScope.statement (Agree.capture env st.free) scope n]
    exact .of outside (((machineFrames (n+2) away objects cell intrinsic).execute [] (by simp)
      (.stmt (env.capture st.free) st, []) ⟨roots, savedRoots_nil⟩).bind fun _ ok => ok.flow_frame)
  | @expr a start h =>
    have same : (Machine.execStmt (n+2) env (.expr a) : M w Flow) =
        Machine.run (n+1) (.expr env a, [.exprStmt]) >>= Ret.flow? := by
      rw [Machine.execStmt, enterExpr a start]
    rw [same]
    refine finish ⟨.expr h, ?_⟩
    simpa using Saves.safe (f := .exprStmt) (by simp [CoreJS.Frame.nodes])
  | @decl kind x a dest h =>
    refine finish (c := (.expr env a, [.declStmt env kind x])) ⟨.expr h, ?_⟩
    simpa using Saves.decl dest

section
variable (sources : List Addr) (base : Addr → Option Binding) (allowed : HeapNode → Bool) (env : Env)

abbrev Checked (a : Expr) := Reads (· ∈ sources) base (allowed · = true) env a

private def closed? (a : Expr) : Option (PLift (Checked sources base allowed env a)) := do
  let ⟨scope⟩ ← MachineScope.check a
  if roots : (env.capture a.free).nodes.all allowed then
    return ⟨.closed scope (List.all_eq_true.mp roots)⟩
  else none

mutual
def check : (a : Expr) → Option (PLift (Checked sources base allowed env a))
  | .var x =>
    match found : env.vars.lookup x with
    | none => closed? sources base allowed env (.var x)
    | some c =>
      if source : c ∈ sources then
        match live : base c with
        | some ⟨some v, _⟩ =>
          if safe : v.nodes.all allowed then
            some ⟨.source found source live (List.all_eq_true.mp safe)⟩
          else none
        | _ => none
      else closed? sources base allowed env (.var x)
  | .call f args => do return ⟨.call (← check f).down (← checkArgs args).down⟩
  | .callMethod o key args => do return ⟨.method (← check o).down (← check key).down (← checkArgs args).down⟩
  | .new f args => do return ⟨.new (← check f).down (← checkArgs args).down⟩
  | .prim _ args => do return ⟨.prim (← checkArgs args).down⟩
  | .arr args => do return ⟨.array (← checkArgs args).down⟩
  | .get o key => do return ⟨.get (← check o).down (← check key).down⟩
  | .binary _ a b => do return ⟨.binary (← check a).down (← check b).down⟩
  | .logical _ a b => do return ⟨.logical (← check a).down (← check b).down⟩
  | .cond c a b => do return ⟨.cond (← check c).down (← check a).down (← check b).down⟩
  | .seq a b => do return ⟨.seq (← check a).down (← check b).down⟩
  | a => closed? sources base allowed env a

def checkArgs : (args : List Expr) →
    Option (PLift (∀ a ∈ args, Checked sources base allowed env a.argument.2))
  | [] => some ⟨by simp⟩
  | .spreadArg source :: rest => do
    return ⟨List.forall_mem_cons.mpr ⟨(← check source).down, (← checkArgs rest).down⟩⟩
  | a :: rest => do
    if plain : a.argument.1 = false then
      let ⟨head⟩ ← check a
      let ⟨tail⟩ ← checkArgs rest
      return ⟨List.forall_mem_cons.mpr ⟨by cases a <;> first | exact head | contradiction, tail⟩⟩
    else none
end

/-- Any statement may be closed. Expression statements and declarations
may also read the sources. -/
def checkStmt (st : Stmt) :
    Option (PLift (ReadsStmt (· ∈ sources) base (allowed · = true) env st)) :=
  if ok : supported st = true ∧ (env.capture st.free).nodes.all allowed then
    some ⟨.closed ok.1 (List.all_eq_true.mp ok.2)⟩
  else match st with
    | .expr a => do
      if start : enters a = true then return ⟨.expr start (← check sources base allowed env a).down⟩ else none
    | .decl _ x a => do
      if dest : (env.vars.lookup x).all (fun c => allowed (.cell c)) then
        return ⟨.decl (fun c found => by simpa [found] using dest) (← check sources base allowed env a).down⟩
      else none
    | _ => none

end

end Debundle.Checker.MachineLexicalRead
end
