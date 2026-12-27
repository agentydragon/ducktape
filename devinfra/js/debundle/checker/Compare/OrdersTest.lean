module

import Checker.Compare.Certify

open CoreJS CoreJS.LinkedBehavior Debundle.Checker Debundle.Checker.Relational

private def arrow (params : List Name) (body : List Stmt) : Expr :=
  .func (.mk (.fixed "") .arrow false params body none)

private def const (x : Name) (e : Expr) : Stmt := .decl .const x e
private def call (f : Name) (args : List Expr := []) : Expr := .call (.var f) args
private def host (args : List Expr := []) : Expr := .call (.host (.embedder "external")) args
private def record (n : Float) : Expr := .obj [.init (.str "v") (.num n)]
private def read (x : Name) : Expr := .get (.var x) (.str "v")
private def run (e : Expr) : Stmt := .expr e
private def set (x : Name) (e : Expr) : Stmt := .expr (.assign (.var x) e)
private def put (x : Name) (e : Expr) : Stmt := .expr (.assign (.member (.var x) (.str "v")) e)

private inductive Verdict where
  | equal
  | withPromise
  /-- The orders run different unknown statements. -/
  | order
  | memory
  | lost
  | throws
  | other
  deriving BEq, Repr

private def result (ps : List HostPromise) (body : List Stmt) (order : List Nat) : IO (Except Refusal Bool) := do
  let rows := (List.range body.length).zip body
  let program (rows : List (Nat × Stmt)) := Program.mk "main" [⟨"main", [], rows, []⟩]
  unless order.mergeSort == List.range body.length do throw (IO.userError "not a permutation")
  let pair ← IO.ofExcept (checkProbePair (program rows) (program (order.filterMap (rows[·]?))))
  return (certify ps pair).map (·.1)

private def verdict : Except Refusal Bool → Verdict
  | .ok false => .equal
  | .ok true => .withPromise
  | .error r => match r.why with
    | .order => .order
    | .memory _ => .memory
    | .lost _ => .lost
    | .throws => .throws
    | .scope _ | .exports _ | .work => .other

