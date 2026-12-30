/**
 * The Identity screens under their app routes, for suites that mount them without the app shell.
 * They call the services in `environmentScreenRoutes`.
 */
import type { JSX } from "react";
import { Route, useNavigate, useParams } from "react-router";

import { identityPath } from "../../references/paths";
import { IdentityPage } from "../identity_page";
import { IdentityList } from "../list";

function ListScreen(): JSX.Element {
  const navigate = useNavigate();
  return <IdentityList onOpen={(name) => void navigate(identityPath(name))} />;
}

function PageScreen(): JSX.Element {
  const name = useParams().name!;
  const navigate = useNavigate();
  const toList = () => void navigate("/identities");
  return <IdentityPage key={name} name={name} onBack={toList} onDeleted={toList} />;
}

/** Children of a suite's `<Routes>`. */
export const identityScreens: JSX.Element = (
  <>
    <Route path="/identities" element={<ListScreen />} />
    <Route path="/identities/:name" element={<PageScreen />} />
  </>
);
