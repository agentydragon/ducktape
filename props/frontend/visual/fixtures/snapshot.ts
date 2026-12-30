/**
 * Fixtures for the snapshot-detail scene: one snapshot's ground truth and its file tree.
 */
import type { ClustersListResponse, FileTreeResponse, SnapshotDetailResponse } from "../../src/lib/schema";

export const snapshotDetail: SnapshotDetailResponse = {
  slug: "vuln-app-v1",
  split: "valid",
  created_at: "2025-01-15T10:30:00Z",
  true_positives: [
    {
      tp_id: "weak-hash-algorithm",
      created_at: "2025-01-15T10:30:00Z",
      rationale: "MD5 is cryptographically broken and should not be used for password hashing.",
      occurrences: [
        {
          occurrence_id: "occ-md5-usage",
          note: "Direct MD5 usage for password hashing",
          locations: [{ file: "src/auth/login.py", start_line: 5, end_line: 7 }],
          critic_scopes_expected_to_recall: [["security", "cryptography"]],
          match_file_restriction: null,
        },
      ],
    },
    {
      tp_id: "sql-injection",
      created_at: "2025-01-15T10:30:00Z",
      rationale: "User input directly interpolated into SQL query without parameterization.",
      occurrences: [
        {
          occurrence_id: "occ-login-query",
          note: "String formatting in SQL query",
          locations: [{ file: "src/db/queries.py", start_line: 12, end_line: 15 }],
          critic_scopes_expected_to_recall: [["security", "injection"]],
          match_file_restriction: null,
        },
      ],
    },
  ],
  false_positives: [
    {
      fp_id: "hardcoded-expiry",
      created_at: "2025-01-15T10:30:00Z",
      rationale: "Session expiry of 86400 seconds is a reasonable default.",
      occurrences: [
        {
          occurrence_id: "occ-expiry-value",
          note: "Reasonable default, not a magic number",
          locations: [{ file: "src/auth/login.py", start_line: 19, end_line: 20 }],
          relevant_files: ["src/config/settings.py"],
          match_file_restriction: null,
        },
      ],
    },
  ],
};

export const snapshotClusters: ClustersListResponse = {
  clusters: [
    {
      cluster_id: "hashing-issues",
      rationale: "This issue concerns unsafe password hashing.",
      members: [
        {
          critique_run_id: "12345678-90ab-cdef-1234-567890abcdef",
          critique_issue_id: "weak-hash-algorithm",
          rationale: "The report identifies the use of MD5.",
          issue_rationale: "MD5 is not suitable for password hashing.",
        },
      ],
    },
  ],
};

export const fileTree: FileTreeResponse = {
  tree: [
    {
      path: "src",
      name: "src",
      is_dir: true,
      tp_count: 2,
      fp_count: 1,
      children: [
        {
          path: "src/auth",
          name: "auth",
          is_dir: true,
          tp_count: 1,
          fp_count: 1,
          children: [
            { path: "src/auth/login.py", name: "login.py", is_dir: false, tp_count: 1, fp_count: 1, children: null },
            {
              path: "src/auth/session.py",
              name: "session.py",
              is_dir: false,
              tp_count: 0,
              fp_count: 0,
              children: null,
            },
          ],
        },
        {
          path: "src/db",
          name: "db",
          is_dir: true,
          tp_count: 1,
          fp_count: 0,
          children: [
            { path: "src/db/queries.py", name: "queries.py", is_dir: false, tp_count: 1, fp_count: 0, children: null },
          ],
        },
      ],
    },
    { path: "README.md", name: "README.md", is_dir: false, tp_count: 0, fp_count: 0, children: null },
  ],
};
