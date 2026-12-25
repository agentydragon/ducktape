module

public import EsmSplit.CoreJS.CallDispatch
public import EsmSplit.CoreJS.Runtime.ClassOps
public import EsmSplit.CoreJS.Runtime.FunctionOps

@[expose] public section

namespace CoreJS

variable {W : World}

/-- [Construct](https://tc39.es/ecma262/#sec-construct) for the modeled
base, derived and host constructors. The caller supplies all recursive
operations at the smaller bound. A derived constructor passes the original
newTarget through [SuperCall](https://tc39.es/ecma262/#sec-super-keyword-runtime-semantics-evaluation)
even when it supplies different arguments to the parent. -/
def dispatchConstruct (call : Call W) (construct : Val → Val → List Val → M W Val)
    (conversation : Nat → List (Option Addr) → Told → M W Val)
    (statements : Env → List Stmt → M W Flow) (arguments : Env → List Expr → M W (List Val))
    (runFields : Env → Addr → List (PropertyKey × Expr) → M W Unit)
    (newTarget callee : Val) (args : List Val) : M W Val :=
  match callee with
  | .obj a => do
    match (← getNonProxyObj a).code with
    | some .derived =>
      constructParent (construct newTarget) (← getNonProxyObj a).proto args
    | some (.derivedFields closed fields) =>
      do
        let receiver ← constructParent (construct newTarget) (← getNonProxyObj a).proto args
        initDerivedFields runFields closed receiver fields
        pure receiver
    | some (.derivedBody before superArgs body closed fields) =>
      do
        let captured := capturesDerivedReceiver before superArgs
        let env ←
          enterFunction (derivedScope before superArgs body captured) closed .undef args newTarget
        match ← statements env before with
        | .normal =>
          do
            let parent := (← getNonProxyObj a).proto
            let argv ← evalSuperArguments (arguments env) env args superArgs
            -- ECMA-262 selects the superclass before evaluating arguments. V8 can select it after.
            if (← getNonProxyObj a).proto != parent then
              unknown "superclass changed while evaluating super arguments"
            else
              do
                let receiver ← constructParent (construct newTarget) parent argv
                initCapturedReceiver env receiver captured
                initDerivedFields runFields closed receiver fields
                match ← statements { env with this := receiver } body.body with
                | .ret (.obj r) =>
                  pure (.obj r)
                | .ret (.error k msg) =>
                  pure (.error k msg)
                | .ret (.host name) =>
                  unknown s!"host value {name} is inspected"
                | .ret .undef | .normal =>
                  pure receiver
                | .ret _ =>
                  throwErr .type "derived constructor returned a non-object"
                | _ =>
                  unknown "invalid derived constructor control flow"
        | _ =>
          unknown "invalid derived constructor control flow before super"
    | some (.closure f closed fields) =>
      if f.kind != .normal && f.kind != .classCtor then
        throwErr .type "not a constructor"
      else
        do
          let proto ← getProp call newTarget (.str "prototype")
          let this ← constructorReceiver proto
          runFields { closed with this := .obj this } this fields
          let result ←
            match f.opaqueBody with
            | some (_, _, _, .refused reason) =>
              unknown s!"deferred function {f.name}: {reason}"
            | some (_, _, _, .suspended) =>
              unknown "model: a generator is not a constructor"
            | some (code, part, free, .world) =>
              conversation code (free.map (closed.vars.lookup ·))
                  (.run code part (← toW callee) (← toW (.obj this)) (← args.mapM toW) true)
            | none =>
              let env ← enterFunction f closed (.obj this) args newTarget
              match ← statements env f.body with
              | .ret value =>
                pure value
              | _ =>
                pure .undef
          baseConstructorResult (.obj this) result
    | some (.opaque _ _ _ false) =>
      throwErr .type "not a constructor"
    | some (.opaque code part cells true) =>
      do
        let proto ← getProp call newTarget (.str "prototype")
        let this ← constructorReceiver proto
        let result ←
          conversation code cells
            (.run code part (← toW callee) (← toW (.obj this)) (← args.mapM toW) true)
        baseConstructorResult (.obj this) result
    | some (.host name) =>
      if name == IntrinsicName.object && newTarget == .obj a then constructDirectObject a args
      else if name == CollectionKind.map.identity || name == CollectionKind.set.identity then
        constructCollectionParent call name newTarget args
      else hostNew conversation name newTarget args
    | some (.awaitResume ..) | some (.awaitContinuation ..) | none =>
      throwErr .type "not a constructor"
  | .host name => constructHost (hostNew conversation name newTarget args) name newTarget args
  | _ => throwErr .type "not a constructor"

end CoreJS

end
