module

public import EsmSplit.CoreJS.ArgumentRead
public import EsmSplit.CoreJS.ObjectFrame
import EsmSplit.CoreJS.Request.Property

public section

namespace CoreJS

variable {W : World}

/-- Installing an ordinary class method preserves the protected argument.
Its closure captures the class environment with the selected home. -/
theorem classMethod_frame {r source} (nz : r ≠ 0) (env : Env)
    (safe : Env.Safe (ArgumentEnvelope r source) env) (home : Addr)
    (hh : ArgumentEnvelope r source (.obj home)) (k : PropertyKey) (f : Func) (anon : f.self = false) :
    ReachFrame (fun _ => True) r (· = source) [] (ArgumentEnvelope r source) (fun _ => True)
      (do
        let value ← makeClassMethod env home k "" f
        defineOwn home k
          { value := some value, writable := some true, enumerable := some false, configurable := some true } : M W Unit) := by
  apply defineMethod_frame (kind := .method) (enumerable := false) ArgumentEnvelope.away env home home hh k (f := f)
  intro affix
  apply reachFrame_makeClassMethodOf (env := env) (safe := safe) (home := home) (hh := hh) (key := k) (affix := affix) (f := f)
  intro e he name
  apply reachFrame_makeFuncWithScope (displayName := name) ArgumentEnvelope.away
    (fun kind => ArgumentEnvelope.obj _ (show kind.instanceProto.region ≠ r by cases kind <;> exact Ne.symm nz))
    (fun func => ArgumentEnvelope.obj _ (show func.intrinsicProto.region ≠ r by
      unfold Func.intrinsicProto
      repeat' split
      all_goals exact Ne.symm nz))
    (fun obj h => reachFrame_alloc obj h fun a ha => ArgumentEnvelope.obj a ha.1)
  rw [anon]
  exact reachFrame_pure _ _ _ _ _ he

/-- After the key expression returns, conversion and installation have the
same frame for a static method and an instance method. -/
theorem classMethodKey_frame {r source} (nz : r ≠ 0) (env : Env)
    (safe : Env.Safe (ArgumentEnvelope r source) env) (p c : Addr)
    (hp : ArgumentEnvelope r source (.obj p)) (hc : ArgumentEnvelope r source (.obj c))
    (static : Bool) (v : Val) (f : Func) (anon : f.self = false) {P : α → Prop} {next : M W α}
    (rest : ReachFrame (fun _ => True) r (· = source) [] (ArgumentEnvelope r source) P next) :
    let home := if static then c else p
    ReachFrame (fun _ => True) r (· = source) [] (ArgumentEnvelope r source) P (do
      let key ← toKey v
      let method ← makeClassMethod env home key "" f
      defineOwn home key { value := some method, writable := some true, enumerable := some false, configurable := some true }
      next) := by
  intro home
  have hh : ArgumentEnvelope r source (.obj home) := by cases static <;> assumption
  apply (reachFrame_toKey r (· = source) [] (ArgumentEnvelope r source) v).bind
  intro key _
  rw [← bind_assoc (makeClassMethod env home key "" f)]
  exact (classMethod_frame nz env safe home hh key f anon).bind fun _ _ => rest

end CoreJS

end
