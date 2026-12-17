module

public import EsmSplit.CoreJS.Eval
public import EsmSplit.CoreJS.ExternalCall
public import EsmSplit.CoreJS.OpenCall

@[expose] public section

namespace CoreJS.ExternalCall

variable {w : World} {s : State w} {name : String} {this : Val} {args : List Val}

/-- Hand off the receiver before the arguments: repeated objects must
reuse the handle allocated on their first appearance. -/
theorem eval (route : eligible s name this args) (n : Nat) :
    callFn (n + 1) (.host name) this args s =
    (do let receiver ← toW this
        let inputs ← args.mapM toW
        converse n hostCode [] (.host name receiver inputs false)) s := by
  obtain ⟨set, get, reflected, one, read, define⟩ := ordinary_of_eligible route
  simp [callFn]
  apply dispatch route (callFn n) (converse n)
  rfl

theorem eval_object {a : Addr} (route : eligible s name .undef [.obj a]) (n : Nat) :
    callFn (n + 1) (.host name) .undef [.obj a] s =
      (toW (.obj a) >>= fun arg => converse n hostCode [] (.host name (.prim .undef) [arg] false)) s := by
  rw [eval route]
  simp only [show (toW .undef : M w WVal) = pure (.prim .undef) from rfl,
    List.mapM_cons, List.mapM_nil, bind_assoc, pure_bind]

end CoreJS.ExternalCall

namespace CoreJS.HoistedFunctionLink

variable {w : World} {c : OpenCall w} {s : State w} {name : String} {a : Addr}

/-- The production call spends one tick on dispatch. The initializer resumes
only on a normal reply, with all effects of the conversation intact. -/
theorem OpenCall.invoke_host (callee : c.callee = .host name) (args : c.args = [.obj a])
    (route : hostFallback s name a) (n : Nat) :
    c.invoke (callFn (n + 1)) s =
      ((toW (.obj a) >>= fun arg =>
        converse n hostCode [] (.host name (.prim .undef) [arg] false)) >>= c.resume) s := by
  rw [OpenCall.invoke, callee, args]
  simp only [M.bind_apply, ExternalCall.eval_object route n]

private theorem handoff (s : State w) (a : Addr) :
    ∃ k t, toW (.obj a) s = .ok (.handle k) t ∧ fromW (.handle k) t = .ok (.obj a) t := by
  simp only [toW]
  split
  · next k found =>
      obtain ⟨lt, eq, _⟩ := Array.findIdx?_eq_some_iff_getElem.mp found
      refine ⟨k, s, rfl, ?_⟩
      simp only [fromW, Array.getElem?_eq_getElem lt, eq_of_beq eq]
  · refine ⟨_, _, rfl, ?_⟩
    simp [fromW]

/-- Once a source initializer reaches this dispatch, both ordered schedules
start the same conversation with a handle resolving to the argument. This
requires neither a finished run nor a prediction of the world's requests. -/
theorem OrderedLinks.hostDispatch {source candidate : Program} {display : Display} {n id : Nat}
    (proof : OrderedLinks source candidate) (hit : Reaches source display callFn (n + 1) id c s)
    (callee : c.callee = .host name) (args : c.args = [.obj a]) (route : hostFallback s name a) :
    ∃ k t, toW (.obj a) s = .ok (.handle k) t ∧ fromW (.handle k) t = .ok (.obj a) t ∧
      let result := (converse n hostCode [] (.host name (.prim .undef) [.handle k] false) >>= c.resume) t
      runProgram w display (n + 3) source = result ∧ runProgram w display (n + 3) candidate = result := by
  obtain ⟨k, t, sent, resolves⟩ := handoff s a
  refine ⟨k, t, sent, resolves, ?_⟩
  rw [hit.runProgram, (proof.openCall hit).runProgram, c.invoke_host callee args route]
  simp only [M.bind_apply, sent, and_self]

end CoreJS.HoistedFunctionLink

end
