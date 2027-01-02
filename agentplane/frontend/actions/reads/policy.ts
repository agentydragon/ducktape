import { PolicyService } from "../../../policy/api/policy_service_pb";
import { nativeRead, type NativeRead } from "../rpc";

const methods: typeof PolicyService.method = PolicyService.method;

export const listPolicySetNamesRead: NativeRead<typeof methods.listPolicySetNames> = nativeRead(
  methods.listPolicySetNames,
  {},
  () => "Names of all PolicySets"
);
export const getPolicySetRead: NativeRead<typeof methods.getPolicySet> = nativeRead(
  methods.getPolicySet,
  { name: true, createIdempotencyKey: false },
  ({ name }) => `Grants of PolicySet ${name}`
);
export const resolvePolicySetReferencesRead: NativeRead<typeof methods.resolvePolicySetReferences> = nativeRead(
  methods.resolvePolicySetReferences,
  { names: true },
  ({ names }) => `Record UIDs of ${names.join(", ")}`
);
export const getPolicyBindingRead: NativeRead<typeof methods.getPolicyBinding> = nativeRead(
  methods.getPolicyBinding,
  { name: true, createIdempotencyKey: false },
  ({ name }) => `PolicyBinding ${name}`
);
export const listPolicyBindingsRead: NativeRead<typeof methods.listPolicyBindings> = nativeRead(
  methods.listPolicyBindings,
  { identityUid: true, afterName: true, pageSize: true },
  ({ identityUid }) => `Unexpired PolicyBindings for Identity ${identityUid}`
);
export const getEgressCredentialRead: NativeRead<typeof methods.getEgressCredential> = nativeRead(
  methods.getEgressCredential,
  { name: true, createIdempotencyKey: false },
  ({ name }) => `Egress credential definition ${name}, without its secret value`
);
export const getIdentityRead: NativeRead<typeof methods.getIdentity> = nativeRead(
  methods.getIdentity,
  { name: true, uid: true },
  ({ name, uid }) => `Identity ${uid || name}`
);
