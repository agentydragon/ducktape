module

public import CoreJS.State.World

@[expose] public section

/-! Synchronous MutationObserver setup. The embedding identifies its DOM nodes.
The observer retains its callback and character-data registrations. Callback
delivery is outside this model. -/

namespace CoreJS.MutationObserver

@[match_pattern] abbrev identity : String := "MutationObserver"
@[match_pattern] abbrev observe : String := "MutationObserver.prototype.observe"

structure State where
  callbacks : Array WVal := #[]
  observations : List (String × String) := []

inductive Pending where
  | callback (value : WVal)
  | option (observer target : String) (options : WVal) (key : String) (rest : List String)

abbrev Next := Request × Option Pending × State

def observerName (index : Nat) : String := s!"dom.mutationObserver.{index}"

def isObserverIdentity (name : String) : Bool :=
  name.startsWith "dom.mutationObserver."

def State.ownsObserver (s : State) (name : String) : Bool :=
  (List.range s.callbacks.size).any (fun n => observerName n == name)

def State.ref (s : State) (owner key : String) : Option HostValue := do
  guard (key == "observe" && s.ownsObserver owner)
  return .identity (.embedder observe)

def start (isNode : String → Bool) (message : Told) (s : State) : Option Next :=
  match message with
  | .host (.embedder identity) (.host (.embedder identity)) args true =>
    let callback := args.headD (.prim .undef)
    some (.prim .valueTypeof [callback], some (.callback callback), s)
  | .host (.embedder observe) (.host (.embedder observer))
      (.host (.embedder target) :: options@(.handle _) :: _) false =>
    if s.ownsObserver observer && isNode target then
      let keys := ["attributeOldValue", "attributes", "characterData", "characterDataOldValue", "childList", "subtree"]
      some (.get options (.prim (.str "attributeFilter")),
        some (.option observer target options "attributeFilter" keys), s)
    else some (.unknown "MutationObserver.observe requires a modeled observer and DOM node", none, s)
  | .host (.embedder observe) _ _ _ =>
    some (.unknown "unsupported MutationObserver.observe arguments", none, s)
  | _ => none

def resume (pending : Pending) (value : WVal) (s : State) : Next :=
  match pending with
  | .callback callback =>
    match value with
    | .prim (.str "function") =>
      (.done (.host (.embedder (observerName s.callbacks.size))), none, {s with callbacks := s.callbacks.push callback})
    | _ => (.throw (.error .type "MutationObserver callback is not a function"), none, s)
  | .option observer target options key keys =>
    let supported := match key, value with
      | "characterData", .prim (.bool true) => true
      | _, .prim .undef => key != "characterData"
      | _, _ => false
    if !supported then (.unknown "MutationObserver requires characterData-only options", none, s)
    else match keys with
    | next :: rest =>
      (.get options (.prim (.str next)), some (.option observer target options next rest), s)
    | [] =>
      let observation := (observer, target)
      let observations := if s.observations.contains observation then s.observations
        else observation :: s.observations
      (.done (.prim .undef), none, {s with observations})

end CoreJS.MutationObserver

end
