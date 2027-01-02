/** The landing page: every Environment with its Sessions, the same listing the sidebar navigates, wide
 * enough to say each Session's harness, model and last activity. */
import { Button } from "@mantine/core";
import { newSessionPath } from "../references/paths";
import { IconPlus } from "../ui/icons";
import type { JSX } from "react";
import { Link } from "react-router";

import { SessionList } from "./session_list";
import { useDetailedSessionListing } from "./live";
import { PageTitleBar, TopbarActions, TopbarTitle } from "../shell/topbar";

export function Home(): JSX.Element {
  useDetailedSessionListing();
  return (
    <section aria-label="Environments and sessions">
      <TopbarTitle>
        <PageTitleBar name="Sessions" />
      </TopbarTitle>
      <TopbarActions>
        <Button component={Link} to={newSessionPath()} size="xs" leftSection={<IconPlus />}>
          New session
        </Button>
        <Button component={Link} to="/environments" size="xs" variant="light" leftSection={<IconPlus />}>
          New environment
        </Button>
      </TopbarActions>
      {/* The page is the route's whole content, so nothing stands in the way of a navigation. */}
      <SessionList detailed onNavigate={() => undefined} />
    </section>
  );
}
