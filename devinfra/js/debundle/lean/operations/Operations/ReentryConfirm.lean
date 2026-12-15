module

public import Operations.ReentryTree

@[expose] public section

namespace EsmSplit.Approaches.Operations.ReentryConfirm

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink ProtocolBranching ReplyTree ReentryPaths

/-- A registration throw has no confirmation. Both completed confirmation
replies are mandatory for every requested callback sequence. -/
structure Route where
  args : List Bool
  answer : Option Reply

def routes (scripts : List (List Bool)) : List Route :=
  scripts.flatMap fun args => [⟨args, none⟩, ⟨args, some accept⟩, ⟨args, some expired⟩]

def Route.path (r : Route) : List Reply :=
  r.args.map (fun a => .returned (.bool a)) ++ [decision r.answer.isNone] ++ r.answer.toList

def Route.stop (r : Route) : ReentryTree.End := if r.answer.isNone then .closed else .done

def Route.value (r : Route) : Val := (r.args.getLast?.map Val.bool).getD .null

def Route.history (r : Route) :=
  r.args.map ReentryTree.event ++ [if r.answer.isNone then "closed" else "done"]

/-- Preserve the complete callback history up to the first different request.
For identical deliveries followed by successful registration, compare the
decision state and the next call, including its remaining code. -/
structure Trace where
  callbacks : ReentryTree.Trace
  args : List Bool
  confirmation : Option Checkpoint

def Agree (a b : Trace) : Prop :=
  ReentryTree.Agree a.callbacks b.callbacks ∧
  (a.args = b.args → ∀ x y, a.confirmation = some x → b.confirmation = some y → x = y)

