module

public import EsmSplit.CoreJS.Request.Frame

@[expose] public section

/-! Reached lexical reads and the heap envelope for passing an alias source by value. -/

namespace CoreJS

/-- Reading a live lexical binding outside the pivot region returns the same
value after replacing the pivot's heap and cell rows. -/
structure ArgumentRead (r : Nat) (s : State W) (env : Env) (x : Name) (v : Val) : Prop where
  live : readVar env x s = .ok v s
  put : ∀ H C, readVar env x (s.put r H C) = .ok v (s.put r H C)

theorem ArgumentRead.of_cell {env : Env} {x : Name} {a : Addr} {s : State W} {r : Nat} {b : Binding} {v : Val}
    (addr : env.vars.lookup x = some a) (outside : a.region ≠ r)
    (cell : s.cellAt a = some b) (value : b.value = some v) : ArgumentRead r s env x v := by
  obtain ⟨val, writable⟩ := b
  cases value
  refine ⟨by simp only [readVar, addr, M.bind_apply, getState, cell]; rfl, fun H C => ?_⟩
  simp only [readVar, addr, M.bind_apply, getState, State.cellAt_put, ite_eq_right outside, cell]
  rfl

/-- Everything outside the alias region is accessible except its source
binding. Objects allocated alongside that binding may be passed to a call. -/
def readArgumentAllowed (r : Nat) (source : Addr) (node : HeapNode) : Bool :=
  node.addr.region != r && node != .cell source

abbrev ArgumentEnvelope (r : Nat) (source : Addr) (node : HeapNode) : Prop :=
  readArgumentAllowed r source node = true

theorem ArgumentEnvelope.obj {r source} (a : Addr) (hr : a.region ≠ r) : ArgumentEnvelope r source (.obj a) := by
  simp [ArgumentEnvelope, readArgumentAllowed, HeapNode.addr, hr]

theorem ArgumentEnvelope.cell {r source} (a : Addr) (hr : a.region ≠ r) (ne : a ≠ source) :
    ArgumentEnvelope r source (.cell a) := by simp [ArgumentEnvelope, readArgumentAllowed, HeapNode.addr, hr, ne]

theorem ArgumentEnvelope.away {r source} : Away r (· = source) (ArgumentEnvelope r source) := by
  refine ⟨fun node hn => ?_, fun a ha eq => ?_⟩
  · exact (Bool.and_eq_true_iff.mp hn).1 |> bne_iff_ne.mp
  · subst a
    simp [ArgumentEnvelope, readArgumentAllowed] at ha

theorem ArgumentEnvelope.fresh (r : Nat) (src : Addr) (a : Addr) (runs : Runs (· ≠ src.region) r a.region) :
    ArgumentEnvelope r src (.obj a) ∧ ArgumentEnvelope r src (.cell a) := by
  have ne : a ≠ src := fun eq => runs.2 (congrArg Addr.region eq)
  simp [ArgumentEnvelope, readArgumentAllowed, HeapNode.addr, runs.1, ne]

theorem ArgumentEnvelope.intrinsic {r : Nat} (src : Addr) (nz : r ≠ 0) (i : Nat) : ArgumentEnvelope r src (.obj ⟨0, i⟩) := by
  simp [ArgumentEnvelope, readArgumentAllowed, HeapNode.addr, Ne.symm nz]

def liveRead? (r : Nat) (env : Env) (s : State W) (x : Name) :
    Option ((v : Val) ×' PLift (ArgumentRead r s env x v)) := do
  match found : env.vars.lookup x with
  | some a =>
    if outside : a.region ≠ r then
      match cell : s.cellAt a with
      | some ⟨some v, _⟩ =>
        return ⟨v, ⟨ArgumentRead.of_cell found outside cell rfl⟩⟩
      | _ => none
    else none
  | none => none

/-- Values already read by a direct call. Only the remaining operands
need the lexical environment. Keep the source address and the envelope
so the evaluator and the machine check the same live inputs. -/
structure ArgumentSite (s : State W) (r : Nat) (source : Addr) (env : Env)
    (fn x : Name) (tail : List Expr) where
  callee : Val
  first : Val
  resolves : env.vars.lookup x = some source
  fnRead : ArgumentRead r s env fn callee
  firstRead : ArgumentRead r s env x first
  region : r ≠ 0 ∧ s.region ≠ r ∧ s.region ≠ source.region
  access : Access [] (ArgumentEnvelope r source) s
  fnSafe : ∀ node ∈ callee.nodes, ArgumentEnvelope r source node
  firstSafe : ∀ node ∈ first.nodes, ArgumentEnvelope r source node
  tailSafe : ∀ node ∈ (env.capture (freeExprs tail)).nodes, ArgumentEnvelope r source node

def argumentSite? (s : State W) (r : Nat) (source : Addr) (env : Env)
    (fn x : Name) (tail : List Expr) : Option (ArgumentSite s r source env fn x tail) := do
  if resolves : env.vars.lookup x = some source then
    let allowed := readArgumentAllowed r source
    if region : r ≠ 0 ∧ s.region ≠ r ∧ s.region ≠ source.region then
      let ⟨f, ⟨callee⟩⟩ ← liveRead? r env s fn
      let ⟨v, ⟨receiver⟩⟩ ← liveRead? r env s x
      if checked : accessOk s [] allowed = true ∧ f.nodes.all allowed = true ∧
          v.nodes.all allowed = true ∧ (env.capture (freeExprs tail)).nodes.all allowed = true then
        have ⟨access, fsafe, vsafe, scope⟩ := checked
        return ⟨f, v, resolves, callee, receiver, region, accessOk_sound access,
          List.all_eq_true.mp fsafe, List.all_eq_true.mp vsafe, List.all_eq_true.mp scope⟩
      else none
    else none
  else none

/-- The declaration reads the source through its own scope, and writes a cell
owned by its allocation region. The caller checks its argument against this
same source address, even if its local spelling is different. -/
structure ArgumentAlias (r : Nat) (env : Env) (name x : Name) where
  source : Addr
  dest : Addr
  read : env.vars.lookup x = some source
  write : env.vars.lookup name = some dest
  own : dest.region = r

def argumentAlias? (r : Nat) (env : Env) (name x : Name) : Option (ArgumentAlias r env name x) := do
  match hsrc : env.vars.lookup x, hdest : env.vars.lookup name with
  | some source, some dest =>
    if own : dest.region = r then return ⟨source, dest, hsrc, hdest, own⟩ else none
  | _, _ => none

end CoreJS

end
