module

public import Std

@[expose] public section

/-!
# Scope-aware identifier correspondence

Each frame holds a bijection from selector names to subject names. A declaration
can shadow an outer mapping; a reference searches inwards to outwards, rejecting
reuse of a subject name that is already paired with another selector name.
-/

namespace Selector.Alpha

inductive Mode where
  | exact
  | alpha
  deriving Repr, BEq, Inhabited

inductive FrameKind where
  | function_
  | catch_
  | lexical
  deriving Repr, BEq, Inhabited

structure Frame where
  kind : FrameKind
  pairs : List (String × String) := []
  deriving Repr, BEq, Inhabited

structure State where
  /-- Innermost frame first; the final frame is always a function frame. -/
  frames : List Frame := [{ kind := .function_ }]
  free : List String := []
  /-- `none` records a free name which bound different names in different scopes. -/
  seen : List (String × Option String) := []
  inVar : Bool := false
  deriving Repr, BEq, Inhabited

def push (state : State) (kind : FrameKind) : State :=
  { state with frames := { kind } :: state.frames }

def pop (state : State) : State :=
  match state.frames with
  | _ :: rest => if rest.isEmpty then state else { state with frames := rest }
  | [] => state

def recordFree (state : State) (name value : String) : State :=
  if !state.free.contains name then state
  else
    match state.seen.lookup name with
    | none => { state with seen := (name, some value) :: state.seen }
    | some previous =>
      { state with seen := state.seen.map fun (key, old) =>
        if key == name then (key, if previous == some value then old else none) else (key, old) }

def freeBindings (state : State) : List (String × String) :=
  state.seen.filterMap fun (name, value) => value.map (name, ·)

def hasSubject (frame : Frame) (value : String) : Bool :=
  frame.pairs.any fun pair => pair.2 == value

/-- Locate a frame in innermost-first order. -/
def frameIndex (frames : List Frame) (pred : FrameKind → Bool) : Option Nat :=
  frames.findIdx? fun frame => pred frame.kind

def bindAt (state : State) (index : Nat) (name value : String) : State :=
  { state with frames := state.frames.modify index fun frame => { frame with pairs := (name, value) :: frame.pairs } }

def bindNew (state : State) (index : Nat) (name value : String) (mode : Mode) : Option State :=
  match mode with
  | .exact => if name == value then some state else none
  | .alpha => some (bindAt state index name value)

/-- Match a reference. An existing mapping in either mode takes precedence over
exact spelling; new reference bindings go into the innermost non-lexical frame. -/
def reference (state : State) (name value : String) (mode : Mode) : Option State := Id.run do
  for frame in state.frames do
    if let some mapped := frame.pairs.lookup name then
      return if mapped == value then some state else none
    if hasSubject frame value then return none
  let some index := frameIndex state.frames (· != .lexical) | return none
  let some next := bindNew state index name value mode | return none
  return some (recordFree next name value)

/-- Match a declaration in the current frame, or the nearest function frame for
`var`. Outer bindings do not prevent shadowing. -/
def binding (state : State) (name value : String) (mode : Mode) : Option State := do
  let index ← if state.inVar then frameIndex state.frames (· == .function_) else some 0
  let frame ← state.frames[index]?
  if let some mapped := frame.pairs.lookup name then
    if mapped == value then some state else none
  else if hasSubject frame value then none
  else bindNew state index name value mode

/-- A caller may couple a selector binding with a known subject binding even
when the rest of the match uses exact mode. -/
def prebind (state : State) (name value : String) : Option State := do
  let rootIndex ← frameIndex state.frames (· == .function_)
  let root ← state.frames[rootIndex]?
  if let some mapped := root.pairs.lookup name then
    if mapped == value then some state else none
  else if hasSubject root value then none
  else some (recordFree (bindAt state rootIndex name value) name value)

end Selector.Alpha

end
