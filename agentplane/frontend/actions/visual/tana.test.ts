import { expect } from "playwright/test";
import { presentations } from "./presentation_cases";

presentations("tana", [
  {
    name: "get_or_create_calendar_node",
    approval: "compact",
    async checkReceipt(receipt, example) {
      const nodeLink = receipt.getByRole("link", { name: example.resultText });
      await expect(nodeLink).toHaveAttribute("href", "https://app.tana.inc?nodeid=calendar-week-42");
      await expect(receipt.getByText("calendar-week-42", { exact: true })).toHaveCount(0);
    },
    arguments: { workspaceId: "workspace-123", granularity: "week", date: "2026-10-12" },
    result: '{"nodeId":"calendar-week-42"}',
    resultText: "Calendar node for week containing 2026-10-12",
    compactCardExpands: false,
    livePreview: [
      "tana-node-summaries",
      { workspace: { workspaceId: "workspace-123", name: "Product workspace" } },
      "Product workspace",
    ],
  },
  {
    name: "move_node",
    compact: ["Draft notes", "Website project"],
    async checkPending(pending) {
      await expect(pending).toContainText(
        "Move Draft notes to the start of Website project, keeping the source reference."
      );
      for (const [name, nodeId] of [
        ["Draft notes", "draft"],
        ["Website project", "website"],
      ] as const) {
        const nodeLink = pending.getByRole("link", { name, exact: true });
        await expect(nodeLink).toHaveAttribute("href", `https://app.tana.inc?nodeid=${nodeId}`);
        await expect(nodeLink).toHaveAttribute("target", "_blank");
        await expect(pending.getByText(nodeId, { exact: true })).toHaveCount(0);
      }
    },
    async checkReceipt(receipt) {
      const result = receipt.getByTestId("action-execution-outcome");
      const nodeLink = result.getByRole("link", { name: "Planning inbox" });
      await expect(nodeLink).toHaveAttribute("href", "https://app.tana.inc?nodeid=inbox");
      await expect(result.getByText("website", { exact: true })).toHaveCount(0);
    },
    arguments: { nodeId: "draft", targetNodeId: "website", position: "start", keepSourceReference: true },
    result:
      'Moved "Draft notes" from "Planning inbox" to "Website project" (start)\n\nNode ID: draft\nPrevious parent: Planning inbox (inbox)\nNew parent: Website project (website)\nPosition: start',
    resultText: "Moved Draft notes from Planning inbox to Website project (start).",
    livePreview: [
      "tana-node-summaries",
      {
        nodes: [
          { nodeId: "draft", name: "Draft notes" },
          { nodeId: "website", name: "Website project" },
        ],
      },
      "Website project",
    ],
  },
  {
    name: "read_node",
    scopedRead: true,
    compactCardExpands: false,
    compact: ["Plan review", "Includes descendants"],
    async checkCompact(sidebar) {
      await expect(sidebar.getByText(/level.*of descendants/)).toHaveCount(0);
    },
    pendingText: ["Up to 2 levels of descendants"],
    arguments: { nodeId: "task-1", maxDepth: 2 },
    result: "- [ ] Plan review <!-- node-id: task-1 -->\n  - Review the milestones <!-- node-id: child-1 -->",
    resultText: "Review the milestones",
    livePreview: ["tana-node-summaries", { nodes: [{ nodeId: "task-1", name: "Plan review" }] }, "Plan review"],
  },
  {
    name: "get_children",
    scopedRead: true,
    compact: ["Direct children of Plan review"],
    expanded: ["Up to 1 direct child, after the first 1"],
    arguments: { nodeId: "task-1", offset: 1, limit: 1 },
    result: {
      children: [
        {
          id: "child-1",
          name: "Milestone checklist",
          tags: [{ id: "tag-1", name: "Task" }],
          tagIds: ["tag-1"],
          childCount: 2,
          docType: "content",
          description: "Check the remaining milestones.",
          created: "2026-10-10T10:00:00.000Z",
          inTrash: false,
        },
      ],
      total: 4,
      hasMore: true,
    },
    resultText: "More child nodes available",
    livePreview: ["tana-node-summaries", { nodes: [{ nodeId: "task-1", name: "Plan review" }] }, "Plan review"],
  },
  {
    name: "open_node",
    arguments: { nodeId: "task-1", openType: "panel" },
    result: 'Opened "Plan review" in Tana (panel)',
    resultText: "Opened Plan review in a new side panel",
    livePreview: ["tana-node-summaries", { nodes: [{ nodeId: "task-1", name: "Plan review" }] }, "Plan review"],
  },
  {
    name: "list_workspaces",
    scopedRead: true,
    compact: ["List loaded Tana workspaces"],
    arguments: {},
    result: [{ id: "product", name: "Product workspace", homeNodeId: "home-1" }],
    resultText: "1 loaded workspace",
    compactCardExpands: false,
  },
  {
    name: "list_tags",
    scopedRead: true,
    compact: ["Product workspace and linked workspaces"],
    expanded: ["Up to 25 tags"],
    arguments: { workspaceId: "product", limit: 25 },
    result: [
      { id: "tag-1", name: "Task", color: "blue" },
      { id: "tag-2", name: "Milestone" },
    ],
    resultText: "2 tags returned",
    livePreview: [
      "tana-node-summaries",
      { workspace: { workspaceId: "product", name: "Product workspace" } },
      "Product workspace",
    ],
  },
  {
    name: "get_tag_schema",
    approval: "compact",
    compactCardExpands: false,
    async checkCompact(sidebar) {
      await expect(sidebar.getByText(/Include (inherited fields|edit instructions)/)).toHaveCount(0);
      const tag = sidebar.getByRole("link", { name: "Task", exact: true });
      await expect(tag).toHaveAttribute("href", "https://app.tana.inc?nodeid=tag-1");
      await expect(sidebar.getByRole("button", { name: "Deny " })).toBeVisible();
    },
    pendingText: ["Include inherited fields", "Include edit instructions"],
    arguments: { tagId: "tag-1", includeEditInstructions: true, includeInheritedFields: true },
    result:
      "# Tag definition: Task (id:tag-1)\n\n## Template Fields\n- **Status** (id:field-1):: Options = Active *[default]*\n  - Active (id:option-2) *[default]*\n  - Done (id:option-1)\n\n## Tag-Level Edit Instructions\nUpdate status after review.\n",
    resultText: "Options = Active",
    livePreview: ["tana-node-summaries", { nodes: [{ nodeId: "tag-1", name: "Task" }] }, "Task"],
  },
  {
    name: "edit_node",
    arguments: { nodeId: "task-1", name: { old_string: "Plan", new_string: "Schedule" } },
    result: "Successfully edited node task-1\nName: Schedule review",
    resultText: "Edited Schedule review",
    livePreview: ["tana-node-summaries", { nodes: [{ nodeId: "task-1", name: "Plan review" }] }, "Plan review"],
  },
  {
    name: "trash_node",
    arguments: { nodeId: "task-1" },
    result: 'Moved "Plan review" to trash\n\nNode ID: task-1\nTrash ID: trash-1',
    resultText: "Moved Plan review to trash",
    livePreview: ["tana-node-summaries", { nodes: [{ nodeId: "task-1", name: "Plan review" }] }, "Plan review"],
  },
  {
    name: "check_node",
    approval: "compact",
    compact: ["Plan review", "Syncs the mapped field if configured"],
    arguments: { nodeId: "task-1" },
    result: 'Checked "Plan review"',
    resultText: "Completed Plan review",
    livePreview: ["tana-node-summaries", { nodes: [{ nodeId: "task-1", name: "Plan review" }] }, "Plan review"],
  },
  {
    name: "uncheck_node",
    approval: "compact",
    compact: ["Plan review", "Syncs the mapped field if configured"],
    arguments: { nodeId: "task-1" },
    result: 'Unchecked "Plan review"',
    resultText: "Reopened Plan review",
    livePreview: ["tana-node-summaries", { nodes: [{ nodeId: "task-1", name: "Plan review" }] }, "Plan review"],
  },
  {
    name: "tag",
    approval: "compact",
    compact: ["Add Task to Plan review"],
    arguments: { nodeId: "task-1", action: "add", tagIds: ["tag-1"] },
    result: 'Adding tags on "Plan review" (task-1):\n✓ Task: Added tag "Task"',
    resultText: 'Added tag "Task"',
    livePreview: [
      "tana-node-summaries",
      {
        nodes: [
          { nodeId: "task-1", name: "Plan review" },
          { nodeId: "tag-1", name: "Task" },
        ],
      },
      "Plan review",
    ],
  },
  {
    name: "set_tag_checkbox",
    arguments: {
      tagId: "tag-1",
      showCheckbox: true,
      doneStateMapping: { fieldId: "field-1", checkedValues: ["option-1"], uncheckedValues: ["option-2"] },
    },
    result: '✅ Configured checkbox for tag "Task"\nCheckbox: enabled\nDone state mapping: configured',
    resultText: "Checkbox enabled for Task",
    livePreview: [
      "tana-node-summaries",
      {
        nodes: [
          { nodeId: "tag-1", name: "Task" },
          { nodeId: "field-1", name: "Status" },
          { nodeId: "option-1", name: "Done" },
          { nodeId: "option-2", name: "Active" },
        ],
      },
      "Task",
    ],
  },
  {
    name: "create_tag",
    arguments: {
      workspaceId: "product",
      name: "Milestone",
      description: "A checkpoint for a project.",
      extendsTagIds: ["tag-1"],
      showCheckbox: true,
    },
    result: '✅ Created tag "Milestone" extending Task\nTag ID: tag-2\nExtends: Task',
    resultText: "Created tag Milestone",
    livePreview: [
      "tana-node-summaries",
      { nodes: [{ nodeId: "tag-1", name: "Task" }], workspace: { workspaceId: "product", name: "Product workspace" } },
      "Task",
    ],
  },
  {
    name: "add_field_to_tag",
    arguments: {
      tagId: "tag-1",
      name: "Priority",
      dataType: "options",
      options: ["Standard", "Urgent"],
      defaultValue: "Standard",
    },
    result: '✅ Added field "Priority" to tag "Task"\nField ID: field-2\nData Type: options',
    resultText: "Added Priority (options) to Task",
    livePreview: ["tana-node-summaries", { nodes: [{ nodeId: "tag-1", name: "Task" }] }, "Task"],
  },
  {
    name: "set_field_content",
    arguments: { nodeId: "task-1", attributeId: "field-2", content: null },
    result: "Field cleared",
    resultText: "Field cleared",
    livePreview: [
      "tana-node-summaries",
      {
        nodes: [
          { nodeId: "task-1", name: "Plan review" },
          { nodeId: "field-2", name: "Notes" },
        ],
      },
      "Plan review",
    ],
  },
  {
    name: "set_field_option",
    arguments: { nodeId: "task-1", attributeId: "field-1", optionId: "option-1", mode: "append" },
    result: 'Appended field to option "Done"',
    resultText: "Appended to field Done",
    livePreview: [
      "tana-node-summaries",
      {
        nodes: [
          { nodeId: "task-1", name: "Plan review" },
          { nodeId: "field-1", name: "Status" },
          { nodeId: "option-1", name: "Done" },
        ],
      },
      "Plan review",
    ],
  },
  {
    name: "import_tana_paste",
    arguments: {
      parentNodeId: "task-1",
      content: "%%tana%%\n- Project kickoff #Task\n  - Owner:: Product\n  - Prepare the brief",
    },
    result:
      'Successfully imported 1 node(s) under "Plan review"\n\nTarget container: container-1\nCreated nodes:\n- kickoff-1 ("Project kickoff")',
    resultText: "Imported 1 node under Plan review",
    livePreview: ["tana-node-summaries", { nodes: [{ nodeId: "task-1", name: "Plan review" }] }, "Plan review"],
  },
]);
