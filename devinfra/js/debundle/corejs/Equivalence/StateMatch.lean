module

public import CoreJS.Equivalence.SyntaxMatch
public import CoreJS.Runtime.Dispatch

@[expose] public section

namespace CoreJS.StateMatch

open SyntaxMatch (MatchEq scalarEq listEq optionEq)

def arrayMatch (element : MatchEq α) : MatchEq (Array α) := fun a b =>
  (listEq element a.toList b.toList).map fun h => ⟨Array.toList_inj.mp h.down⟩

def fieldMatch : MatchEq (PropertyKey × Expr)
  | (a, v), (b, w) => do
    let ⟨name⟩ ← scalarEq a b
    let ⟨initial⟩ ← SyntaxMatch.exprEq v w
    return ⟨name ▸ initial ▸ rfl⟩

/-- A suspended call saves the completed arguments, the expressions still
to evaluate, and the callee and receiver selected before argument evaluation.
Only compare frames whose entire payload we can match. -/
def frameMatch : MatchEq Machine.Frame
  | .argHead env spread rest, .argHead env' spread' rest' => do
    let ⟨e⟩ ← scalarEq env env'
    let ⟨s⟩ ← scalarEq spread spread'
    let ⟨args⟩ ← listEq SyntaxMatch.exprEq rest rest'
    return ⟨e ▸ s ▸ args ▸ rfl⟩
  | .argTail vs, .argTail vs' => do
    let ⟨args⟩ ← scalarEq vs vs'
    return ⟨args ▸ rfl⟩
  | .callArgs callee receiver, .callArgs callee' receiver' => do
    let ⟨f⟩ ← scalarEq callee callee'
    let ⟨r⟩ ← scalarEq receiver receiver'
    return ⟨f ▸ r ▸ rfl⟩
  | .assignPut env (.name x), .assignPut env' (.name x') => do
    let ⟨e⟩ ← scalarEq env env'
    let ⟨n⟩ ← scalarEq x x'
    return ⟨e ▸ n ▸ rfl⟩
  | .exprStmt, .exprStmt => some ⟨rfl⟩
  | .stmtsRest env rest, .stmtsRest env' rest' => do
    let ⟨e⟩ ← scalarEq env env'
    let ⟨body⟩ ← listEq SyntaxMatch.stmtEq rest rest'
    return ⟨e ▸ body ▸ rfl⟩
  | _, _ => none

def codeMatch : MatchEq Code
  | .derived, .derived => some ⟨rfl⟩
  | .derivedFields env fields, .derivedFields env' fields' => do
    let ⟨c⟩ ← scalarEq env env'
    let ⟨inits⟩ ← listEq fieldMatch fields fields'
    return ⟨c ▸ inits ▸ rfl⟩
  | .derivedBody before args f env fields, .derivedBody before' args' g env' fields' => do
    let ⟨p⟩ ← listEq SyntaxMatch.stmtEq before before'
    let ⟨a⟩ ← SyntaxMatch.superCallEq args args'
    let ⟨b⟩ ← SyntaxMatch.funcEq f g
    let ⟨c⟩ ← scalarEq env env'
    let ⟨inits⟩ ← listEq fieldMatch fields fields'
    return ⟨p ▸ a ▸ b ▸ c ▸ inits ▸ rfl⟩
  | .host a, .host b => (scalarEq a b).map fun h => ⟨congrArg Code.host h.down⟩
  | .closure f e fields, .closure g e' fields' => do
    let ⟨function⟩ ← SyntaxMatch.funcEq f g
    let ⟨env⟩ ← scalarEq e e'
    let ⟨inits⟩ ← listEq fieldMatch fields fields'
    return ⟨function ▸ env ▸ inits ▸ rfl⟩
  | .awaitResume rest env target promise rejected, .awaitResume rest' env' target' promise' rejected' => do
    let ⟨body⟩ ← listEq SyntaxMatch.stmtEq rest rest'
    let ⟨e⟩ ← scalarEq env env'
    let ⟨t⟩ ← scalarEq target target'
    let ⟨p⟩ ← scalarEq promise promise'
    let ⟨r⟩ ← scalarEq rejected rejected'
    return ⟨body ▸ e ▸ t ▸ p ▸ r ▸ rfl⟩
  | .awaitContinuation frames promise rejected, .awaitContinuation frames' promise' rejected' => do
    let ⟨stack⟩ ← listEq frameMatch frames frames'
    let ⟨p⟩ ← scalarEq promise promise'
    let ⟨r⟩ ← scalarEq rejected rejected'
    return ⟨stack ▸ p ▸ r ▸ rfl⟩
  | .opaque code part cells ctor, .opaque code' part' cells' ctor' => do
    let ⟨c⟩ ← scalarEq code code'
    let ⟨p⟩ ← scalarEq part part'
    let ⟨s⟩ ← scalarEq cells cells'
    let ⟨t⟩ ← scalarEq ctor ctor'
    return ⟨c ▸ p ▸ s ▸ t ▸ rfl⟩
  | _, _ => none

