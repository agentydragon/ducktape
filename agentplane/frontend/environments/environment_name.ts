// Mirrors `IsValidEnvironmentName` (agentplane/controlplane/environments/client/reference/environment_name.go): a DNS label of at most 57 characters.
const ENVIRONMENT_NAME_PATTERN = /^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/;
const ENVIRONMENT_NAME_MAX_LENGTH = 57;

/** Why `name` would be refused, or null when it is acceptable. */
export function environmentNameError(name: string): string | null {
  if (name.length > ENVIRONMENT_NAME_MAX_LENGTH) return `At most ${ENVIRONMENT_NAME_MAX_LENGTH} characters`;
  if (!ENVIRONMENT_NAME_PATTERN.test(name))
    return "Lowercase letters, digits and hyphens only; start and end with a letter or digit";
  return null;
}

/** `base` plus the lowest available numeric suffix, shortened to stay a valid name. */
export function placeholderEnvironmentName(base: string, taken: ReadonlySet<string>): string {
  for (let suffix = 1; ; suffix++) {
    const tail = `-${suffix}`;
    const candidate = `${base.slice(0, ENVIRONMENT_NAME_MAX_LENGTH - tail.length).replace(/-+$/, "")}${tail}`;
    if (!taken.has(candidate)) return candidate;
  }
}
