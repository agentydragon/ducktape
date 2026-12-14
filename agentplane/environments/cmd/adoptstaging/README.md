# One-time staging Volume adoption

Use this temporary command once per legacy Environment in `agentplane-staging`.
It reserves independent Volumes against the existing Environment and pins
the original claims. It only reads Kubernetes. It does not copy data, provision
claims or run schema migrations.

1. Upgrade all replicas through migration 00012 and confirm the controller
   preserves independently attached claims on teardown. Freeze Environment
   writes, reconciliation and PVC changes for the cutover. Keep the freeze
   through verification: PostgreSQL cannot lock Kubernetes objects.
2. Use the staging Kubernetes context with PVC read access and supply
   `ENVIRONMENTS_DATABASE_URL` through the operator's secret environment.
   Build `//agentplane/environments/cmd/adoptstaging` and run the binary
   in the operator environment. Keep credentials out of build arguments.
3. Preview with `adoptstaging -environment NAME`. Compare the Environment
   UID and every PVC UID, layout, storage class and requested size against the
   staging inventory. Save the output. A missing, unbound, replaced, deleting
   or partially migrated claim requires investigation. Do not infer ownership
   from names.
4. Run `adoptstaging -environment NAME -apply DIGEST` with that preview's
   digest. The command locks the Environment, rechecks the live claims and
   commits the pins, reservations and references together. If the response
   is lost, check the reviewed Volume IDs and Environment references before
   retrying. An already migrated record will refuse another adoption.
5. Verify each reference and claim UID with GetVolume and the live inventory.
   The original labels remain on the claims. The upgraded controller skips
   them during teardown using the independent references. Do not downgrade
   to a controller that deletes claims solely by label. Enable
   `environment_service.independent_volume_defaults` for new Environments
   before resuming writes so reused names get fresh claims.

After checking every staging Environment, remove this directory and its
link from the service specification.
