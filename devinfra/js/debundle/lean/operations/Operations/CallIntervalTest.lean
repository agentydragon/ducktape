module

import Operations.ArithmeticCuts
import Operations.CallInterval
import Operations.ReachedCallGuard

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations ReachedCallEffects ReachedCallGuard
open ProjectedSchedule ScheduleFrontier SemanticCut

private structure Mark (u : LinkedUnit) where
  id : Nat
  env : Env
  name : Name
  rhs : Expr
  dest : Addr
  v : Val
  row : u = peerRow id env name rhs
  bound : env.vars.lookup name = some dest
  lit : rhs.literalValue? = some v

private def mark? : (u : LinkedUnit) → Option (Mark u)
  | (i,.decl .const x e,env) => do
    let ⟨dest, bound⟩ ← (env.vars.lookup x).attach
    let ⟨v, lit⟩ ← e.literalValue?.attach
    return ⟨i,env,x,e,dest,v,rfl,bound,lit⟩
  | _ => none

private abbrev engine (machine : Bool) (n : Nat) : List LinkedUnit → M w Unit :=
  if machine then Machine.runUnits n else runUnits n

/-- One saved writer; its checked closure and live counter survive each
successful literal peer. There is no budget or other premise on the tail. -/
private def writerSteps {s : State World.probe} {i env f x} (h : Writer s i env f x)
    {row : Nat → LinkedUnit} {p : Plan} (lo c : Nat)
    (call : row c = callRow i env f x) (callEffect : p.effect c = h.effects)
    (marks : ∀ k, k < c → Mark (row k))
    (effects : ∀ k hk, p.effect k = effect [] [(marks k hk).dest])
    (safe : ∀ k hk, (marks k hk).dest ∉ [h.src,h.call.cell])
    (machine : Bool) (w : World) (d : Display) (n : Nat) :
    CallInterval.Steps p lo c row (engine machine n) (linkState w d s) where
  R := fun _ t => ∃ q, t = linkState w d q ∧ Guard s q [h.src,h.call.cell] h.call.fn
  start := fun _ => ⟨s, rfl, ⟨fun _ _ => rfl, rfl⟩⟩
  advance := by
    intro k _ lt _ t u kept hit
    obtain ⟨q,rfl,g⟩ := kept
    have hk : k < c := by omega
    let m := marks k hk
    let next : State World.probe := {q.assign m.dest m.v with region := 0}
    let step := ScalarFrames.Write.literal (id := m.id) (kind := .const) (by decide) m.bound m.lit
    rw [m.row] at hit
    have post : u = linkState w d next := by
      cases machine
      · rw [show engine false n = runUnits (W := w) n from rfl, step.evalStep] at hit
        split at hit <;> cases hit
        rfl
      · rw [show engine true n = Machine.runUnits (W := w) n from rfl, step.machineStep] at hit
        split at hit <;> cases hit
        rfl
    exact ⟨next,post,⟨fun a ha => (q.cellAt_assign_other m.dest m.v a fun eq =>
      safe k hk (eq ▸ ha)).trans (g.bindings _ ha),g.object⟩⟩
  pair := by
    intro k _ hk _ ind _ _ t kept
    obtain ⟨q,rfl,g⟩ := kept
    let m := marks k hk
    have guard : Independent (effect [] [m.dest]) (carryWriter h g).effects := by
      rw [effects k hk, callEffect] at ind
      exact ind
    have cert := writer (j := m.id) (carryWriter h g) m.bound m.lit guard
    have swap := ReachedCallCut.pair cert rfl rfl (w := w) (d := d) rfl n
    rw [m.row,call]
    cases machine
    · exact swap.1.symm
    · exact swap.2.symm

private def table (a b d call : Effect) : Nat → Effect
  | 0 => a | 1 => b | 2 => d | 3 => call | _ => none

private def order (lo : Nat) := (List.range 3).take lo ++ [3] ++ (List.range 3).drop lo ++ [4]

