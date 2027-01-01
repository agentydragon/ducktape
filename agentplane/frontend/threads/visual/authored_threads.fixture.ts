import { addNotificationEntry } from "../../notifications/testing/notification_fixtures";
import { modelFlags } from "../../sessions/testing/model_routes";
import { sessionFlags } from "../../testing/dispatcher_inventory_fixtures";
import { frontendConfigFlags } from "../../testing/frontend_config_routes";
import { ageOutage } from "../../testing/outage";
import { mountApp } from "../../testing/visual_app";
import {
  holdPosts,
  holdReadMarks,
  otherThreadReply,
  postKeys,
  seedReadThread,
  threadFlags,
  threadIsRead,
} from "../testing/thread_routes";

declare global {
  interface Window {
    authoredThreadsVisual: {
      mountApp: typeof mountApp;
      ageOutage: typeof ageOutage;
      addNotificationEntry: typeof addNotificationEntry;
      holdPosts: typeof holdPosts;
      holdReadMarks: typeof holdReadMarks;
      otherThreadReply: typeof otherThreadReply;
      postKeys: typeof postKeys;
      seedReadThread: typeof seedReadThread;
      frontendConfigFlags: typeof frontendConfigFlags;
      modelFlags: typeof modelFlags;
      sessionFlags: typeof sessionFlags;
      threadFlags: typeof threadFlags;
      threadIsRead: typeof threadIsRead;
    };
  }
}
window.authoredThreadsVisual = {
  mountApp,
  ageOutage,
  addNotificationEntry,
  holdPosts,
  holdReadMarks,
  otherThreadReply,
  postKeys,
  seedReadThread,
  frontendConfigFlags,
  modelFlags,
  sessionFlags,
  threadFlags,
  threadIsRead,
};
