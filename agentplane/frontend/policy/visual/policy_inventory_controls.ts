import { POLICY_SETS } from "../testing/policies";
import { identities, identityBindings } from "../../identities/testing/identities";
import { realisticPolicyGrants } from "../testing/realistic_policy_grants";

export function addRealisticPolicyGrants(): void {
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
export { mountApp } from "../../testing/visual_app";
export { bindEnvironmentIdentity } from "../../testing/environment_fixtures";