public def main : IO Unit := do
  let prog := Program.single [
    .decl .let_ "counter" (.num 0),
    .funDecl (.mk (.fixed "inc") .normal false [] (NullaryWriter.body "counter" 1 42) none),
    .decl .const "a" (.num 1), .decl .const "b" (.num 2), .decl .const "d" (.num 3),
    .decl .const "result" (.call (.var "inc") []), .throw (.num 11)]
  let l ← IO.ofExcept (checkLink prog)
  let [seed,hoist,a,b,d,call,tail] := unitsOf l.linked | throw (IO.userError "unexpected interval rows")
  let .ok () s := Machine.runUnits 128 [seed,hoist] l.ready | throw (IO.userError "writer not reached")
  let (id,.decl .const x (.call (.var f) []),env) := call | throw (IO.userError "different call")
  let some h := Writer.check? s id env f x | throw (IO.userError "different reached closure")
  let some ma := mark? a | throw (IO.userError "missing first marker")
  let some mb := mark? b | throw (IO.userError "missing middle marker")
  let some md := mark? d | throw (IO.userError "missing last marker")
  let fx := table (effect [] [ma.dest]) (effect [] [mb.dest]) (effect [] [md.dest]) h.effects
  let row : Nat → LinkedUnit := fun | 0 => a | 1 => b | 2 => d | 3 => callRow id env f x | _ => tail
  let marks : ∀ k, k < 3 → Mark (row k) := fun k hk => by
    match k with
    | 0 => exact ma | 1 => exact mb | 2 => exact md | n+3 => omega
  let .isTrue safeA := (inferInstance : Decidable (ma.dest ∉ [h.src,h.call.cell])) | throw (IO.userError "first alias")
  let .isTrue safeB := (inferInstance : Decidable (mb.dest ∉ [h.src,h.call.cell])) | throw (IO.userError "middle alias")
  let .isTrue safeD := (inferInstance : Decidable (md.dest ∉ [h.src,h.call.cell])) | throw (IO.userError "last alias")
  let snap : LinkedUnit := (b.id, .decl .const "b" (.var "counter"), b.env)
  let some captured := MachineIntrinsicBudget.capture? [] s b.env "b" (.var "counter") .const |
    throw (IO.userError "unreached snapshot")
  let .isTrue reads := (inferInstance : Decidable (h.call.cell ∈ captured.source.cells)) |
    throw (IO.userError "snapshot missed the actual captured cell")
  have _conflict := writerSnapshot (ws := [captured.dest]) h reads
  for lo in List.range 4 do
    let idx := ScheduleIndex.ofKeys (List.range 5) (order lo)
    let .isTrue ok := decEq (idx.validate fx) true | throw (IO.userError "index rejected literal peers")
    for run in [runUnits 128, Machine.runUnits 128] do
      let .throw (.num n) t := run (idx.target.map row) s | throw (IO.userError "lost throwing tail")
      unless n == 11 && (t.cellAt h.call.cell).bind Binding.value == some (.num 1) do
        throw (IO.userError "wrong counter or throw value")
    if lo == 3 then
      if (EarlierMove.check? idx ok).isSome then throw (IO.userError "identity moved a row")
      continue
    let some move := EarlierMove.check? idx ok | throw (IO.userError "missed interval")
    let .isTrue moved := decEq move.moved 3 | throw (IO.userError "different moved slot")
    unless move.lo == lo do throw (IO.userError "different insertion slot")
    let p := ArithmeticCuts.plan ok
    have shape : CallInterval.Shape p move.lo 3 :=
      CallInterval.ofMove (p := p) move rfl moved (fun _ _ lt le => ⟨lt,.inl le⟩)
    have provide := writerSteps (p := p) (row := row) h move.lo 3 rfl rfl marks
      (fun k hk => by match k with | 0 | 1 | 2 => rfl | n+3 => omega)
      (fun k hk => by match k with | 0 => exact safeA | 1 => exact safeB | 2 => exact safeD | n+3 => omega)
    have _both := fun w d n => CallInterval.both shape n (provide false w d n) (provide true w d n)
    if lo < 2 then
      -- A snapshot into b's destination would read the writer's counter.
      let snapshot := table (effect [] [ma.dest]) (peerEffects captured) (effect [] [md.dest]) h.effects
      if idx.validate snapshot then throw (IO.userError "index ignored crossed snapshot")
      let changed := fun k => if k = 1 then snap else row k
      for run in [runUnits 128, Machine.runUnits 128] do
        let .throw (.num first) original := run (idx.source.map changed) s | throw (IO.userError "source did not throw")
        let .throw (.num second) moved := run (idx.target.map changed) s | throw (IO.userError "candidate did not throw")
        unless first == 11 && second == 11 &&
            (original.cellAt captured.dest).bind Binding.value == some (.num 0) &&
            (moved.cellAt captured.dest).bind Binding.value == some (.num 1) do
          throw (IO.userError "lost the snapshot counterexample")