def objMatch : MatchEq Obj
  | ⟨proto, props, code, kind, extensible, revision, snapshot⟩,
    ⟨proto', props', code', kind', extensible', revision', snapshot'⟩ => do
    let ⟨p⟩ ← scalarEq proto proto'
    let ⟨ps⟩ ← scalarEq props props'
    let ⟨c⟩ ← optionEq codeMatch code code'
    let ⟨k⟩ ← scalarEq kind kind'
    let ⟨f⟩ ← scalarEq extensible extensible'
    let ⟨rev⟩ ← scalarEq revision revision'
    let ⟨keys⟩ ← scalarEq snapshot snapshot'
    return ⟨p ▸ ps ▸ c ▸ k ▸ f ▸ rev ▸ keys ▸ rfl⟩

/-- State matching must witness actual equality, including the saved queue
representation. Comparing just the FIFO contents suffices for observations
but cannot justify substituting one state for another. -/
def jobsMatch : MatchEq JobQueue
  | .empty, .empty => some ⟨rfl⟩
  | .next first ⟨back, front⟩, .next first' ⟨back', front'⟩ => do
    let ⟨h⟩ ← scalarEq first first'
    let ⟨b⟩ ← scalarEq back back'
    let ⟨f⟩ ← scalarEq front front'
    return ⟨h ▸ b ▸ f ▸ rfl⟩
  | _, _ => none

/- Match a complete state, including heap addresses, objects, the host state,
and the world's handed handles. -/
def state {w : World} [DecidableEq w.σ] : MatchEq (State w)
  | ⟨heap, cells, region, out, jobs, errors, ⟨worldState, handed⟩, display⟩,
    ⟨heap', cells', region', out', jobs', errors', ⟨worldState', handed'⟩, display'⟩ => do
    let ⟨h⟩ ← arrayMatch (arrayMatch objMatch) heap heap'
    let ⟨c⟩ ← scalarEq cells cells'
    let ⟨r⟩ ← scalarEq region region'
    let ⟨o⟩ ← scalarEq out out'
    let ⟨j⟩ ← jobsMatch jobs jobs'
    let ⟨e⟩ ← scalarEq errors errors'
    let ⟨w⟩ ← scalarEq worldState worldState'
    let ⟨i⟩ ← scalarEq handed handed'
    let ⟨d⟩ ← scalarEq display display'
    return ⟨h ▸ c ▸ r ▸ o ▸ j ▸ e ▸ w ▸ i ▸ d ▸ rfl⟩

/- The ordinary probe has Unit host state, so the generic matcher's equality
instance is available without additional assumptions. -/
def probe : MatchEq (State World.probe) := by
  letI : DecidableEq World.probe.σ := by
    change DecidableEq Unit
    infer_instance
  exact state

end CoreJS.StateMatch

end
