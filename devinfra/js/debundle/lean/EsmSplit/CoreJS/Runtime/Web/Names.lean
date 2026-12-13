module

@[expose] public section

namespace CoreJS.WebName

/-! Web IDL interface objects and global operations use the public interface
or operation name. Methods installed on a prototype use
`Interface.prototype.operation`. Host-owned instances have separate allocation
identities. These are stable encodings, shared by property and call dispatch. -/

@[match_pattern] abbrev abortController : String := "AbortController"
@[match_pattern] abbrev requestAnimationFrame : String := "requestAnimationFrame"
@[match_pattern] abbrev consoleLog : String := "console.log"
@[match_pattern] abbrev queueMicrotask : String := "queueMicrotask"
@[match_pattern] abbrev messageChannel : String := "MessageChannel"
@[match_pattern] abbrev documentGetElementById : String := "Document.prototype.getElementById"
@[match_pattern] abbrev documentCreateElement : String := "Document.prototype.createElement"
@[match_pattern] abbrev eventTargetAdd : String := "EventTarget.prototype.addEventListener"
@[match_pattern] abbrev eventTargetRemove : String := "EventTarget.prototype.removeEventListener"
@[match_pattern] abbrev elementReplaceChildren : String := "Element.prototype.replaceChildren"
@[match_pattern] abbrev performanceNow : String := "Performance.prototype.now"
@[match_pattern] abbrev canvasGetContext : String := "HTMLCanvasElement.prototype.getContext"

def eventTargetMember : String → Option String
  | "addEventListener" => some eventTargetAdd
  | "removeEventListener" => some eventTargetRemove
  | _ => none

end CoreJS.WebName

end
