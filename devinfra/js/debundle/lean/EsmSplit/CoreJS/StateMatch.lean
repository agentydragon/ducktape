module

public import EsmSplit.CoreJS.SyntaxMatch
public import EsmSplit.CoreJS.Runtime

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
  -- A standalone await resumes at the remaining statements. Other saved
  -- frame shapes still fall through to none.
  | .awaitContinuation [.exprStmt, .stmtsRest env rest] promise rejected,
    .awaitContinuation [.exprStmt, .stmtsRest env' rest'] promise' rejected' => do
    let ⟨e⟩ ← scalarEq env env'
    let ⟨body⟩ ← listEq SyntaxMatch.stmtEq rest rest'
    let ⟨p⟩ ← scalarEq promise promise'
    let ⟨r⟩ ← scalarEq rejected rejected'
    return ⟨e ▸ body ▸ p ▸ r ▸ rfl⟩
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

/- Match a complete state, including heap addresses, objects, the host state,
and the world's handed handles. -/
def state {w : World} [DecidableEq w.σ] : MatchEq (State w)
  | ⟨heap, cells, region, out, jobs, errors, ⟨worldState, handed⟩, display⟩,
    ⟨heap', cells', region', out', jobs', errors', ⟨worldState', handed'⟩, display'⟩ => do
    let ⟨h⟩ ← arrayMatch (arrayMatch objMatch) heap heap'
    let ⟨c⟩ ← scalarEq cells cells'
    let ⟨r⟩ ← scalarEq region region'
    let ⟨o⟩ ← scalarEq out out'
    let ⟨j⟩ ← scalarEq jobs jobs'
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
