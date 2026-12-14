module

public import Operations.GraphRetainedReply
public import EsmSplit.CoreJS.OpenCall

public section

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.HoistedFunctionLink CoreJS.LinkedBehavior

structure ReachedRegistration (p : Program) (w : World) (display : Display) where
  site : TerminalCall
  suffix : List LinkedUnit
  atCall : State w
  hit : Reaches p display callFn 98 site.id (site.withRest callFn 96 suffix) atCall
  callee : site.callee = .host "register"
  address : Addr
  argument : site.argument = .obj address
  route : hostFallback atCall "register" address
  object : Obj
  allocated : atCall.objAt address = some object

private def findRegistration {p : Program} {w : World} {display : Display}
    (linked : CheckedLink p w display) (root : linked.ready.region = 0) :
    (pre : List LinkedUnit) → (state : State w) →
      (prefixRun : DirectCallSchedule.run callFn 100 pre linked.ready = .ok () state) →
      (units : List LinkedUnit) →
      (cut : executableUnits linked = pre ++ units) → IO (ReachedRegistration p w display)
  | _, _, _, [], _ => throw (IO.userError "no reachable register(callback) initializer")
  | pre, state, prefixRun, unit :: rest, cut => do
    match checked : directInitializer? state unit with
    | some site =>
      if callee : site.callee = .host "register" then
        match argument : site.argument with
        | .obj address =>
          let atCall := { state with region := site.id + 1 }
          if route : hostFallback atCall "register" address then
            match allocated : atCall.objAt address with
            | some object =>
              have hit : Reaches p display callFn 98 site.id (site.withRest callFn 96 rest) atCall := by
                obtain ⟨env, x, f, arg, callShape, suspended⟩ :=
                  suspend_checked (dispatch := callFn) (n := 96) prefixRun checked rest
                refine ⟨linked, pre, env, x, .var f, [.var arg], rest, root, ?_, suspended⟩
                change executableUnits linked = _
                rw [cut, callShape]
              return ⟨site, rest, atCall, hit, callee, address, argument, route, object, allocated⟩
            | none => throw (IO.userError "the callback object was not live")
          else throw (IO.userError "the registration did not take the retained host route")
        | _ => throw (IO.userError "the reached initializer did not pass a callback object")
    | none => pure ()
    match ran : DirectCallSchedule.run callFn 100 [unit] state with
    | .ok () next =>
      have nextPrefix : DirectCallSchedule.run callFn 100 (pre ++ [unit]) linked.ready = .ok () next := by
        rw [CoreJS.HoistedFunctionLink.run_append]
        simp only [M.bind_apply, prefixRun, ran]
      have nextCut : executableUnits linked = (pre ++ [unit]) ++ rest := by
        rw [cut]
        simp [List.append_assoc]
      findRegistration linked root (pre ++ [unit]) next nextPrefix rest nextCut
    | _ => throw (IO.userError "a unit before register(callback) did not complete")
termination_by _ _ _ units _ => units.length

def reachRegistration (program : Program) {w : World} {display : Display} :
    IO (ReachedRegistration program w display) := do
  let checked ← IO.ofExcept (checkLink program)
  let linked := checked.forWorld w display
  if root : linked.ready.region = 0 then
    return ← findRegistration linked root [] linked.ready rfl (executableUnits linked) rfl
  else throw (IO.userError "the registration fixture did not link at its root")

end EsmSplit.Approaches.Operations

end
