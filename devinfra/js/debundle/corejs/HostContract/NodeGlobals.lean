module

public import CoreJS.Runtime.ECMAScript.NativeCalls
public import CoreJS.Runtime.ECMAScript.Premises
public import CoreJS.Runtime.ECMAScript.SpecRealm.Name
public import CoreJS.Runtime.ECMAScript.SpecRealm.Table
public import CoreJS.Runtime.Web.Window.Standard

@[expose] public section

/-!
The globals of a Node module, for worlds that compare the model with Node. Programs reach them through the reads
and calls that `HostProfile.openWorldReferences` lowers, as in the `debundle` CLI.
-/

namespace CoreJS.NodeGlobals

/-- The globals the world binds, each to the host value `SpecRealm.hostName name` unless `HostPremises.ecmascript` names it. -/
def binds (name : String) : Bool :=
  StandardWindow.functions.contains name || StandardWindow.objects.contains name ||
    SpecRealm.globalProperties.any fun
      | .data (.str key) .. | .accessor (.str key) .. => key == name
      | _ => false

def consoleLog : HostIdentity := .embedder "console.log"

/-- The evaluator operation that carries out a call of a host value: `console.log`, or a built-in that
`NativeCalls` dispatches for the reference worlds of the CLI. -/
def native? : Told → Option Request
  | .host fn this args false =>
    if fn == consoleLog then some (.prim .log args) else NativeCalls.request? fn this args
  | _ => none

/-- Does the request end the code that makes it? -/
def ends : Request → Bool
  | .done _ | .throw _ | .unknown _ | .resource _ => true
  | _ => false

/-- The conversations under way, innermost first: `true` for a call that `native?` answers, `false` for one of the
extended world. -/
abbrev Talks := List Bool

/-- Told of a call, `w` answers first, and `native?` answers what `w` does not define. A reply goes to whoever made
the last request. -/
def talk (w : World) (told : Told) : w.σ × Talks → Request × w.σ × Talks
  | (s, talks) =>
    let asked := match told with | .run .. | .host .. => true | _ => false
    let ask (rest : Talks) :=
      let (request, next) := w.talk told s
      match request, native? told with
      | .unknown _, some request => (request, s, true :: rest)
      | request, _ => (request, next, if ends request then rest else false :: rest)
    if asked then ask talks
    else
      match talks, told with
      | true :: rest, .value v => (.done v, s, rest)
      | true :: rest, .threw v => (.throw v, s, rest)
      | true :: rest, _ => (.unknown "model: a native operation has an unexpected reply", s, rest)
      | _, _ => ask talks.tail

/-- Add Node's globals to `w`, whose own answers come first. Any other global is undeclared: `typeof` gives
`"undefined"`. A direct read of one has no answer, because a world cannot throw from a read. -/
def extend (w : World) : World :=
  HostPremises.ecmascript.startupWorld
    { w with
      σ := w.σ × Talks
      init := (w.init, [])
      step := fun fn this args (s, talks) =>
        let (result, s) := w.step fn this args s
        (result, s, talks)
      globalTypeof := fun name (s, talks) =>
        match w.globalTypeof name s with
        | some (result, s) => some (result, s, talks)
        | none => if binds name then none else some (.ret (.str "undefined"), s, talks)
      hostRef := fun ref (s, talks) =>
        match w.hostRef ref s with
        | some (value, s) => some (value, s, talks)
        | none =>
          match ref with
          | .binding name => if binds name then some (.identity (SpecRealm.hostName name), s, talks) else none
          | .property (.embedder "console") "log" => some (.identity consoleLog, s, talks)
          | _ => none
      bindingValue := fun name (s, talks) => (w.bindingValue name s).map fun (value, s) => (value, s, talks)
      integerElement := fun view index (s, _) => w.integerElement view index s
      hostSet := fun owner key value (s, talks) =>
        (w.hostSet owner key value s).map fun (result, s) => (result, s, talks)
      hostIn := fun name key (s, talks) => (w.hostIn name key s).map fun (present, s) => (present, s, talks)
      hostGetValue := fun owner key (s, talks) =>
        (w.hostGetValue owner key s).map fun (value, s) => (value, s, talks)
      talk := talk w }

end CoreJS.NodeGlobals

end