public def main : IO Unit := do
  let wrong ← IO.mkRef #[]
  let check (name : String) (expected : Verdict) (body : List Stmt) (order : List Nat) (ps : List HostPromise := []) := do
    let result ← result ps body order
    let got := verdict result
    -- For review: what a user reads.
    if let .error r := result then IO.println s!"{name}: {r.explain fun id => s!"statement {id+1}"}\n"
    unless got == expected do wrong.modify (·.push s!"{name}: {repr got} instead of {repr expected}")
  let one := const "one" (.num 1)
  let two := const "two" (.str "two")
  let counter := Stmt.decl .let_ "calls" (.num 0)
  let start := const "start" (host)
  -- Stage 1: run both orders to the end and compare memory.
  check "two literals" .equal [one, two] [1, 0]
  check "unchanged order" .equal [one, two] [0, 1]
  check "reversed literals" .equal [one, two, const "three" .null, const "four" (.bool true)] [3, 2, 1, 0]
  check "same final value" .equal [counter, set "calls" (.num 1), set "calls" (.num 2), set "calls" (.num 1)] [0, 2, 1, 3]
  check "last write differs" .memory [counter, set "calls" (.num 1), set "calls" (.num 2)] [0, 2, 1]
  -- Both sides wrote the same binding before an unrelated opaque step.
  -- Report the reordered writes, not a nonexistent move across the stop.
  let stop := const "stop" (host [.prim (.globalRef "Object") []])
  let .error conflict ← result [.ecmascript] [counter, set "calls" (.num 1), set "calls" (.num 2), stop] [0, 2, 1, 3]
    | throw (IO.userError "accepted writes reversed before a common stop")
  unless conflict.swapped == some (1, 2) && conflict.left.map (·.id) == some 3 &&
      (conflict.explain toString).contains "runs 2 before 1" &&
      (conflict.explain toString).contains "host function external" do
    throw (IO.userError (conflict.explain toString))
  -- Do not run past a primitive world call to explain a later read in
  -- the same statement using the host answers from before the call.
  let random := Expr.call (.host IntrinsicName.mathRandom) []
  let nested := const "stop" (host [random, .prim (.globalRef "Object") []])
  let .error stopped ← result [.ecmascript] [counter, set "calls" (.num 1), set "calls" (.num 2), nested] [0, 2, 1, 3]
    | throw (IO.userError "accepted reordered writes before a primitive call")
  unless stopped.left.any (fun s => s.obstacle matches .unknown (.world "host function %Math.random% is called") true) do
    throw (IO.userError (stopped.explain toString))
  check "read before the write" .memory [counter, set "calls" (.num 1), const "seen" (.var "calls")] [0, 2, 1]
  let bound := Stmt.decl .const "n" (.num 2)
  let index := Stmt.decl .var "i" (.num 5)
  let loop := Stmt.loop [.expr (.assign (.var "i") (.num 0))] (.binary .lt (.var "i") (.var "n"))
    (.assignOp (.var "i") .add (.num 1)) (.block []) false
  check "loop over two bindings" .equal [index, bound, loop] [1, 0, 2]
  let moved := const "moved" (.arr [.num 1])
  let countLoop := Stmt.loop [.decl .let_ "i" (.num 0)] (.binary .lt (.var "i") (.num 2))
    (.update (.var "i") true false) (.block [set "calls" (.binary .add (.var "calls") (.num 1))]) false
  let seen := const "seen" (.var "calls")
  check "cross a for-let loop" .equal [counter, countLoop, moved] [0, 2, 1]
  check "read before loop increments" .memory [counter, countLoop, seen] [0, 2, 1]
  let repeatCall := const "repeatCall" (arrow [] [countLoop])
  check "cross a loop in a call" .equal [counter, repeatCall, run (call "repeatCall"), moved] [0, 1, 3, 2]
  check "read before loop in a call" .memory [counter, repeatCall, run (call "repeatCall"), seen] [0, 1, 3, 2]
  -- Stage 2: every statement the interpreter follows, by its effect alone.
  let box := const "box" (record 1)
  let count := const "count" (arrow [] [set "calls" (.binary .add (.var "calls") (.num 1)), .ret (.num 7)])
  let twice := const "twice" (arrow ["x"] [.ret (.binary .add (.var "x") (.var "x"))])
  let cls := Stmt.decl .const "C" (.cls (.fixed "C") false (.mk (.fixed "C") .classCtor false [] [] none)
    [.method false (.str "m") (.mk (.fixed "m") .method false [] [.ret (.num 1)] none)])
  let unpack := Stmt.bind .const (.object [(.str "v", .name "r")]) (.var "box")
  check "cross object destructuring" .equal [box, unpack, moved] [0, 2, 1]
  check "destructure before property write" .memory [box, put "box" (.num 3), unpack] [0, 2, 1]
  let access := const "source" (.obj [.init (.str "v") (.num 3), .getter (.str "x")
    (.mk (.fixed "get x") .method false [] [set "calls" (.num 1), .ret (.get .this (.str "v"))] none)])
  let getX := const "x" (.get (.var "source") (.str "x"))
  check "cross an own getter using this" .equal [counter, access, getX, moved] [0, 1, 3, 2]
  check "read before getter writes" .memory [counter, access, getX, seen] [0, 1, 3, 2]
  check "getter sees changed receiver" .memory [counter, access, put "source" (.num 2), getX] [0, 1, 3, 2]
  let missing := Stmt.decl .let_ "calls" .undef
  let fallback := run (.assignLogical (.var "calls") .nullish (.num 1))
  check "cross nullish assignment" .equal [missing, fallback, moved] [0, 2, 1]
  check "read before nullish assignment" .memory [missing, fallback, seen] [0, 2, 1]
  check "zero skips the unknown fallback" .equal
    [counter, run (.assignLogical (.var "calls") .nullish (host)), moved] [0, 2, 1]
  check "allocations" .equal [box, const "list" (.arr [.num 1, .num 2]), twice, cls] [3, 1, 2, 0]
  let source := Stmt.decl .let_ "source" (.arr [.num 1, .num 2])
  let replace := set "source" (.arr [.num 3, .num 4])
  let spread := const "copy" (.arr [.num 0, .spreadArg (.var "source")])
  check "spread a local array" .equal [source, spread, box] [0, 2, 1]
  check "spread before replacing the source" .memory [source, spread, replace] [0, 2, 1]
  check "spread a sparse array" .equal
    [const "copy" (.arr [.spreadArg (.prim (.sparseArray [0]) [.undef, .num 1])]), one] [1, 0]
  check "spread arguments" .equal [twice, const "four" (call "twice" [.spreadArg (.arr [.num 2])]), one] [0, 2, 1]
  let first := Stmt.bind .const (.array [some (.name "head")] none) (.var "source")
  let tail := Stmt.bind .const (.array [none] (some (.name "tail"))) (.var "source")
  for (name, pattern) in [("short pattern", first), ("elision and rest", tail)] do
    check name .equal [source, pattern, box] [0, 2, 1]
    check s!"{name} before replacing the source" .memory [source, pattern, replace] [0, 2, 1]
  let fallback := BindingPattern.defaultValue (.name "value") (.var "calls")
  let exhausted := Stmt.bind .const (.array [none, some fallback] (some (.name "tail"))) (.arr [])
  check "default and empty rest after exhaustion" .equal [counter, exhausted, box] [0, 2, 1]
  check "default reads before reassignment" .memory [counter, exhausted, set "calls" (.num 1)] [0, 2, 1]
  check "local calls" .equal [twice, const "a" (call "twice" [.num 1]), box, const "b" (call "twice" [.num 2])] [0, 3, 2, 1]
  check "calls that both count" .equal [counter, count, const "a" (call "count"), const "b" (call "count")] [0, 1, 3, 2]
  check "count read between" .memory [counter, count, const "a" (call "count"), const "seen" (.var "calls")] [0, 1, 3, 2]
  check "property read beside a literal" .equal [box, const "seen" (read "box"), one] [2, 0, 1]
  let empty := const "empty" (.obj [])
  check "create own property after a prototype miss" .equal [empty, put "empty" (.num 2), moved] [0, 2, 1]
  check "different first and last writes" .memory [empty, put "empty" (.num 2), put "empty" (.num 3)] [0, 2, 1]
  let inherited := const "source" (.obj [.proto (.obj [.setter (.str "v")
    (.mk (.fixed "set v") .method false ["x"] [set "calls" (.var "x")] none)])])
  check "inherited setter can change a binding" .memory
    [counter, inherited, put "source" (.num 2), seen] [0, 1, 3, 2]
  check "property written first" .memory [box, put "box" (.num 2), const "seen" (read "box")] [0, 2, 1]
  -- CopyDataProperties snapshots the keys, but reads each descriptor and value in turn.
  let copy := const "copy" (.obj [.spread (.var "box")])
  let remove := run (.delete (.var "box") (.str "v"))
  let present := const "seen" (.hasProp (.str "v") (.var "box"))
  check "spread beside an array" .equal [box, copy, moved] [0, 2, 1]
  check "spread before a write" .memory [box, copy, put "box" (.num 2)] [0, 2, 1]
  check "in beside an array" .equal [box, present, moved] [0, 2, 1]
  check "delete beside an array" .equal [box, remove, moved] [0, 2, 1]
  check "presence after delete" .memory [box, present, remove] [0, 2, 1]
  let dropNext := Func.mk (.fixed "first") .method false []
    [run (.delete .this (.str "v")), .ret (.num 1)] none
  let withGetter := const "box" (.obj [.getter (.str "first") dropNext, .init (.str "v") (.num 2)])
  check "spread rechecks a key deleted by a getter" .equal [withGetter, copy, moved] [0, 2, 1]
  check "spread getter changes later presence" .memory [withGetter, copy, present] [0, 2, 1]
  let failRead := Func.mk (.fixed "v") .method false [] [.throw (.num 0)] none
  let throwsOnRead := const "box" (.obj [.getter (.str "v") failRead])
  check "presence and deletion never invoke the getter" .equal [throwsOnRead, present, remove, moved] [0, 3, 1, 2]
  check "spread invokes a throwing getter" .memory [throwsOnRead, copy, moved] [0, 2, 1]
  let child := const "child" (.obj [.proto (.var "box")])
  let inherited := const "seen" (.hasProp (.str "v") (.var "child"))
  check "in follows the prototype" .equal [box, child, inherited, moved] [0, 1, 3, 2]
  check "delete an inherited key at its owner" .memory [box, child, inherited, remove] [0, 1, 3, 2]
  -- An own undefined shadows the prototype. A hole requires the whole
  -- search, even when the key is below length.
  let sparse := Stmt.decl .let_ "items" (.prim (.sparseArray [0]) [.undef])
  let occupied := const "seen" (.hasProp (.str "0") (.var "items"))
  check "array hole beside an allocation" .equal [sparse, occupied, moved] [0, 2, 1]
  check "hole replaced by explicit undefined" .memory [sparse, occupied, set "items" (.arr [.undef])] [0, 2, 1]
  let parent := const "parent" (.obj [.init (.str "0") .undef])
  let nested := const "items" (.obj [.proto (.obj [.proto (.var "parent")])])
  let erase := run (.delete (.var "parent") (.str "0"))
  check "numeric key on a grandparent" .equal [parent, nested, occupied, moved] [0, 1, 3, 2]
  check "in depends on the grandparent" .memory [parent, nested, occupied, erase] [0, 1, 3, 2]
  let isC := const "seen" (.prim .instanceOf [.var "box", .var "C"])
  check "instanceof beside an array" .equal [cls, box, isC, moved] [0, 1, 3, 2]
  let derived := Expr.obj [.proto (.get (.var "C") (.str "prototype"))]
  let changed := Stmt.decl .let_ "box" derived
  check "instanceof with a matching prototype" .equal [cls, changed, isC, moved] [0, 1, 3, 2]
  check "instanceof before a replacement" .memory [cls, changed, isC, set "box" (.obj [])] [0, 1, 3, 2]
  check "unreachable statements" .equal [one, .throw (.str "stop"), two, box] [0, 1, 3, 2]
  check "moves before a throw" .equal [one, two, box, .throw (.str "stop")] [2, 1, 0, 3]
  -- Startup leaves `two` uninitialized in one order only.
  check "ahead of a throw" .memory [one, .throw (.str "stop"), two] [0, 2, 1]
  check "different throws" .throws [.throw (.str "a"), .throw (.str "b")] [1, 0]
  -- Stage 3: synchronize at every statement that neither order can follow.
  check "after the host" .equal [start, one, two] [0, 2, 1]
  check "between host calls" .equal [one, two, start, box, twice, const "again" (host), cls, const "last" (.arr [])]
    [1, 0, 2, 4, 3, 5, 7, 6]
  check "local calls after the host" .equal [counter, count, start, const "a" (call "count"), one] [0, 1, 2, 4, 3]
  check "two host calls" .order [start, const "again" (host)] [1, 0]
  check "ahead of the host" .memory [start, one] [1, 0]
  check "exchanged across the host" .memory [one, start, two] [2, 1, 0]
  -- A refusal names the statement that moved, the one it cannot pass, and where memory differs.
  match ← result [] [start, two, one] [1, 0, 2] with
  | .error r =>
    let stopped (s : Option Stop) := s.any fun s => s.id == 0 && s.obstacle matches .unknown _ false
    unless r.onlyLeft == [] && r.onlyRight == [1] && stopped r.left && stopped r.right && r.name == some "two" do
      wrong.modify (·.push "refusal names other statements")
  | .ok _ => wrong.modify (·.push "refusal expected")
  -- The host sees equal memory, so both orders may differ before it.
  let shared := Stmt.decl .var "shared" (.num 1)
  let look := const "start" (host [arrow [] [.ret (.var "shared")]])
  check "different work before the host" .equal [shared, set "shared" (.num 2), set "shared" (.num 3), set "shared" (.num 2), look]
    [0, 2, 3, 1, 4]
  check "different memory at the host" .memory [shared, set "shared" (.num 2), look] [0, 2, 1]
  -- A declaration already holds undefined, so this write changes nothing.
  let reset := Stmt.decl .var "later" .undef
  check "write without effect" .equal [start, reset] [1, 0]
  check "write without effect after its use" .memory [reset, start, set "later" (.num 1)] [2, 1, 0]
  check "write the host may see" .memory [const "start" (host [arrow [] [set "later" (.num 1)]]), reset] [1, 0]
  -- The moved statement changes nothing. It takes more steps than reaching the host, which no program can observe.
  let idle := run ((List.range 20).foldl (fun e _ => .binary .add (.num 1) e) (.num 1))
  check "longer before the host" .equal [start, idle] [1, 0]
  check "longer beside a literal" .equal [start, idle, one] [0, 2, 1]
  -- What the host can reach is no longer known, but its value can be passed on.
  let leak := const "start" (host [.var "box", arrow [] [set "shared" (.num 3)]])
  let after (rows : List Stmt) := [box, shared, leak] ++ rows
  check "copy of an unknown value" .equal (after [const "copy" (.var "shared"), one]) [0, 1, 2, 4, 3]
  check "copies in both orders" .equal (after [const "copy" (.var "shared"), const "kept" (.obj [.init (.str "v") (.var "shared")]),
    const "again" (.var "copy")]) [0, 1, 2, 4, 3, 5]
  check "unknown value overwritten" .memory (after [const "copy" (.var "shared"), set "shared" (.num 5)]) [0, 1, 2, 4, 3]
  check "object the host kept" .memory (after [const "seen" (read "box"), one]) [0, 1, 2, 4, 3]
  check "moved copy across a second call" .memory (after [const "copy" (.var "shared"), const "again" (host)]) [0, 1, 2, 4, 3]
  -- A second unknown statement cannot reach local state either.
  check "local calls after two host calls" .equal
    [counter, count, start, const "again" (host), const "a" (call "count"), one] [0, 1, 2, 3, 5, 4]
  -- The host keeps `box`, so it can reach whatever is stored there later.
  let store := run (.assign (.member (.var "box") (.str "v")) (.var "inner"))
  let inner := const "inner" (record 1)
  let seen := const "seen" (read "inner")
  check "object stored in an escaped object" .memory
    (after [inner, store, const "again" (host), seen, one]) [0, 1, 2, 3, 4, 5, 7, 6]
  check "local object beside an escaped one" .equal
    (after [inner, const "again" (host), seen, one]) [0, 1, 2, 3, 4, 6, 5]
  -- Exact host answers hold until the first unknown statement.
  let min := const "min" (.get (.prim (.globalRef "Math") []) (.str "min"))
  check "promised read" .withPromise [min, one] [1, 0] [.ecmascript]
  check "read without a promise" .memory [min, one] [1, 0]
  let .error afterHost ← result [.ecmascript] [start, min, one] [0, 2, 1]
    | throw (IO.userError "accepted a promised read after the host")
  unless (afterHost.why matches .memory _) && afterHost.left.any (fun s =>
      s.obstacle matches .unknown (.unansweredHostRef (.binding "Math")) false) do
    throw (IO.userError (afterHost.explain toString))
  -- Shapes from real refusals, with invented names. Most need a later stage.
  -- The stored prototype chain establishes the absence of On without a host promise.
  let make (x : String) (args : List Expr := []) := Expr.new (.prim (.globalRef x) []) args
  let enum := const "Mode" (.call (arrow ["e"] [run (.assign (.member (.var "e") (.str "On")) (.str "on")), .ret (.var "e")]) [.obj []])
  check "enum initializer" .equal [one, enum] [1, 0]
  check "map cache" .withPromise [one, const "cache" (make "Map")] [1, 0] [.ecmascript]
  check "error constructor" .memory [one, const "reason" (make "Error" [.str "aborted"])] [1, 0] [.ecmascript]
  check "vendor call" .memory [const "make" (.host (.embedder "vendor")), const "id" (call "make" [.num 8]), one] [0, 2, 1]
  unless (← wrong.get).isEmpty do throw (IO.userError ("\n".intercalate (← wrong.get).toList))