def agree (a b : Trace) : Except String (PLift (Agree a b)) := do
  let ⟨prefixOk⟩ ← ReentryTree.agree a.callbacks b.callbacks
  if same : a.args = b.args then
    match ax : a.confirmation, by' : b.confirmation with
    | some x, some y =>
      let some ⟨both⟩ := checkpointEq x y | throw "different confirmation point"
      return ⟨prefixOk, by
        intro _ i j hi hj
        rw [ax] at hi
        rw [by'] at hj
        cases hi
        cases hj
        exact both⟩
    | none, _ => return ⟨prefixOk, by simp [ax]⟩
    | _, none => return ⟨prefixOk, by simp [by']⟩
  else return ⟨prefixOk, fun eq => False.elim (same eq)⟩

variable {p q : Program} {h : TreePrefix.Host} {d : Display} {n : Nat} {k : Contract}

/-- Require the stored closure itself to capture the public binding.
Coinciding writes to two different cells do not establish this. -/
def captures (k : Contract) (o : Obj) : Bool :=
  match o.code with
  | some (.closure _ env _) => env.vars.lookup "live" == some k.live
  | _ => false

def Tail (r : Route) (c : Cursor p q (h.world r.path) d n k.registration)
    (sent : Handoff c) (t : State (h.world r.path)) (xs : Trace) : Prop :=
  match r.answer with
  | none => xs.confirmation = none
  | some answer =>
    Handles c.toRequest (.returned (.bool true)) t ∧
    ∃ key, xs.confirmation = some key ∧ Confirmation c sent.obj t r.value r.history (some answer) key

def Valid (p q : Program) (h : TreePrefix.Host) (d : Display) (n : Nat) (k : Contract)
    (r : Route) (xs : Trace) : Prop :=
  ∃ (c : Cursor p q (h.world r.path) d n k.registration) (sent : Handoff c) (t : State (h.world r.path)),
    xs.args = r.args ∧ xs.callbacks.1 = (point c, snapshot sent.handed) ∧
    captures k sent.obj ∧
    ReentryTree.Walk k sent.obj r.stop (n + 1) k.message sent.handed .null [] r.args xs.callbacks.2 t ∧
    AtBoundary k sent.obj t r.value r.history ∧ Tail r c sent t xs

def runRoute (cut : ExchangeCut.Checked p q) (h : TreePrefix.Host) (d : Display)
    (n count : Nat) (k : Contract) (r : Route) :
    Except String (Σ xs, PLift (Valid p q h d n k r xs)) := do
  let c ← root cut (h.world r.path) d n count k.registration
  let sent ← handoff c
  let .isTrue live := (inferInstance : Decidable (captures k sent.obj = true))
    | throw "wrong captured live cell"
  let ⟨ticks, t, ⟨ran⟩⟩ ← ReentryTree.walk k sent.obj r.stop (n + 1) k.message sent.handed .null [] r.args
  let ⟨final⟩ ← boundary k sent.obj t r.value r.history
  let first : ReentryTree.Trace := ((point c, snapshot sent.handed), ticks)
  match answer : r.answer with
  | none =>
    return ⟨⟨first, r.args, none⟩, ⟨c, sent, t, rfl, rfl, live, ran, final, by simp [Tail, answer]⟩⟩
  | some a =>
    have completed : RetainedReply k.slot (n + 1) k.message sent.handed (outcome false) t := by
      have done := ran.finish
      rw [Route.stop, answer] at done
      exact done
    have returned := sent.handles completed
    let ⟨key, ⟨valid⟩⟩ ← confirm cut c sent.obj returned r.value r.history (some a)
    return ⟨⟨first, r.args, some key⟩,
      ⟨c, sent, t, rfl, rfl, live, ran, final, by
        rw [Tail, answer]
        exact ⟨returned, key, rfl, valid⟩⟩⟩

def Covered (p q : Program) (h : TreePrefix.Host) (d : Display) (n : Nat)
    (k : Contract) (scripts : List (List Bool)) : Prop :=
  ∃ traces : List Trace, traces.Pairwise Agree ∧
    ∀ r ∈ routes scripts, ∃ xs ∈ traces, Valid p q h d n k r xs

def check (cut : ExchangeCut.Checked p q) (h : TreePrefix.Host) (d : Display)
    (n count : Nat) (k : Contract) (scripts : List (List Bool)) (cases : List (List Reply)) :
    Except String (PLift (Covered p q h d n k scripts)) := do
  if scripts.isEmpty then throw "empty protocol"
  unless cases.Perm ((routes scripts).map Route.path) do throw "incomplete protocol"
  let ⟨xs, ⟨all⟩⟩ ← TreePrefix.collect agree (runRoute cut h d n count k) (routes scripts)
  return ⟨xs, all⟩

theorem Covered.installed {state : GraphState} {actual : Except String Program} {scripts}
    (all : Covered state.installed state.layout.installed h state.startupDisplay n k scripts)
    (files : state.Readback false actual) {output : Program}
    (installed : (actual >>= (LinkedInput.installTemplates · state.templates)) = .ok output)
    (pair : CheckedProbePair state.installed state.layout.installed)
    {original : CoreJS.Module} (member : original ∈ state.before.modules)
    {cells : EntryExports.Bindings}
    (resolved : EntryExports.resolve original.name pair.before.linked = .ok cells)
    (same : Aliases k cells) :
    Published state.installed original.name k ∧ Published output original.name k ∧
    Covered state.installed output h state.startupDisplay n k scripts ∧
    ∀ r ∈ routes scripts, TreePrefix.Correspond state.installed output (h.world r.path)
      state.startupDisplay n none := by
  rw [Except.ok.inj (installed.symm.trans files.installed)]
  obtain ⟨table, right, perm⟩ :=
    state.layout.publicExports pair.before pair.after original member cells resolved
  refine ⟨⟨pair.before, cells, resolved, same⟩, ⟨pair.after, table, right,
    perm.mem_iff.mp same.1, perm.mem_iff.mp same.2⟩, all, ?_⟩
  intro r mem
  obtain ⟨_, _, covered⟩ := all
  obtain ⟨_, _, c, sent, t, _, _, _, walk, _, tail⟩ := covered r mem
  simp only [TreePrefix.Correspond]
  cases answer : r.answer with
  | none =>
    obtain ⟨left, right⟩ := walk.finish.runs sent
    rw [left, right]
    simp [ReentryTree.result, Route.stop, answer, Observed]
  | some a =>
    rw [Tail, answer] at tail
    obtain ⟨_, _, _, valid⟩ := tail
    exact valid.observe

end EsmSplit.Approaches.Operations.ReentryConfirm

end
