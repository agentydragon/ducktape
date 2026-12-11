import EsmSplit.CoreJS.LinkWorld
import CoreJSResearch.LinkedPrimitiveAwaitProof
import CoreJSResearch.TurnUnits
import Lean.Elab.Tactic.Cbv

/-! An example of a two-job turn with a write before rejection and a later job
reading the updated cell. -/

namespace CoreJS.TwoJobAwait

private def tailBody (label : String) (ending : Stmt) : List Stmt :=
  [.expr (.assignOp (.var "trace") .add (.binary .add (.str label) (.var "current"))), ending]

private def awaitDecl (name : Name) (ordinal : Nat) (tail : List Stmt) : DeferredAwait :=
  ⟨.opaque (.fixed name) .asyncFn false 0 ordinal 1 ["trace", "current"]
      (some "async invocation requires Promise semantics"),
    ⟨.mk (.fixed name) .asyncFn false [] (.expr (.num 0) :: tail), [], .num 0, tail⟩⟩

private def fixture : TurnProgram :=
  let left := awaitDecl "left" 2 (tailBody "A" (.throw (.str "left")))
  let right := awaitDecl "right" 3 (tailBody "B" (.ret (.var "current")))
  ⟨⟨"entry.mjs",
      [⟨"entry.mjs", [],
          [(0, .decl .let_ "trace" (.str "")), (1, .decl .let_ "current" (.num 0)),
            (2, .funDecl left.deferred), (3, .funDecl right.deferred),
            (4,
              .funDecl
                (.mk (.fixed "setValue") .normal false ["next"]
                  [.expr (.assign (.var "current") (.var "next"))])),
            (5, .decl .const "first" (.call (.var "left") [])),
            (6, .decl .const "second" (.call (.var "right") [])),
            (7, .expr (.call (.var "setValue") [.num 7])),
            (8, .decl .const "inTurn" (.var "trace"))],
          [("first", "first"), ("second", "second"), ("trace", "trace"), ("inTurn", "inTurn")]⟩]⟩,
    [(2, left), (3, right)]⟩

open LinkedBehavior PrimitiveAwait

private def base : Env :=
  ⟨[("trace", ⟨1, 0⟩), ("current", ⟨2, 0⟩), ("left", ⟨3, 0⟩), ("right", ⟨4, 0⟩),
      ("setValue", ⟨5, 0⟩), ("first", ⟨6, 0⟩), ("second", ⟨7, 0⟩), ("inTurn", ⟨9, 0⟩)],
    .undef, none⟩

private def leftDecl :=
  awaitDecl "left" 2 (tailBody "A" (.throw (.str "left")))

private def rightDecl :=
  awaitDecl "right" 3 (tailBody "B" (.ret (.var "current")))

private def setValue : Func :=
  .mk (.fixed "setValue") .normal false ["next"] [.expr (.assign (.var "current") (.var "next"))]

private def leftClose : Env :=
  ⟨[("trace", ⟨1, 0⟩), ("current", ⟨2, 0⟩)], .undef, none⟩

private def scope : List (Module × Env) :=
  (fixture).program.modules.map (·, base)

private def units :=
  unitsOf scope

private def bound (v : Option Val) (writable : Bool := true) : Array Binding :=
  #[⟨v, writable⟩]

private def fnObj (f : Func) (env : Env) (extra : List (PropertyKey × Property) := []) : Obj :=
  { proto := some f.intrinsicProto, code := some (.closure f env []),
    props :=
      [(PropertyKey.str "length", Property.data (.num (Float.ofNat f.length)) false false true),
          (PropertyKey.str "name", f.display.property)] ++
        extra }

private def ready (w : World) (display : Display) : State w :=
  {
    heap :=
      #[builtins, #[], #[], #[fnObj leftDecl.deferred leftClose],
        #[fnObj rightDecl.deferred leftClose],
        #[fnObj setValue ⟨[("current", ⟨2, 0⟩)], .undef, none⟩
            [("prototype", .data (.obj ⟨5, 1⟩) true false false)],
          { proto := some objectProto,
            props := [("constructor", .data (.obj ⟨5, 0⟩) true false true)] }],
        #[], #[], #[], #[]],
    cells :=
      #[#[], bound none, bound none, bound (some (.obj ⟨3, 0⟩)), bound (some (.obj ⟨4, 0⟩)),
        bound (some (.obj ⟨5, 0⟩)), bound none false, bound none false, #[], bound none false],
    region := 0, out := #[], world := ⟨w.init, #[]⟩, display }

attribute [local cbv_opaque] builtins Num.toString String.append

