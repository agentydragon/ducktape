import { ThreadService } from "../../../thread_service/api/threads_pb";
import { presentations, rpcExample } from "./presentation_cases";

const methods = ThreadService.method;
const threadId = "91000000-0000-4000-8000-000000000001";
const messageId = "91000000-0000-4000-8000-000000000002";
presentations("threads", [
  rpcExample(methods.listThreads, {
    copy: { title: "Find earlier review conversations", description: "Inspect the visible Thread inventory." },
    scopedRead: true,
    arguments: { includeClosed: true, limit: 5 },
    result: { threads: [{ threadId }] },
    compact: ["including closed Threads"],
    resultText: threadId,
    compactCardExpands: false,
  }),
  rpcExample(methods.readThread, {
    copy: {
      title: "Read the review conversation",
      description: "Inspect the retained messages of the selected Thread.",
    },
    scopedRead: true,
    compact: [threadId],
    arguments: { threadId, limit: 5 },
    result: { messages: [{ messageId, revision: 1n }] },
    resultText: "Returned one message.",
    compactCardExpands: false,
  }),
  rpcExample(methods.readThreadMessage, {
    copy: { title: "Check the review note", description: "Read one message in the review conversation." },
    scopedRead: true,
    compact: [messageId, threadId],
    arguments: { threadId, messageId },
    result: { message: { messageId, revision: 2n } },
    resultText: "Returned revision 2.",
    compactCardExpands: false,
  }),
]);
