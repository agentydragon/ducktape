package main

// requiredFile is a deployment's settings file with every setting that has no default.
const requiredFile = requiredHead + policyServiceFile + requiredTail

const databasePools = `read_database_pool: {max_open: 6, max_idle: 3}
fold_database_pool: {max_open: 4, max_idle: 2}
ingress_database_pool: {max_open: 12, max_idle: 6}
`

const requiredHead = databasePools + `rpc:
  listen_address: 0.0.0.0:8080
  tls: {cert_file: /test/history.crt, key_file: /test/history.key}
  spiffe:
    ca_file: /test/workload-ca.crt
`

const policyServiceFile = `policy_service:
  target: test-policy-controller:8443
  tls:
    ca_file: /test/workload-ca.crt
    server_uri: spiffe://agentplane/policy-controller
    cert_file: /test/history.crt
    key_file: /test/history.key
    client_uri: spiffe://agentplane/history-ingress
`

const backgroundMigrationsFile = `background_migrations: {lease: 60s, lock_timeout: 1s, batch_delay: 0s, pass_delay: 0s, poll: 1s, max_retained_wal_bytes: 1073741824, status_interval: 1s}
`

const followLimitsFile = "follow_limits: {entries: 7, settlements: 2, max_bytes: 64}\n"

const requiredTail = backgroundMigrationsFile + followLimitsFile + `ingress:
  writer_namespaces: [test-agentplane]
  commit_entry_limit: 512
  commit_byte_limit: 2097152
  frame_queue_limit: 8
`
