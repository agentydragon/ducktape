import { expect } from "playwright/test";
import { visual, waitForStable } from "../../../../testing/frontend_visual/visual_page";
import { presentations, mountExample } from "./presentation_cases";

presentations("github", [
  {
    name: "push_files",
    summaries: { "github-push-files-preview": {} },
    async checkExpanded(sidebar) {
      await expect(sidebar.getByText("Comparison unavailable. Files show proposed contents.")).toBeVisible();
    },
    arguments: {
      owner: "example",
      repo: "service",
      branch: "docs",
      message: "docs: document deployment checks",
      files: [
        { path: "docs/deployment.md", content: "# Deployment checks\n\nWait for readiness before shifting traffic.\n" },
        { path: "deploy/checks.py", content: "def ready(status: str) -> bool:\n    return status == 'ok'\n" },
      ],
    },
    result: { ref: "refs/heads/docs", object: { sha: "0123456789abcdef0123456789abcdef01234567", type: "commit" } },
    resultText: "Pushed to docs.",
  },
  {
    name: "delete_file",
    arguments: {
      owner: "example",
      repo: "service",
      path: "docs/old-guide.md",
      message: "docs: remove old deployment guide",
      branch: "docs",
    },
    result: { commit: { sha: "0123456789abcdef0123456789abcdef01234567" }, content: null },
    resultText: "Deleted file.",
    compactCardExpands: false,
  },
  {
    name: "update_pull_request",
    arguments: {
      owner: "example",
      repo: "service",
      pullNumber: 42,
      state: "closed",
      body: "Closed in favor of a smaller change.\nThe readiness checks move to a follow-up.",
    },
    result: { id: "4200", url: "https://github.com/example/service/pull/42" },
    resultText: "Pull request updated.",
  },
  {
    name: "update_pull_request_branch",
    arguments: { owner: "example", repo: "service", pullNumber: 42, expectedHeadSha: "0123456789abcdef" },
    result: "Pull request branch update is in progress",
    resultText: "Update queued",
  },
  {
    name: "create_or_update_file",
    arguments: {
      owner: "example",
      repo: "service",
      path: "docs/deployment.md",
      content: "# Deployment checks\n\nWait for readiness before shifting traffic.\n",
      message: "docs: document deployment checks",
      branch: "docs",
      allow_symlink_write: false,
    },
    result: {
      commit: {
        sha: "0123456789abcdef0123456789abcdef01234567",
        html_url: "https://github.com/example/service/commit/0123456789abcdef0123456789abcdef01234567",
      },
      content: {
        name: "deployment.md",
        path: "docs/deployment.md",
        sha: "abcdef0123456789abcdef0123456789abcdef01",
        html_url: "https://github.com/example/service/blob/docs/docs/deployment.md",
      },
    },
    resultText: "Committed file changes.",
  },
  {
    name: "create_branch",
    arguments: { owner: "example", repo: "service", branch: "docs", from_branch: "devel" },
    result: { ref: "refs/heads/docs", object: { sha: "0123456789abcdef0123456789abcdef01234567", type: "commit" } },
    resultText: "Created branch docs.",
    compactCardExpands: false,
  },
  {
    name: "create_pull_request",
    arguments: {
      owner: "example",
      repo: "service",
      title: "Document deployment checks",
      head: "docs",
      base: "devel",
      body: "Explain readiness checks.\nInclude rollback instructions.",
      draft: true,
      maintainer_can_modify: false,
      reviewers: ["reviewer"],
    },
    result: { id: "4200", html_url: "https://github.com/example/service/pull/42" },
    resultText: "Pull request created.",
  },
  {
    name: "search_pull_requests",
    arguments: {
      owner: "example",
      repo: "service",
      query: "is:open label:bug",
      page: 2,
      perPage: 10,
      sort: "updated",
      order: "desc",
      fields: ["number", "title", "state", "html_url"],
    },
    result: {
      total_count: 11,
      incomplete_results: true,
      items: [
        {
          number: 42,
          title: "Handle deployment checks",
          state: "open",
          html_url: "https://github.com/example/service/pull/42",
        },
      ],
    },
    resultText: "Handle deployment checks",
  },
  {
    name: "list_pull_requests",
    arguments: { owner: "example", repo: "service", state: "open", base: "devel" },
    result: [
      {
        number: 42,
        title: "Document deployment checks",
        state: "open",
        draft: true,
        merged: false,
        html_url: "https://github.com/example/service/pull/42",
        head: { ref: "docs" },
        base: { ref: "devel" },
      },
    ],
    resultText: "Document deployment checks",
  },
  {
    name: "pull_request_read",
    arguments: { owner: "example", repo: "service", pullNumber: 42, method: "get_review_comments", perPage: 10 },
    result: {
      review_threads: [
        {
          id: "PRRT_test",
          is_resolved: false,
          is_outdated: false,
          total_count: 1,
          comments: [
            {
              path: "docs/deploy.md",
              line: 12,
              author: "test-reviewer",
              body: "Please document the rollback.",
              html_url: "https://github.com/example/service/pull/42#discussion_r81",
            },
          ],
        },
      ],
      totalCount: 1,
      pageInfo: { hasNextPage: false, hasPreviousPage: false },
    },
    resultText: "Please document the rollback.",
  },
  {
    name: "merge_pull_request",
    arguments: {
      owner: "example",
      repo: "service",
      pullNumber: 42,
      merge_method: "squash",
      expectedHeadSha: "0123456789abcdef",
      commit_title: "Document deployment checks",
    },
    result: {
      sha: "0123456789abcdef0123456789abcdef01234567",
      merged: true,
      message: "Pull Request successfully merged",
    },
    resultText: "Pull request merged.",
  },
  {
    name: "request_copilot_review",
    arguments: { owner: "example", repo: "service", pullNumber: 42 },
    result: { status: "requested" },
    resultText: "Copilot review requested.",
  },
  {
    name: "pull_request_review_write",
    arguments: {
      owner: "example",
      repo: "service",
      pullNumber: 42,
      method: "submit_pending",
      event: "REQUEST_CHANGES",
      body: "Add a rollback section.",
    },
    result: "pending pull request review successfully submitted",
    resultText: "pending pull request review successfully submitted",
  },
  {
    name: "add_comment_to_pending_review",
    arguments: {
      owner: "example",
      repo: "service",
      pullNumber: 42,
      path: "docs/deploy.md",
      subjectType: "LINE",
      line: 12,
      side: "RIGHT",
      body: "Please indicate the previous revision.",
    },
    result: "pull request review comment successfully added to pending review",
    resultText: "pull request review comment successfully added to pending review",
  },
  {
    name: "add_reply_to_pull_request_comment",
    arguments: {
      owner: "example",
      repo: "service",
      pullNumber: 42,
      commentId: 81,
      body: "Added the rollback instructions.",
      reaction: "+1",
    },
    result: {
      comment: { id: "82", url: "https://github.com/example/service/pull/42#discussion_r82" },
      reaction: { id: "91" },
    },
    resultText: "Reply and reaction posted",
  },
  {
    name: "issue_read",
    arguments: { owner: "example", repo: "service", issue_number: 7, method: "get" },
    result: {
      method: "get",
      issue: {
        number: 7,
        title: "Review staging readiness",
        state: "open",
        html_url: "https://github.com/example/service/issues/7",
        labels: ["deployments"],
        assignees: ["test-reviewer"],
        body: "Confirm readiness on the staging environment.",
      },
    },
    resultText: "Confirm readiness on the staging environment.",
  },
  {
    name: "list_issues",
    arguments: {
      owner: "example",
      repo: "service",
      state: "OPEN",
      labels: ["deployments"],
      field_filters: [{ field_name: "Priority", value: "P1" }],
    },
    result: {
      issues: [
        {
          number: 7,
          title: "Review staging readiness",
          state: "OPEN",
          html_url: "https://github.com/example/service/issues/7",
          labels: ["deployments"],
          assignees: ["test-reviewer"],
        },
      ],
      totalCount: 4,
      pageInfo: { hasNextPage: true, hasPreviousPage: false },
    },
    resultText: "More results available.",
  },
  {
    name: "search_issues",
    compact: ["repo:example/service is:open label:deployments"],
    approval: "compact",
    compactCardExpands: false,
    arguments: { query: "repo:example/service is:open label:deployments" },
    result: {
      items: [
        {
          number: 7,
          title: "Review staging readiness",
          state: "OPEN",
          html_url: "https://github.com/example/service/issues/7",
          labels: ["deployments"],
          assignees: ["test-reviewer"],
        },
      ],
      total_count: 1,
      incomplete_results: false,
    },
    resultText: "Review staging readiness",
  },
  {
    name: "issue_write",
    approval: "review",
    async checkCompact(sidebar) {
      const issue = sidebar.getByRole("link", { name: "example/service#7", exact: true });
      await expect(issue).toHaveAttribute("href", "https://github.com/example/service/issues/7");
      await expect(sidebar).toContainText("Edit issue fields Priority");
    },
    expanded: ["Priority P1", "Decisions require full review."],
    arguments: {
      owner: "example",
      repo: "service",
      issue_number: 7,
      method: "update",
      title: "Review staging readiness",
      state: "closed",
      state_reason: "completed",
      labels: ["deployments"],
      issue_fields: [{ field_name: "Priority", field_option_name: "P1" }],
    },
    result: { id: "7700", url: "https://github.com/example/service/issues/7" },
    resultText: "Issue updated.",
  },
  {
    name: "sub_issue_write",
    arguments: {
      owner: "example",
      repo: "service",
      issue_number: 7,
      method: "add",
      sub_issue_id: 7800,
      replace_parent: true,
    },
    result: {
      method: "add",
      issue: {
        number: 8,
        title: "Document rollback checks",
        html_url: "https://github.com/example/service/issues/8",
        assignees: [],
      },
    },
    resultText: "Sub-issue linked.",
  },
  {
    name: "add_issue_comment",
    arguments: {
      owner: "example",
      repo: "service",
      issue_number: 7,
      body: "Staging is ready for review.",
      reaction: "rocket",
    },
    result: {
      comment: { id: "70", url: "https://github.com/example/service/issues/7#issuecomment-70" },
      reaction: { id: "71" },
    },
    resultText: "Comment and reaction posted",
  },
  {
    name: "update_issue_comment",
    arguments: { owner: "example", repo: "service", comment_id: 70, body: "Staging and rollback checks both passed." },
    result: { id: "70", html_url: "https://github.com/example/service/issues/7#issuecomment-70" },
    resultText: "Comment updated",
  },
  {
    name: "list_issue_fields",
    compact: ["example/service"],
    approval: "compact",
    compactCardExpands: false,
    arguments: { owner: "example", repo: "service" },
    result: [
      {
        id: "IF_priority",
        name: "Priority",
        data_type: "SINGLE_SELECT",
        visibility: "PRIVATE",
        options: [{ id: "IF_opt", name: "P1", color: "ORANGE" }],
      },
    ],
    resultText: "Options P1",
  },
  {
    name: "list_issue_types",
    compact: ["example/service"],
    approval: "compact",
    compactCardExpands: false,
    arguments: { owner: "example", repo: "service" },
    result: [{ id: 1, name: "Bug", description: "Unexpected application behavior", is_enabled: true }],
    resultText: "Unexpected application behavior",
  },
  {
    name: "get_label",
    arguments: { owner: "example", repo: "service", name: "deployments" },
    result: { name: "deployments", description: "Release and rollout work", color: "0366d6" },
    resultText: "Release and rollout work",
  },
  {
    name: "create_repository",
    arguments: {
      name: "demo-rollout",
      organization: "example",
      private: true,
      autoInit: true,
      description: "Tools for staging rollout",
    },
    result: { id: "13", url: "https://github.com/example/demo-rollout" },
    resultText: "Repository created",
  },
  {
    name: "fork_repository",
    arguments: { owner: "example", repo: "service", organization: "test-destination" },
    result: "Fork is in progress",
    resultText: "Fork accepted",
  },
  {
    name: "get_file_contents",
    arguments: { owner: "example", repo: "service", path: "docs", ref: "refs/heads/devel" },
    result: [
      {
        name: "readiness.md",
        path: "docs/readiness.md",
        type: "file",
        size: 120,
        html_url: "https://github.com/example/service/blob/devel/docs/readiness.md",
      },
    ],
    resultText: "docs/readiness.md",
  },
  {
    name: "get_commit",
    arguments: {
      owner: "example",
      repo: "service",
      sha: "0123456789abcdef0123456789abcdef01234567",
      detail: "full_patch",
    },
    result: {
      sha: "0123456789abcdef0123456789abcdef01234567",
      html_url: "https://github.com/example/service/commit/0123456789abcdef0123456789abcdef01234567",
      commit: {
        message: "Document readiness checks",
        author: { name: "Test maintainer", date: "2026-11-19T18:00:00Z" },
      },
      stats: { additions: 1, deletions: 0 },
      files: [
        { filename: "docs/readiness.md", status: "added", additions: 1, patch: "@@ -0,0 +1 @@\n+Check readiness." },
      ],
    },
    resultText: "Check readiness.",
  },
  {
    name: "list_commits",
    arguments: { owner: "example", repo: "service", sha: "devel", path: "docs", perPage: 5 },
    result: [
      {
        sha: "0123456789abcdef0123456789abcdef01234567",
        html_url: "https://github.com/example/service/commit/0123456789abcdef0123456789abcdef01234567",
        commit: {
          message: "Document readiness checks",
          author: { name: "Test maintainer", date: "2026-11-19T18:00:00Z" },
        },
      },
    ],
    resultText: "Document readiness checks",
  },
  {
    name: "list_branches",
    arguments: { owner: "example", repo: "service", perPage: 5 },
    result: [
      { name: "devel", sha: "0123456789abcdef0123456789abcdef01234567", protected: true },
      { name: "docs", sha: "0123456789abcdef0123456789abcdef01234567", protected: false },
    ],
    resultText: "Protected",
  },
  {
    name: "list_tags",
    arguments: { owner: "example", repo: "service" },
    result: [{ name: "v1.2.0", sha: "0123456789abcdef0123456789abcdef01234567" }],
    resultText: "v1.2.0",
  },
  {
    name: "get_tag",
    arguments: { owner: "example", repo: "service", tag: "v1.2.0" },
    result: { ref: "refs/tags/v1.2.0", object: { type: "commit", sha: "0123456789abcdef0123456789abcdef01234567" } },
    resultText: "Lightweight tag",
  },
  {
    name: "list_releases",
    arguments: { owner: "example", repo: "service", perPage: 5 },
    result: [
      {
        id: 15,
        tag_name: "v1.2.0",
        name: "Rollout tools 1.2",
        html_url: "https://github.com/example/service/releases/tag/v1.2.0",
        published_at: "2026-11-19T18:00:00Z",
        prerelease: false,
        draft: false,
        body: "Adds staging readiness and rollback checks.",
      },
    ],
    resultText: "Rollout tools 1.2",
  },
  {
    name: "get_latest_release",
    arguments: { owner: "example", repo: "service" },
    result: {
      id: 15,
      tag_name: "v1.2.0",
      name: "Rollout tools 1.2",
      html_url: "https://github.com/example/service/releases/tag/v1.2.0",
      published_at: "2026-11-19T18:00:00Z",
      prerelease: false,
      draft: false,
      body: "Adds staging readiness and rollback checks.",
    },
    resultText: "Adds staging readiness",
  },
  {
    name: "get_release_by_tag",
    arguments: { owner: "example", repo: "service", tag: "v1.2.0" },
    result: {
      id: 15,
      tag_name: "v1.2.0",
      name: "Rollout tools 1.2",
      html_url: "https://github.com/example/service/releases/tag/v1.2.0",
      published_at: "2026-11-19T18:00:00Z",
      prerelease: false,
      draft: false,
      body: "Adds staging readiness and rollback checks.",
    },
    resultText: "Rollout tools 1.2",
  },
  {
    name: "search_commits",
    arguments: { query: "repo:example/service readiness", perPage: 5 },
    result: {
      total_count: 1,
      incomplete_results: false,
      items: [
        {
          sha: "0123456789abcdef0123456789abcdef01234567",
          html_url: "https://github.com/example/service/commit/0123456789abcdef0123456789abcdef01234567",
          commit: {
            message: "Document readiness checks",
            author: { name: "Test maintainer", date: "2026-11-19T18:00:00Z" },
          },
          repository: { full_name: "example/service" },
        },
      ],
    },
    resultText: "Document readiness checks",
  },
  {
    name: "get_me",
    arguments: {},
    result: {
      login: "test-reviewer",
      profile_url: "https://github.com/test-reviewer",
      details: { name: "Test reviewer", company: "Example organization" },
    },
    resultText: "Test reviewer",
    compactCardExpands: false,
  },
  {
    name: "get_team_members",
    copy: { title: "Find release reviewers", description: "Read the release reviewers team roster." },
    compact: ["example/release-reviewers"],
    approval: "compact",
    compactCardExpands: false,
    arguments: { org: "example", team_slug: "release-reviewers" },
    result: ["test-reviewer"],
    resultText: "test-reviewer",
  },
  {
    name: "get_teams",
    arguments: { user: "test-reviewer" },
    result: [
      {
        org: "example",
        teams: [{ name: "Release reviewers", slug: "release-reviewers", description: "Review staging changes" }],
      },
    ],
    resultText: "Release reviewers",
    compactCardExpands: false,
  },
  {
    name: "list_repository_collaborators",
    copy: { title: "Check who has repository access", description: "Read the repository's direct collaborators." },
    compact: ["example/service"],
    approval: "compact",
    compactCardExpands: false,
    arguments: { owner: "example", repo: "service", affiliation: "direct" },
    result: {
      firstPage: 1,
      lastPage: 3,
      nextPage: 2,
      prevPage: 0,
      items: [{ login: "test-reviewer", id: 8, role_name: "triage" }],
    },
    resultText: "Triage",
  },
  {
    name: "search_code",
    arguments: { query: "repo:example/service readiness", perPage: 5 },
    result: {
      total_count: 1,
      incomplete_results: false,
      items: [
        {
          name: "readiness.md",
          path: "docs/readiness.md",
          sha: "0123456789abcdef0123456789abcdef01234567",
          repository: "example/service",
          text_matches: [{ fragment: "Wait for staging readiness." }],
        },
      ],
    },
    resultText: "Wait for staging readiness.",
  },
  {
    name: "search_repositories",
    arguments: { query: "org:example rollout", minimal_output: true },
    result: {
      total_count: 1,
      incomplete_results: false,
      items: [
        {
          id: 10,
          name: "service",
          full_name: "example/service",
          html_url: "https://github.com/example/service",
          description: "Staging rollout tools",
          language: "Go",
          stargazers_count: 12,
        },
      ],
    },
    resultText: "Staging rollout tools",
    compactCardExpands: false,
  },
  {
    name: "search_users",
    arguments: { query: "org:example reviewer" },
    result: {
      total_count: 1,
      incomplete_results: false,
      items: [{ login: "test-reviewer", profile_url: "https://github.com/test-reviewer" }],
    },
    resultText: "test-reviewer",
    compactCardExpands: false,
  },
  {
    name: "actions_get",
    copy: { title: "Inspect the staging readiness job", description: "Read the job's status and steps." },
    compact: ["Workflow job 208 in example/service"],
    approval: "compact",
    compactCardExpands: false,
    arguments: { owner: "example", repo: "service", method: "get_workflow_job", resource_id: "208" },
    result: {
      method: "get_workflow_job",
      workflow_job: {
        id: 208,
        run_id: 81,
        name: "Check staging readiness",
        status: "completed",
        conclusion: "failure",
        html_url: "https://github.com/example/service/actions/runs/81/job/208",
        steps: [{ name: "Verify readiness", number: 1, status: "completed", conclusion: "failure" }],
      },
    },
    resultText: "Verify readiness",
  },
  {
    name: "actions_list",
    copy: { title: "Find rollout runs", description: "Look for recently completed rollout runs." },
    compact: ["Workflow runs of workflow rollout.yml in example/service"],
    approval: "compact",
    compactCardExpands: false,
    arguments: {
      owner: "example",
      repo: "service",
      method: "list_workflow_runs",
      resource_id: "rollout.yml",
      workflow_runs_filter: { branch: "devel", status: "completed" },
    },
    result: {
      total_count: 1,
      workflow_runs: [
        {
          id: 81,
          name: "Rollout checks",
          display_title: "Check staging deployment",
          workflow_id: 4,
          run_number: 5,
          run_attempt: 1,
          status: "completed",
          conclusion: "failure",
          head_branch: "devel",
          html_url: "https://github.com/example/service/actions/runs/81",
        },
      ],
    },
    resultText: "Check staging deployment",
  },
  {
    name: "actions_run_trigger",
    arguments: { owner: "example", repo: "service", method: "rerun_failed_jobs", run_id: 81 },
    result: {
      method: "rerun_failed_jobs",
      rerun_failed: {
        message: "Failed jobs have been queued for re-run",
        run_id: 81,
        status: "201 Created",
        status_code: 201,
      },
    },
    resultText: "Rerun queued",
  },
  {
    name: "get_job_logs",
    copy: { title: "Inspect the failed rollout checks", description: "Read the failed jobs' logs." },
    compact: ["Failed job logs from run 81 in example/service"],
    approval: "compact",
    compactCardExpands: false,
    arguments: {
      owner: "example",
      repo: "service",
      run_id: 81,
      failed_only: true,
      return_content: true,
      tail_lines: 25,
    },
    result: {
      run_id: 81,
      failed_jobs: 1,
      total_jobs: 2,
      message: "Retrieved logs for 1 failed jobs",
      logs: [
        {
          job_id: 208,
          job_name: "Check staging readiness",
          logs_content: "The health endpoint returned 503.",
          message: "Log content",
          original_length: 100,
        },
      ],
      return_format: { content: true, urls: false },
    },
    resultText: "The health endpoint returned 503.",
  },
  {
    name: "run_secret_scanning",
    arguments: { owner: "example", repo: "service", files: ["EXAMPLE_CONFIG=stub", "EXAMPLE_TOKEN=fixture-only"] },
    result: "Hosted scanner receipt fixture",
    resultText: "View submitted content and scan findings in Raw.",
  },
  {
    name: "ui_get",
    copy: { title: "Find reviewers for the release", description: "Read the repository's reviewer choices." },
    compact: ["Reviewers in example/service"],
    approval: "compact",
    compactCardExpands: false,
    arguments: { owner: "example", repo: "service", method: "reviewers" },
    result: {
      method: "reviewers",
      reviewers: {
        users: [{ login: "test-reviewer", avatar_url: "" }],
        teams: [{ org: "example", name: "Release reviewers", slug: "release-reviewers" }],
        totalCount: 2,
        has_more: false,
      },
    },
    resultText: "Release reviewers",
  },
]);

