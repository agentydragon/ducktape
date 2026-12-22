module

import Checker.StaticSegment

open CoreJS Debundle.Checker

/-- Check the interval itself so that a successful adjacent replay cannot
hide a gap in the scan. Only the last allocation can read an uninitialized cell. -/
private def permutations (label : String) (p : Program) : IO Unit := do
  let .ok linked state := link p (initialState World.probe p.regions []) | throw (IO.userError "mixed link")
  let seed :: body := unitsOf linked | throw (IO.userError "mixed rows")
  let .ok () ready := Machine.runUnits 32 [seed] state | throw (IO.userError "mixed prefix")
  let facts := MachineLiveBindings.Facts.linked ready
  let path := MachineLiveBindings.analyze facts none body
  for a in body do
    for b in body.filter (·.id != a.id) do
      for c in body.filter (fun u => u.id != a.id && u.id != b.id) do
        let some d := body.find? (fun u => ![a.id,b.id,c.id].contains u.id)
          | throw (IO.userError "missing fourth row")
        let target := [a,b,c,d]
        let some slots := Schedule.inventory? body target | throw (IO.userError "mixed inventory")
        let interval := MachineExchange.interval? body target facts ready.heap.size slots path
        let expected ← match Machine.runUnits 64 target ready with
          | .ok () _ => pure true
          | .throw (.error .reference _) _ => pure false
          | _ => throw (IO.userError "unexpected mixed execution")
        unless interval.isOk == expected do
          throw (IO.userError s!"{label} at {target.map LinkedUnit.id}")

private def mixed : IO Unit := do
  for (field,name) in [(false,"seed"), (false,"copy"), (true,"seed"), (true,"copy")] do
    let array := fun v => Stmt.decl .const "array" (.arr [v])
    let record := fun v => Stmt.decl .const "obj" (.obj [.init (.str "x") v])
    let (other,reader) := if field then (array,record) else (record,array)
    let p := Program.single [.decl .var "seed" (.num 7), .decl .const "copy" (.var "seed"),
      other (.num 1), .decl .var "marker" (.bool true), reader (.var name)]
    permutations s!"mixed {name} read (field={field})" p

private def multi : IO Unit := do
  let es := [Expr.var "a", .num 0, .var "b", .var "a"]
  let record := Expr.obj [.init (.str "x") (.var "a"), .init (.str "y") (.var "b"),
    .init (.str "z") (.var "a")]
  let repeated := Expr.obj [.init (.str "x") (.var "a"), .init (.str "x") (.var "b")]
  for (label,rhs) in [("dense",Expr.arr es), ("sparse",.prim (.sparseArray [1]) es),
      ("record",record), ("duplicate",repeated)] do
    let p := Program.single [.decl .var "seed" (.num 7), .decl .const "a" (.var "seed"),
      .decl .const "b" (.num 9), .decl .const "gap" (.arr []), .decl .const "out" rhs]
    permutations label p

/-- Each reader needs both initializers, but no other reader. Reversing
them tests the scan directly, without constructing an exchange script. -/
private def manyInputs (count : Nat) : IO Unit := do
  let readers := (List.range count).map fun i =>
    let rhs := if i % 2 == 0 then Expr.arr [.var "a", .var "b", .var "a"]
      else .obj [.init (.str "x") (.var "a"), .init (.str "y") (.var "b")]
    Stmt.decl .const s!"item{i}" rhs
  let p := Program.single ([.decl .const "a" (.num 1), .decl .const "b" (.num 2)] ++ readers)
  let .ok linked state := link p (initialState World.probe p.regions []) | throw (IO.userError "many link")
  let rows := unitsOf linked
  let a :: b :: body := rows | throw (IO.userError "many rows")
  let facts := MachineLiveBindings.Facts.linked state
  let path := MachineLiveBindings.analyze facts none rows
  let rev := body.reverse
  for (target,ok) in [(a :: b :: rev,true), (a :: (rev ++ [b]),false)] do
    let some slots := Schedule.inventory? rows target | throw (IO.userError "many inventory")
    unless (MachineExchange.interval? rows target facts state.heap.size slots path).isOk == ok do
      throw (IO.userError "wrong dependency in mixed reversal")

private def barrier : IO Unit := do
  let p := Program.single [.decl .var "x" (.num 1), .decl .const "a" (.arr []),
    .expr (.var "x"), .decl .const "b" (.arr []), .decl .const "y" (.var "x")]
  let .ok linked state := link p (initialState World.probe p.regions []) | throw (IO.userError "barrier link")
  let rows := unitsOf linked
  let [x,a,read,b,y] := rows | throw (IO.userError "barrier rows")
  let facts := MachineLiveBindings.Facts.linked state
  let path := MachineLiveBindings.analyze facts none rows
  for (target,ok) in [([a,x,read,y,b],true), ([a,x,y,read,b],false)] do
    let some slots := Schedule.inventory? rows target | throw (IO.userError "barrier inventory")
    unless (MachineExchange.interval? rows target facts state.heap.size slots path).isOk == ok do
      throw (IO.userError "mixed scan lost or crossed a barrier")

