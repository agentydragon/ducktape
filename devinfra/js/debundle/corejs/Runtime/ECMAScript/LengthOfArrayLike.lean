module

public import CoreJS.Runtime.Dispatch

@[expose] public section

/-! [LengthOfArrayLike](https://tc39.es/ecma262/#sec-lengthofarraylike).
The caller embeds pending reads and calls in its own conversation, so reentrant
JavaScript, abrupt replies and fuel are handled by the same evaluator. -/

namespace CoreJS.LengthOfArrayLike

inductive Method where
  | exotic | valueOf | toString

structure Conversion where
  receiver : WVal
  method : Method

inductive Pending where
  | length
  | method (c : Conversion)
  | methodType (c : Conversion) (fn : WVal)
  | converted (c : Conversion)

abbrev Next (α : Type) := Request × Option α

variable {α : Type}

def start (receiver : WVal) (wrap : Pending → α) : Next α :=
  (.get receiver (.prim (.str "length")), some (wrap .length))

/-- ToLength after ToPrimitive. Only a primitive reply may start iteration. -/
def converted (done : Nat → Next α) : WVal → Next α
  | .prim (.bigint _) => (.throw (.error .type "cannot convert a BigInt to a number"), none)
  | .prim p =>
    match toLength p with
    | .ok length => done length
    | .error (.error kind message) => (.throw (.error kind message), none)
    | .error (.resource bound) => (.resource bound, none)
    | .error (.unknown reason) => (.unknown reason, none)
  | .wellKnownSymbol _ => (.throw (.error .type "cannot convert a symbol to a number"), none)
  | _ => (.unknown "unsupported array-like length conversion", none)

/-- OrdinaryToPrimitive with the number hint. Delay every lookup until the
previous getter and any call have finished. A present exotic hook never
falls through to the ordinary methods. -/
def fallback (wrap : Pending → α) (c : Conversion) : Next α :=
  match c.method with
  | .valueOf =>
    (.get c.receiver (.prim (.str "toString")), some (wrap (.method {c with method := .toString})))
  | .exotic | .toString => (.throw (.error .type "cannot convert object to primitive value"), none)

def gotMethod (wrap : Pending → α) (c : Conversion) (method : WVal) : Next α :=
  match c.method, method with
  | .exotic, .prim .undef | .exotic, .prim .null =>
    (.get c.receiver (.prim (.str "valueOf")), some (wrap (.method {c with method := .valueOf})))
  | _, .handle _ => (.prim .valueTypeof [method], some (wrap (.methodType c method)))
  | _, .host name =>
    -- The intrinsic Object.prototype.valueOf returns the receiver unchanged.
    if name == (.intrinsic ⟨"%Object.prototype.valueOf%"⟩) then fallback wrap c
    else (.unknown "unsupported host array-like length method", none)
  | _, _ => fallback wrap c

def resume (wrap : Pending → α) (done : Nat → Next α) (pending : Pending) (value : WVal) : Next α :=
  match pending, value with
  | .length, receiver@(.handle _) =>
    (.get receiver (.wellKnownSymbol .toPrimitive), some (wrap (.method ⟨receiver, .exotic⟩)))
  | .length, v => converted done v
  | .method c, method => gotMethod wrap c method
  | .methodType c fn, .prim (.str "function") =>
    let hint : List WVal := match c.method with
      | .exotic => [.prim (.str "number")]
      | _ => []
    (.call fn c.receiver hint, some (wrap (.converted c)))
  | .methodType c _, .prim (.str "object") => fallback wrap c
  | .converted c, .handle _ | .converted c, .error .. => fallback wrap c
  | .converted _, v => converted done v
  | _, _ => (.unknown "unexpected length conversion observation", none)

end CoreJS.LengthOfArrayLike

end