private theorem linkedProbe :
    link (fixture).program (initialState World.probe (fixture).program.regions []) =
      .ok scope (ready World.probe []) := by
  first
  | rfl
  | cbv

private theorem linkedEvery (w : World) (display : Display) :
    link (fixture).program (initialState w (fixture).program.regions display) = .ok scope (ready w display) := by
  exact link_from_probe ⟨scope, ready World.probe [], linkedProbe⟩ w display

open TurnUnits

private def cuts : List (Name × Cut) :=
  [("left", ⟨⟨3, 0⟩, leftClose, leftDecl⟩), ("right", ⟨⟨4, 0⟩, leftClose, rightDecl⟩)]

private theorem boundCuts (w : World) (display : Display) :
    (bindCuts units (fixture).cuts : M w _) (ready w display) = .ok cuts (ready w display) := by
  first
  | rfl
  | cbv

private def cell (s : State w) (region : Nat) (v : Val) (writable : Bool := true) : State w :=
  { s with cells := s.cells.set! region (bound (some v) writable) }

private def obj (s : State w) (region : Nat) (o : Obj) : State w :=
  { s with heap := s.heap.set! region #[o] }

private def initialized (w : World) (display : Display) : State w :=
  cell (cell (ready w display) 1 (.str "")) 2 (.num 0)

private def leftJob : Job :=
  (Job.mk ⟨6, 0⟩ 6 leftClose leftDecl.parts.after).capture

private def rightJob : Job :=
  (Job.mk ⟨7, 0⟩ 7 leftClose rightDecl.parts.after).capture

private def afterLeft (w : World) (display : Display) : State w :=
  cell (obj (initialized w display) 6 (AsyncPrefix.pendingObject promiseProto)) 6 (.obj ⟨6, 0⟩) false

private def afterRight (w : World) (display : Display) : State w :=
  cell (obj (afterLeft w display) 7 (AsyncPrefix.pendingObject promiseProto)) 7 (.obj ⟨7, 0⟩) false

private def afterSet (w : World) (display : Display) : State w :=
  cell (cell (afterRight w display) 8 (.num 7)) 2 (.num 7)

private def immediateState (w : World) (display : Display) : State w :=
  cell (afterSet w display) 9 (.str "") false

private def immediateTurn (w : World) (display : Display) : Turn w :=
  ⟨immediateState w display, [leftJob, rightJob]⟩

private theorem locals (w : World) (display : Display) :
    runUnitsWithCuts cuts 7 (units.take 5) ⟨ready w display, []⟩ = .ok () ⟨initialized w display, []⟩ := by
  first
  | rfl
  | cbv

private theorem enqueueLeft (w : World) (display : Display) :
    runUnitWithCuts cuts 7 (units[5]'(by decide)) ⟨initialized w display, []⟩ =
      .ok () ⟨afterLeft w display, [leftJob]⟩ := by
  first
  | rfl
  | cbv

private theorem enqueueRight (w : World) (display : Display) :
    runUnitWithCuts cuts 7 (units[6]'(by decide)) ⟨afterLeft w display, [leftJob]⟩ =
      .ok () ⟨afterRight w display, [leftJob, rightJob]⟩ := by
  first
  | rfl
  | cbv

private theorem setCurrent (w : World) (display : Display) :
    runUnitWithCuts cuts 7 (units[7]'(by decide)) ⟨afterRight w display, [leftJob, rightJob]⟩ =
      .ok () ⟨afterSet w display, [leftJob, rightJob]⟩ := by
  first
  | rfl
  | cbv

private theorem sampleInTurn (w : World) (display : Display) :
    runUnitWithCuts cuts 7 (units[8]'(by decide)) ⟨afterSet w display, [leftJob, rightJob]⟩ =
      .ok () (immediateTurn w display) := by
  first
  | rfl
  | cbv

private theorem runAppend {w : World} (front suffix : List LinkedUnit) (start middle : Turn w)
    (h : runUnitsWithCuts cuts 7 front start = .ok () middle) :
    runUnitsWithCuts cuts 7 (front ++ suffix) start = runUnitsWithCuts cuts 7 suffix middle := by
  induction front generalizing start with
  | nil =>
    cases h
    rfl
  | cons u us ih =>
    simp only [List.cons_append, runUnitsWithCuts] at h ⊢
    cases step : runUnitWithCuts cuts 7 u start with
    | ok val next =>
      simp only [step] at h ⊢
      exact ih next h
    | throw
    | unknown
    | fuel => simp only [step, reduceCtorEq] at h
    | violated _ => simp only [step, reduceCtorEq] at h

private theorem runCons {w : World} {u : LinkedUnit} (us : List LinkedUnit) {start middle : Turn w}
    (h : runUnitWithCuts cuts 7 u start = .ok () middle) :
    runUnitsWithCuts cuts 7 (u :: us) start = runUnitsWithCuts cuts 7 us middle := by
  simp only [runUnitsWithCuts, h]

private theorem completeSchedule (w : World) (display : Display) :
    runUnitsWithCuts cuts 7 units ⟨ready w display, []⟩ = .ok () (immediateTurn w display) := by
  let u5 := units[5]'(by decide)
  let u6 := units[6]'(by decide)
  let u7 := units[7]'(by decide)
  let u8 := units[8]'(by decide)
  calc
    _ = runUnitsWithCuts cuts 7 (units.take 5 ++ [u5, u6, u7, u8]) ⟨ready w display, []⟩ := rfl
    _ = runUnitsWithCuts cuts 7 [u5, u6, u7, u8] ⟨initialized w display, []⟩ := runAppend _ _ _ _ (locals w display)
    _ = runUnitsWithCuts cuts 7 [u6, u7, u8] ⟨afterLeft w display, [leftJob]⟩ := runCons _ (enqueueLeft w display)
    _ = runUnitsWithCuts cuts 7 [u7, u8] ⟨afterRight w display, [leftJob, rightJob]⟩ :=
      runCons _ (enqueueRight w display)
    _ = runUnitsWithCuts cuts 7 [u8] ⟨afterSet w display, [leftJob, rightJob]⟩ := runCons _ (setCurrent w display)
    _ = runUnitsWithCuts cuts 7 [] (immediateTurn w display) := runCons _ (sampleInTurn w display)
    _ = _ := rfl

private theorem complete (w : World) (display : Display) : runProgramTurn w display 7 (fixture) = .ok () (immediateTurn w display) := by
  have scheduled :
    runLinked 7 (fixture).cuts (unitsOf scope) ⟨ready w display, []⟩ =
      runUnitsWithCuts cuts 7 units ⟨ready w display, []⟩ :=
    runLinked_boundCuts 7 (2, leftDecl) [(3, rightDecl)] units ⟨ready w display, []⟩ cuts (ready w display)
      (boundCuts w display)
  exact
    (show runProgramTurn w display 7 (fixture) = runLinked 7 (fixture).cuts (unitsOf scope) ⟨ready w display, []⟩ by
          simp only [runProgramTurn, withLinkedTurn, TurnResult.andThen, linkedEvery]).trans
      (scheduled.trans (completeSchedule w display))

private def firstWrite : String :=
  "" ++ ("A" ++ Num.toString 7)

private def lastWrite : String :=
  firstWrite ++ ("B" ++ Num.toString 7)

private def rejection : Obj :=
  { AsyncPrefix.pendingObject promiseProto with promise := some (.rejected (.str "left")) }

private def fulfillment : Obj :=
  { AsyncPrefix.pendingObject promiseProto with promise := some (.fulfilled (.num 7)) }

private def afterReject (w : World) (display : Display) : State w :=
  obj (cell (immediateState w display) 1 (.str firstWrite)) 6 rejection

private def afterFulfill (w : World) (display : Display) : State w :=
  obj (cell (afterReject w display) 1 (.str lastWrite)) 7 fulfillment

private theorem resumeLeft (w : World) (display : Display) :
    runJob leftJob 7 (immediateState w display) [rightJob] = .ok () ⟨afterReject w display, [rightJob]⟩ := by cbv

private theorem resumeRight (w : World) (display : Display) :
    runJob rightJob 7 (afterReject w display) [] = .ok () ⟨afterFulfill w display, []⟩ := by cbv

private theorem drained (w : World) (display : Display) :
    drain 7 2 (immediateTurn w display) = .ok .empty ⟨afterFulfill w display, []⟩ := by
  simp only [immediateTurn, drain, resumeLeft, resumeRight]

theorem exactFixtureSupported : LinkedPrimitiveAwait.Supported (fixture) := by
  intro w display
  refine ⟨7, 7, 2, immediateTurn w display, ⟨afterFulfill w display, []⟩, ?_, drained w display⟩
  have entry : (entryEnv (fixture).program.entry scope).isSome = true := rfl
  exact
    congrArg TurnResult.completedTurn
      ((LinkedPrimitiveAwait.runImmediate_eq_programTurn (linkedEvery w display) entry 7).trans
        (complete w display))

end CoreJS.TwoJobAwait
