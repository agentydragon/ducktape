-- Print one JSON Patch for an active, unmanaged-by-GitOps IfNotPresent declaration.
-- Pass a single kubectl get -o json result as the psql variable declaration.
-- An empty result means skip. Never substitute a replacement UID by name.
BEGIN READ ONLY;
SET LOCAL statement_timeout = '5s';

WITH input AS (
    SELECT :'declaration'::json AS cr
), candidate AS (
    SELECT cr, cr #> '{spec,forProvider}' AS desired,
           p.object #> '{spec,policySetRefs}' AS refs,
           i.name AS subject_name, i.uid AS subject_uid
    FROM input
    JOIN policy_object p ON p.kind = 'PolicyBinding'
        AND p.uid::text = cr #>> '{status,atProvider,uid}'
        AND p.name = cr #>> '{metadata,name}'
        AND p.object #>> '{metadata,namespace}' = cr #>> '{metadata,namespace}'
    JOIN identity i ON i.uid = p.identity_uid AND i.deleted_at IS NULL
        AND i.uid::text = p.object #>> '{spec,subject,identity,uid}'
        AND i.name = p.object #>> '{spec,subject,identity,name}'
    WHERE cr->>'apiVersion' = 'agentplane.m.allegedly.works/v1alpha1'
      AND cr->>'kind' = 'PolicyBinding'
      AND cr #>> '{metadata,resourceVersion}' <> ''
      AND cr #> '{metadata,deletionTimestamp}' IS NULL
      AND cr #> '{metadata,ownerReferences}' IS NULL
      AND cr #> '{metadata,labels}' IS NULL
      AND cr #> '{spec,referencePolicies}' IS NULL
      AND (cr #> '{spec,managementPolicies}')::jsonb = '["*"]'::jsonb
      AND EXISTS (SELECT FROM json_array_elements(cr #> '{status,conditions}') c
                  WHERE c->>'type' = 'Synced' AND c->>'status' = 'True')
      AND NOT p.identity_owned
      AND EXISTS (SELECT FROM policy_create_key k WHERE k.kind = p.kind AND k.record_uid = p.uid
                  AND k.key = 'crossplane-provider-agentplane/' || (cr #>> '{metadata,uid}'))
      AND p.binding_expires_at > now()
      AND p.binding_expires_at = (cr #>> '{spec,forProvider,expiresAt}')::timestamptz
      AND i.uid <> '00000000-0000-0000-0000-000000000000'
)
SELECT json_build_array(
    json_build_object('op', 'test', 'path', '/metadata/uid', 'value', cr #>> '{metadata,uid}'),
    json_build_object('op', 'test', 'path', '/metadata/resourceVersion', 'value', cr #>> '{metadata,resourceVersion}'),
    json_build_object('op', 'replace', 'path', '/spec/forProvider/subject/identity',
                      'value', json_build_object('uid', subject_uid)),
    json_build_object('op', 'remove', 'path', '/spec/forProvider/policySets'),
    json_build_object('op', 'add', 'path', '/spec/forProvider/policySetRefs', 'value', pins)
)
FROM candidate
CROSS JOIN LATERAL (
    SELECT json_agg(json_build_object('uid', s.uid) ORDER BY pos) AS pins,
           json_agg(s.name ORDER BY pos) AS names
    FROM json_array_elements(refs) WITH ORDINALITY AS r(ref, pos)
    LEFT JOIN policy_object s ON s.kind = 'PolicySet'
        AND s.name = ref->>'name' AND s.uid::text = ref->>'uid'
        AND s.uid <> '00000000-0000-0000-0000-000000000000'
    HAVING count(*) > 0 AND count(*) = count(s.uid)
) verified
WHERE (desired->'policySets')::jsonb = names::jsonb
  AND desired->'policySetRefs' IS NULL AND desired->'policySetUids' IS NULL
  AND desired #>> '{subject,identity,name}' = subject_name
  AND coalesce(desired #>> '{subject,identity,uid}', subject_uid::text) = subject_uid::text;

COMMIT;
