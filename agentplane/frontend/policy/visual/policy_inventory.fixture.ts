import { POLICY_SETS } from "../testing/policies";
import { identities, identityBindings } from "../../identities/testing/identities";
import { realisticPolicyGrants } from "../testing/realistic_policy_grants";
import { mountApp } from "../../testing/visual_app";
import { bindEnvironmentIdentity } from "../../testing/environment_fixtures";

function addRealisticPolicyGrants(): void {
  const fixture = realisticPolicyGrants();
  POLICY_SETS.push(...fixture.sets);
  identities.push(fixture.identity);
  identityBindings.push(
    fixture.identityBinding,
    fixture.operatorBinding,
    fixture.environmentBinding,
    fixture.callerBinding
  );
}

declare global {
  interface Window {
    grants: {
      addRealisticPolicyGrants: typeof addRealisticPolicyGrants;
      mountApp: typeof mountApp;
      bindEnvironmentIdentity: typeof bindEnvironmentIdentity;
    };
  }
}
window.grants = { addRealisticPolicyGrants, mountApp, bindEnvironmentIdentity };