/-- Separately linked modules can share a large scope within each schedule
without sharing it across schedules. A pausing initializer needs exact
scope equality even if only an unused binding differs. -/
private def orderedScopes : IO Unit := do
  let ids := List.range 10000
  let vars := ids.map fun i => (s!"x{i}", Addr.mk 0 i)
  let left : Env := ⟨vars, .undef, none⟩
  let right : Env := ⟨vars.reverse.reverse, .undef, none⟩
  let rows := fun (env : Env) => ids.map fun i =>
    (i, Stmt.decl .const s!"x{i}" (.prim .awaitValue [.num 1]), env)
  unless (MachineExchange.checkOrdered (rows left) (rows right)).isOk do
    throw (IO.userError "equal module scopes refused")
  let other := { right with vars := ("unused", ⟨0, ids.length⟩) :: right.vars }
  let plain := fun (env : Env) => (0, Stmt.expr (.var "x0"), env)
  let pause := fun (env : Env) => (1, Stmt.decl .const "x1" (.prim .awaitValue [.num 1]), env)
  let source := [plain left, pause left]
  unless (MachineExchange.checkOrdered source [plain other, pause right]).isOk do
    throw (IO.userError "scope equality not restored")
  for target in [[plain right, pause other], [plain other, pause other]] do
    let .error "unsupported suffix scope" := MachineExchange.checkOrdered source target
      | throw (IO.userError "accepted a pausing initializer in a changed scope")

public def main : IO Unit := do
  orderedScopes
  mixed
  multi
  manyInputs 256
  barrier
  -- One rank per occurrence; the proof need not materialize the
  -- 32,640 adjacent exchanges of this permutation.
  let many := Program.single ((List.range 256).map fun i => .decl .const s!"v{i}" (.num 1))
  let .ok scope _ := link many (initialState World.probe many.regions [])
    | throw (IO.userError "large reversal link")
  let rows := unitsOf scope
  unless rows.length == 256 && (MachineExchange.segment? rows rows.reverse).isOk do
    throw (IO.userError "independent reversal refused")
  -- Every copy reads the same live binding. Require the scan itself to
  -- justify all inversions, even with a conditional in the shared prefix.
  let aliases := Program.single ([.decl .const "flag" (.bool true),
    .ite (.var "flag") (.expr (.num 1)) (.expr (.num 2)), .decl .var "seed" (.num 7)] ++
    (List.range 256).map fun i => .decl .const s!"v{i}" (.var "seed"))
  let .ok linked ready := link aliases (initialState World.probe aliases.regions [])
    | throw (IO.userError "large read reversal link")
  let flag :: branch :: seed :: copies := unitsOf linked | throw (IO.userError "copy prefix")
  let facts := MachineLiveBindings.Facts.linked ready
  let before := flag :: branch :: seed :: copies
  let after := flag :: branch :: seed :: copies.reverse
  unless (MachineExchange.segment? before after facts).isOk do
    throw (IO.userError "independent reads missing from dependency scan")
  if (MachineExchange.segment? before ([flag,branch] ++ copies ++ [seed]) facts).isOk then
    throw (IO.userError "read crossed its mutable supplier")
  -- The heap proof should consume one region footprint per allocation,
  -- even when every array reads the same live cell.
  for source in ["seed", "a0"] do
    let arrays := Program.single ([.decl .var "seed" (.num 1)] ++
      (List.range 128).map fun i =>
        .decl .const s!"a{i}" (.arr [.var (if i == 127 then source else "seed")]))
    let .ok graph state := link arrays (initialState World.probe arrays.regions [])
      | throw (IO.userError "array link")
    let _ :: body := unitsOf graph | throw (IO.userError "array prefix")
    let some slots := Schedule.inventory? body body.reverse | throw (IO.userError "array index")
    let facts := MachineLiveBindings.Facts.linked state
    let path := MachineLiveBindings.analyze facts none body
    let interval := MachineExchange.interval? body body.reverse facts state.heap.size slots path
    unless interval.isOk == (source == "seed") do
      throw (IO.userError "wrong array region dependency")
  let p := Program.single [.decl .const "a" (.num 1), .decl .const "b" (.num 2),
    .decl .const "c" (.num 3), .expr (.var "a")]
  let .ok linked ready := link p (initialState World.probe p.regions []) | throw (IO.userError "link")
  let [a,b,c,read] := unitsOf linked | throw (IO.userError "rows")
  let source := [a,b,c,read]
  let moved := [c,b,a,read]
  let some ⟨all⟩ := MachineExchange.checkSegments? source moved
    | throw (IO.userError "independent writes before a barrier were refused")
  have _same := all World.probe 0
  for rows in [source, moved] do
    let .ok () final := Machine.runUnits 20 rows ready | throw (IO.userError "machine stopped")
    let .ok (.num 1) _ := readVar a.env "a" final | throw (IO.userError "missing a")
    let .ok (.num 3) _ := readVar c.env "c" final | throw (IO.userError "missing c")
  if (MachineExchange.checkStatic? source moved (some [])).isSome then
    throw (IO.userError "accepted the wrong supplied script")
  let some dest := a.env.vars.lookup "a" | throw (IO.userError "missing cell")
  let alias : LinkedUnit := (b.id, b.stmt, {b.env with vars := ("b", dest) :: b.env.vars})
  for (left, right) in [([a,alias], [alias,a]), (source, [c,b,read,a]),
      (source, [c,alias,a,read]), (source, [c,b,b,read])] do
    if (MachineExchange.checkSegments? left right).isSome then
      throw (IO.userError "accepted a reversed alias, crossed barrier, changed capture or duplicate")
