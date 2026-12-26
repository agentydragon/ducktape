module

public import EsmSplit.CoreJS.RealmLayout

@[expose] public section

/-! The initial RegExp prototype and the functions backing its accessors. -/

namespace CoreJS

def regexpSplitHandle : String := "%RegExp.prototype[%Symbol.split%]%"

def regexpPrototype : Obj :=
  let getters :=
    regexpGetters.zipIdx.map fun ((name, _), i) =>
      (PropertyKey.str name,
        Property.accessor (.obj ⟨0, regexpProto.index + 1 + i⟩) .undef false true)
  { proto := some objectProto,
    props :=
      [intrinsicLink "constructor" .regExp] ++ hostMembers "RegExp.prototype" ["exec"] ++ getters ++
        hostMembers "RegExp.prototype" ["compile", "toString", "test"] ++
        [(.symbol (.wellKnown .matchSymbol),
            .data (.host "%RegExp.prototype[%Symbol.match%]%") true false true),
         (.symbol (.wellKnown .replace),
            .data (.host "%RegExp.prototype[%Symbol.replace%]%") true false true),
         (.symbol (.wellKnown .split), .data (.host regexpSplitHandle) true false true)] }

def regexpGetterObject (name : String) (getter : RegExpGetter) : Obj :=
  let label := "get " ++ name
  let f := Func.mk (.fixed label) .method false [] [.ret (.prim (.regExpGet getter) [.this])]
  { proto := some functionProto, code := some (.closure f ⟨[], .undef, none⟩ []),
    props :=
      [("length", .data (.num 0) false false true), ("name", .data (.str label) false false true)] }

end CoreJS

end