visual("test_github_push_compact_diff", "both", async (page, capture, viewport) => {
  const sha = "0123456789abcdef0123456789abcdef01234567";
  const message = "docs: update the deployment guide";
  const args = {
    owner: "example",
    repo: "service",
    branch: "docs",
    message: message,
    files: [
      { path: "docs/deploy.md", content: "# Deploy\n\nCheck readiness.\nKeep rollback ready.\n" },
      { path: "docs/verify.md", content: "# Verify\n\nCheck the logs.\n" },
    ],
  };
  await mountExample(
    page,
    viewport.width,
    "github",
    "push_files",
    args,
    { content: [], structuredContent: { ref: "refs/heads/docs", object: { sha: sha, type: "commit" } } },
    {
      "github-push-files-preview": {
        baseCommitSha: sha,
        files: [{ path: "docs/deploy.md", content: "# Deploy\n\nWait 30 seconds.\nKeep rollback ready.\n" }],
      },
    }
  );
  const sidebar = page.locator("[data-action-visual=sidebar]");
  await sidebar.getByRole("button", { name: "Expand ", exact: false }).click();
  await expect(sidebar.getByRole("link", { name: "0123456" })).toHaveAttribute(
    "href",
    `https://github.com/example/service/commit/${sha}`
  );
  const changedFile = sidebar.getByRole("button", { name: "docs/deploy.md · +1 -1", exact: true });
  const unverifiedName = "docs/verify.md · 26 B";
  const unverifiedFile = sidebar.getByRole("button", { name: unverifiedName, exact: true });
  await expect(changedFile).toHaveAttribute("aria-expanded", "false");
  await expect(unverifiedFile).toHaveAttribute("aria-expanded", "false");
  const unverifiedFrame = sidebar
    .locator("[data-layout=disclosure]")
    .filter({ has: page.getByRole("button", { name: unverifiedName, exact: true }) });
  await unverifiedFrame.scrollIntoViewIfNeeded();
  await expect(changedFile).toBeInViewport({ ratio: 0.95 });
  await expect(unverifiedFile).toBeInViewport({ ratio: 0.95 });
  await expect(sidebar.getByText(message, { exact: true })).toBeVisible();
  await capture({ target: sidebar, checkpoint: "files" });
  await changedFile.click();
  const added = sidebar.getByText("+Check readiness.", { exact: true });
  await added.scrollIntoViewIfNeeded();
  await expect(sidebar.getByText("-Wait 30 seconds.", { exact: true })).toBeInViewport();
  await expect(added).toBeInViewport();
  await capture({ target: sidebar, checkpoint: "diff" });
  const approve = sidebar.getByRole("button", { name: "Approve ", exact: false });
  await approve.scrollIntoViewIfNeeded();
  await expect(approve).toBeInViewport();
  await expect(sidebar.getByRole("button", { name: "Deny ", exact: false })).toBeInViewport();
  await capture({ target: sidebar, checkpoint: "decision" });
  await sidebar.getByRole("button", { name: "Proposed contents", exact: true }).click();
  await expect(sidebar.getByText("Check readiness.", { exact: true })).toBeVisible();
  await unverifiedFile.click();
  const unverifiedBody = sidebar.getByRole("region", { name: unverifiedName, exact: true });
  await unverifiedBody.scrollIntoViewIfNeeded();
  await expect(unverifiedBody.getByText("Check the logs.", { exact: true })).toBeVisible();
});
for (const [id0, mixed] of [
  ["labels-only", false],
  ["mixed", true],
] as const) {
  visual("test_issue_update_compact" + "[" + id0 + "]", "both", async (page, capture, viewport) => {
    const args = {
      ...{ owner: "example", repo: "service", issue_number: 7 },
      method: "update",
      labels: ["bug", "upstream-waiting", "needs investigation", "triage"],
    };
    if (mixed) {
      Object.assign(args, {
        title: "Verify staging readiness",
        assignees: ["alex", "taylor"],
        state: "closed",
        state_reason: "not_planned",
      });
    }
    await mountExample(
      page,
      viewport.width,
      "github",
      "issue_write",
      args,
      { content: [], structuredContent: { id: "7700" }, isError: false },
      {
        "github-label-summaries": {
          labels: [
            { name: "bug", color: "d73a4a" },
            { name: "upstream-waiting", color: "0052cc" },
            { name: "needs investigation", color: "fbca04" },
          ],
        },
      }
    );
    const sidebar = page.locator("[data-action-visual=sidebar]");
    const issue = sidebar.getByRole("link", { name: "example/service#7", exact: true });
    await expect(issue).toHaveAttribute("href", "https://github.com/example/service/issues/7");
    if (mixed) {
      await expect(sidebar).toContainText("Close example/service#7");
      await expect(sidebar).toContainText("New title Verify staging readiness");
      await expect(sidebar).toContainText("Reason Not planned");
      await expect(sidebar).toContainText("Set assignees to alex, taylor");
      await expect(sidebar).toContainText("Set labels to");
    }
    const badges = sidebar.locator(".mantine-Badge-root");
    await expect(badges.filter({ hasText: "bug" })).toHaveCSS("background-color", "rgb(215, 58, 74)");
    await expect(badges.filter({ hasText: "upstream-waiting" })).toHaveCSS("color", "rgb(255, 255, 255)");
    await expect(badges.filter({ hasText: "needs investigation" })).toHaveCSS("color", "rgb(0, 0, 0)");
    await expect(badges.filter({ hasText: "triage" })).toBeVisible();
    await expect(sidebar.getByRole("button", { name: "Approve ", exact: false })).toBeVisible();
    await expect(sidebar.getByRole("button", { name: "Deny ", exact: false })).toBeVisible();
    await expect(sidebar.getByRole("button", { name: "Expand ", exact: false })).toHaveCount(0);
    await waitForStable(page);
    await capture({ target: sidebar });
  });
}
