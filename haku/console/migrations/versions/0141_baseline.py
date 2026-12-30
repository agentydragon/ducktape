"""Create the Haku console schema as of revision 0141.

A database already at 0141 applies nothing. Alembic rejects an older one: first bring it to 0141 with the last
commit that holds revisions 0138 to 0141.
"""

import sqlalchemy as sa
from alembic import op
from sqlalchemy.dialects import postgresql

revision: str = "0141"
down_revision: str | None = None
branch_labels: str | None = None
depends_on: str | None = None

_AGENT_STATUS = postgresql.ENUM(
    "draft", "active", "abandoned", "disabled", "deleted", name="agent_status", create_type=False
)
_CLIENT_REGISTRATION_KIND = postgresql.ENUM(
    "oauth_proxy_unclassified", "dcr", "cimd", "preregistered", name="client_registration_kind", create_type=False
)
_CREDENTIAL_BINDING_STATUS = postgresql.ENUM(
    "issuing", "issued", "active", "revoked", "expired", "failed", name="credential_binding_status", create_type=False
)
_CREDENTIAL_KIND = postgresql.ENUM("oauth", "static", name="credential_kind", create_type=False)
_ENROLLMENT_PHASE = postgresql.ENUM(
    "awaiting_browser",
    "awaiting_approval",
    "allowed",
    "exchanging",
    "completed",
    "denied",
    "expired",
    "failed",
    name="enrollment_phase",
    create_type=False,
)
_OPERATOR_STATUS = postgresql.ENUM("active", "disabled", name="operator_status", create_type=False)

# A display name must hold at least one character that is neither a control character nor whitespace, including
# the Unicode spaces that `[:space:]` leaves out.
_VISIBLE_CHARACTER = "[^[:space:][:cntrl:]\xa0\u1680\u2000-\u200a\u2028\u2029\u202f\u205f\u3000\ufeff]"


def upgrade() -> None:
    for enum in (
        _AGENT_STATUS,
        _CLIENT_REGISTRATION_KIND,
        _CREDENTIAL_BINDING_STATUS,
        _CREDENTIAL_KIND,
        _ENROLLMENT_PHASE,
        _OPERATOR_STATUS,
    ):
        enum.create(op.get_bind(), checkfirst=False)
    # Table order follows the foreign keys; the one cycle is closed after `agent_name_reservations`.
    _create_operator_tables()
    _create_client_software()
    _create_agents()
    _create_credentials()
    _create_enrollment()
    _create_agent_names()
    _create_authorization_grants()
    _create_operator_functions()
    _create_client_software_functions()
    _create_agent_functions()
    _create_credential_functions()
    _create_enrollment_functions()
    _create_agent_name_functions()
    _create_grant_functions()
    _create_triggers()


def downgrade() -> None:
    raise RuntimeError("0141 is the forward-only Haku console baseline")


def _uuid(name: str, *args: sa.ForeignKey, nullable: bool = False, primary_key: bool = False) -> sa.Column[str]:
    return sa.Column(name, postgresql.UUID, *args, nullable=nullable, primary_key=primary_key)


def _text(name: str, *, nullable: bool = False) -> sa.Column[str]:
    return sa.Column(name, sa.Text, nullable=nullable)


def _timestamptz(name: str, *, nullable: bool = False) -> sa.Column[sa.DateTime]:
    return sa.Column(name, sa.DateTime(timezone=True), nullable=nullable)


def _restrict(target: str) -> sa.ForeignKey:
    return sa.ForeignKey(target, ondelete="RESTRICT")


def _check(name: str, condition: str) -> sa.CheckConstraint:
    return sa.CheckConstraint(condition, name=name)


def _nonempty(name: str, column: str) -> sa.CheckConstraint:
    return _check(name, f"btrim({column}) <> ''")


def _deferred_fk(name: str, columns: list[str], targets: list[str]) -> sa.ForeignKeyConstraint:
    return sa.ForeignKeyConstraint(columns, targets, name=name, deferrable=True, initially="DEFERRED")


def _create_operator_tables() -> None:
    op.create_table(
        "operators",
        _uuid("operator_id", primary_key=True),
        sa.Column("status", _OPERATOR_STATUS, nullable=False),
        _timestamptz("created_at"),
        _timestamptz("updated_at"),
    )
    op.create_table(
        "identity_anchors",
        _uuid("anchor_id", primary_key=True),
        _uuid("operator_id", _restrict("operators.operator_id")),
        _text("trust_domain"),
        _text("stable_external_user_key"),
        _timestamptz("created_at"),
        _timestamptz("updated_at"),
        _nonempty("ck_identity_anchors_external_key_nonempty", "stable_external_user_key"),
        _nonempty("ck_identity_anchors_trust_domain_nonempty", "trust_domain"),
        sa.UniqueConstraint(
            "trust_domain", "stable_external_user_key", name="uq_identity_anchors_trust_domain_external_key"
        ),
    )
    op.create_index("idx_identity_anchors_operator_id", "identity_anchors", ["operator_id"])
    op.create_table(
        "oidc_identities",
        _uuid("identity_id", primary_key=True),
        _uuid("anchor_id", _restrict("identity_anchors.anchor_id")),
        _text("issuer"),
        _text("subject"),
        _timestamptz("first_seen_at"),
        _timestamptz("last_seen_at"),
        _nonempty("ck_oidc_identities_issuer_nonempty", "issuer"),
        _nonempty("ck_oidc_identities_subject_nonempty", "subject"),
        sa.UniqueConstraint("issuer", "subject", name="uq_oidc_identities_issuer_subject"),
    )
    op.create_index("idx_oidc_identities_anchor_id", "oidc_identities", ["anchor_id"])
    op.create_table(
        "operator_login_flows",
        sa.Column("state", sa.Text, primary_key=True),
        _text("browser_binding"),
        _text("return_to", nullable=True),
        sa.Column("data", postgresql.JSONB, nullable=False),
        _timestamptz("created_at"),
        _timestamptz("expires_at"),
        _nonempty("ck_operator_login_flows_browser_binding_nonempty", "browser_binding"),
    )
    op.create_index("idx_operator_login_flows_expires_at", "operator_login_flows", ["expires_at"])


def _create_client_software() -> None:
    op.create_table(
        "client_software",
        _uuid("client_software_id", primary_key=True),
        sa.Column("registration_kind", _CLIENT_REGISTRATION_KIND, nullable=False),
        _text("oauth_client_id"),
        sa.Column("validated_redirect_uris", postgresql.ARRAY(sa.Text), nullable=False),
        sa.Column("metadata_hash", sa.LargeBinary, nullable=False),
        _text("observed_name", nullable=True),
        _text("observed_icon_uri", nullable=True),
        _timestamptz("created_at"),
        _timestamptz("updated_at"),
        _check("ck_client_software_metadata_hash_nonempty", "octet_length(metadata_hash) > 0"),
        _nonempty("ck_client_software_oauth_client_id_nonempty", "oauth_client_id"),
        _check(
            "ck_client_software_validated_redirect_uris_no_null",
            "array_position(validated_redirect_uris, NULL) IS NULL",
        ),
        _check("ck_client_software_validated_redirect_uris_nonempty", "cardinality(validated_redirect_uris) > 0"),
        sa.UniqueConstraint("client_software_id", "oauth_client_id", name="uq_client_software_id_oauth_client_id"),
        sa.UniqueConstraint("oauth_client_id", name="uq_client_software_oauth_client_id"),
    )


def _create_agents() -> None:
    op.create_table(
        "agents",
        _uuid("agent_id", primary_key=True),
        _uuid("owner_operator_id", _restrict("operators.operator_id")),
        _uuid("current_name_reservation_id"),
        sa.Column("status", _AGENT_STATUS, nullable=False),
        _timestamptz("created_at"),
        _timestamptz("updated_at"),
        _timestamptz("activated_at", nullable=True),
        _timestamptz("last_seen_at", nullable=True),
        _text("access_profile_id", nullable=True),
        _check("ck_agents_access_profile_id_nonempty", "access_profile_id IS NULL OR btrim(access_profile_id) <> ''"),
        _check(
            "ck_agents_status_shape",
            """
            status = 'draft' AND activated_at IS NULL
            OR status = 'abandoned' AND activated_at IS NULL
            OR status IN ('active', 'disabled', 'deleted') AND activated_at IS NOT NULL
            """,
        ),
    )
    op.create_index("idx_agents_owner_operator_id", "agents", ["owner_operator_id"])


def _create_credentials() -> None:
    op.create_table(
        "credential_bindings",
        _uuid("binding_id", primary_key=True),
        _uuid("agent_id", _restrict("agents.agent_id")),
        sa.Column("kind", _CREDENTIAL_KIND, nullable=False),
        sa.Column("status", _CREDENTIAL_BINDING_STATUS, nullable=False),
        sa.Column("generation", sa.BigInteger, nullable=False),
        _uuid("supersedes_binding_id", nullable=True),
        _timestamptz("created_at"),
        _timestamptz("updated_at"),
        _timestamptz("issued_at", nullable=True),
        _timestamptz("activated_at", nullable=True),
        _timestamptz("ended_at", nullable=True),
        _text("end_reason", nullable=True),
        _check("ck_credential_bindings_generation_positive", "generation > 0"),
        _check(
            "ck_credential_bindings_status_shape",
            """
            status = 'issuing' AND issued_at IS NULL AND activated_at IS NULL AND ended_at IS NULL AND end_reason IS NULL
            OR status = 'issued'
                AND issued_at IS NOT NULL AND activated_at IS NULL AND ended_at IS NULL AND end_reason IS NULL
            OR status = 'active'
                AND issued_at IS NOT NULL AND activated_at IS NOT NULL AND ended_at IS NULL AND end_reason IS NULL
            OR status IN ('revoked', 'expired', 'failed')
                AND ended_at IS NOT NULL AND end_reason IS NOT NULL AND btrim(end_reason) <> ''
            """,
        ),
        _check(
            "ck_credential_bindings_timestamp_order",
            """
            (issued_at IS NULL OR issued_at >= created_at)
            AND (activated_at IS NULL OR issued_at IS NOT NULL AND activated_at >= issued_at)
            AND (ended_at IS NULL OR ended_at >= coalesce(activated_at, issued_at, created_at))
            """,
        ),
        sa.UniqueConstraint("agent_id", "binding_id", name="uq_credential_bindings_agent_binding"),
        sa.UniqueConstraint("agent_id", "generation", name="uq_credential_bindings_agent_generation"),
        _deferred_fk(
            "fk_credential_bindings_same_agent_predecessor",
            ["agent_id", "supersedes_binding_id"],
            ["credential_bindings.agent_id", "credential_bindings.binding_id"],
        ),
    )
    op.create_index("idx_credential_bindings_agent_id", "credential_bindings", ["agent_id"])
    op.create_index(
        "uq_credential_bindings_one_active_per_agent",
        "credential_bindings",
        ["agent_id"],
        unique=True,
        postgresql_where=sa.text("status = 'active'"),
    )
    op.create_table(
        "static_credentials",
        _uuid("binding_id", primary_key=True),
        _text("secret_reference"),
        sa.Column("credential_fingerprint", sa.LargeBinary, nullable=False),
        _timestamptz("created_at"),
        _check("ck_static_credentials_fingerprint_nonempty", "octet_length(credential_fingerprint) > 0"),
        _nonempty("ck_static_credentials_secret_reference_nonempty", "secret_reference"),
        sa.UniqueConstraint("credential_fingerprint", name="uq_static_credentials_fingerprint"),
        _deferred_fk("fk_static_credentials_binding", ["binding_id"], ["credential_bindings.binding_id"]),
    )


def _create_enrollment() -> None:
    op.create_table(
        "enrollment_interactions",
        _uuid("interaction_id", primary_key=True),
        _uuid("client_software_id"),
        _text("client_id"),
        _text("redirect_uri"),
        _text("code_challenge"),
        sa.Column("requested_scopes", postgresql.ARRAY(sa.Text), nullable=False),
        sa.Column("presentation_snapshot", postgresql.JSONB, nullable=False),
        _text("upstream_authorization_url"),
        sa.Column("phase", _ENROLLMENT_PHASE, nullable=False),
        _timestamptz("expires_at"),
        _timestamptz("correlation_release_after"),
        sa.Column("browser_nonce_digest", sa.LargeBinary),
        _uuid("browser_identity_id", _restrict("oidc_identities.identity_id"), nullable=True),
        sa.Column("browser_binding_digest", sa.LargeBinary),
        sa.Column("decision_digest", sa.LargeBinary),
        _uuid("reconnect_agent_id", nullable=True),
        _uuid("reconnect_predecessor_binding_id", nullable=True),
        _text("closure_reason", nullable=True),
        _timestamptz("created_at"),
        _timestamptz("updated_at"),
        _timestamptz("closed_at", nullable=True),
        _text("access_profile_id", nullable=True),
        _check(
            "ck_enrollment_interactions_access_profile_id_nonempty",
            "access_profile_id IS NULL OR btrim(access_profile_id) <> ''",
        ),
        _check(
            "ck_enrollment_interactions_browser_binding_shape",
            "browser_binding_digest IS NULL OR browser_identity_id IS NOT NULL",
        ),
        _nonempty("ck_enrollment_interactions_client_id_nonempty", "client_id"),
        _nonempty("ck_enrollment_interactions_code_challenge_nonempty", "code_challenge"),
        _check("ck_enrollment_interactions_correlation_outlives_interaction", "correlation_release_after > expires_at"),
        _check(
            "ck_enrollment_interactions_phase_shape",
            """
            phase = 'awaiting_browser'
                AND browser_nonce_digest IS NOT NULL AND browser_identity_id IS NULL AND decision_digest IS NULL
                AND reconnect_agent_id IS NULL AND closed_at IS NULL AND closure_reason IS NULL
            OR phase = 'awaiting_approval'
                AND browser_nonce_digest IS NULL AND browser_identity_id IS NOT NULL
                AND browser_binding_digest IS NOT NULL AND decision_digest IS NULL
                AND reconnect_agent_id IS NULL AND closed_at IS NULL AND closure_reason IS NULL
            OR phase IN ('allowed', 'exchanging')
                AND browser_nonce_digest IS NULL AND browser_identity_id IS NOT NULL
                AND browser_binding_digest IS NOT NULL AND decision_digest IS NOT NULL
                AND closed_at IS NULL AND closure_reason IS NULL
            OR phase = 'completed'
                AND browser_nonce_digest IS NULL AND browser_identity_id IS NOT NULL
                AND browser_binding_digest IS NULL AND decision_digest IS NOT NULL
                AND closed_at IS NOT NULL AND closure_reason IS NOT NULL AND btrim(closure_reason) <> ''
            OR phase = 'denied'
                AND browser_nonce_digest IS NULL AND browser_identity_id IS NOT NULL
                AND browser_binding_digest IS NULL AND decision_digest IS NOT NULL AND reconnect_agent_id IS NULL
                AND closed_at IS NOT NULL AND closure_reason IS NOT NULL AND btrim(closure_reason) <> ''
            OR phase IN ('expired', 'failed')
                AND browser_nonce_digest IS NULL AND browser_binding_digest IS NULL
                AND closed_at IS NOT NULL AND closure_reason IS NOT NULL AND btrim(closure_reason) <> ''
            """,
        ),
        _check(
            "ck_enrollment_interactions_reconnect_shape",
            "(reconnect_agent_id IS NULL) = (reconnect_predecessor_binding_id IS NULL)",
        ),
        _nonempty("ck_enrollment_interactions_redirect_uri_nonempty", "redirect_uri"),
        _check("ck_enrollment_interactions_requested_scopes_no_null", "array_position(requested_scopes, NULL) IS NULL"),
        _nonempty("ck_enrollment_interactions_upstream_url_nonempty", "upstream_authorization_url"),
        sa.UniqueConstraint(
            "interaction_id",
            "client_id",
            "redirect_uri",
            "code_challenge",
            "correlation_release_after",
            name="uq_enrollment_interactions_correlation_component",
        ),
        sa.ForeignKeyConstraint(
            ["client_software_id", "client_id"],
            ["client_software.client_software_id", "client_software.oauth_client_id"],
            name="fk_enrollment_interactions_exact_client_software",
            ondelete="RESTRICT",
        ),
        _deferred_fk(
            "fk_enrollment_interactions_reconnect_predecessor",
            ["reconnect_agent_id", "reconnect_predecessor_binding_id"],
            ["credential_bindings.agent_id", "credential_bindings.binding_id"],
        ),
    )
    op.create_index("idx_enrollment_interactions_client_software_id", "enrollment_interactions", ["client_software_id"])
    op.create_index("idx_enrollment_interactions_phase_expires_at", "enrollment_interactions", ["phase", "expires_at"])
    op.create_table(
        "enrollment_correlation_reservations",
        _uuid("interaction_id", primary_key=True),
        _text("client_id"),
        _text("redirect_uri"),
        _text("code_challenge"),
        _timestamptz("release_after"),
        sa.UniqueConstraint(
            "client_id", "redirect_uri", "code_challenge", name="uq_enrollment_correlation_reservations_tuple"
        ),
        sa.ForeignKeyConstraint(
            ["interaction_id", "client_id", "redirect_uri", "code_challenge", "release_after"],
            [
                f"enrollment_interactions.{column}"
                for column in (
                    "interaction_id",
                    "client_id",
                    "redirect_uri",
                    "code_challenge",
                    "correlation_release_after",
                )
            ],
            name="fk_enrollment_correlation_reservations_exact_interaction",
            ondelete="CASCADE",
        ),
    )


def _create_agent_names() -> None:
    op.create_table(
        "agent_name_reservations",
        _uuid("reservation_id", primary_key=True),
        _text("display_name"),
        _text("display_name_key"),
        _uuid("originating_interaction_id", _restrict("enrollment_interactions.interaction_id"), nullable=True),
        _uuid("pending_interaction_id", _restrict("enrollment_interactions.interaction_id"), nullable=True),
        _uuid("agent_id", nullable=True),
        _timestamptz("created_at"),
        _timestamptz("activated_at", nullable=True),
        _check("ck_agent_name_reservations_activation_shape", "(agent_id IS NULL) = (activated_at IS NULL)"),
        _check("ck_agent_name_reservations_display_name_length", "char_length(display_name) <= 80"),
        _check("ck_agent_name_reservations_display_name_nonempty", f"display_name ~ '{_VISIBLE_CHARACTER}'"),
        _check("ck_agent_name_reservations_exactly_one_owner", "num_nonnulls(pending_interaction_id, agent_id) = 1"),
        _check("ck_agent_name_reservations_key_nonempty", f"display_name_key ~ '{_VISIBLE_CHARACTER}'"),
        _check(
            "ck_agent_name_reservations_pending_origin",
            "pending_interaction_id IS NULL OR originating_interaction_id = pending_interaction_id",
        ),
        sa.UniqueConstraint("agent_id", "reservation_id", name="uq_agent_name_reservations_agent_reservation"),
        sa.UniqueConstraint("display_name_key", name="uq_agent_name_reservations_display_name_key"),
        sa.UniqueConstraint("pending_interaction_id", name="uq_agent_name_reservations_pending_interaction"),
        _deferred_fk("fk_agent_name_reservations_agent", ["agent_id"], ["agents.agent_id"]),
    )
    op.create_index("idx_agent_name_reservations_agent_id", "agent_name_reservations", ["agent_id"])
    op.create_foreign_key(
        "fk_agents_owned_current_name",
        "agents",
        "agent_name_reservations",
        ["agent_id", "current_name_reservation_id"],
        ["agent_id", "reservation_id"],
        deferrable=True,
        initially="DEFERRED",
    )


def _create_authorization_grants() -> None:
    op.create_table(
        "authorization_grants",
        _uuid("grant_id", primary_key=True),
        _uuid("binding_id"),
        _uuid("authorizing_identity_id", _restrict("oidc_identities.identity_id")),
        _uuid("client_software_id", _restrict("client_software.client_software_id")),
        _uuid("enrollment_interaction_id", _restrict("enrollment_interactions.interaction_id")),
        sa.Column("allowed_scopes", postgresql.ARRAY(sa.Text), nullable=False),
        _text("initial_access_jti", nullable=True),
        _text("initial_refresh_jti", nullable=True),
        _timestamptz("token_family_persisted_at", nullable=True),
        _timestamptz("created_at"),
        _check("ck_authorization_grants_allowed_scopes_no_null", "array_position(allowed_scopes, NULL) IS NULL"),
        _check(
            "ck_authorization_grants_token_family_evidence_shape",
            """
            token_family_persisted_at IS NULL AND initial_access_jti IS NULL AND initial_refresh_jti IS NULL
            OR token_family_persisted_at IS NOT NULL AND initial_access_jti IS NOT NULL
                AND btrim(initial_access_jti) <> ''
                AND (initial_refresh_jti IS NULL OR btrim(initial_refresh_jti) <> '')
            """,
        ),
        sa.UniqueConstraint("binding_id", name="uq_authorization_grants_binding_id"),
        sa.UniqueConstraint("enrollment_interaction_id", name="uq_authorization_grants_enrollment_interaction_id"),
        _deferred_fk("fk_authorization_grants_binding", ["binding_id"], ["credential_bindings.binding_id"]),
    )
    op.create_index(
        "idx_authorization_grants_authorizing_identity_id", "authorization_grants", ["authorizing_identity_id"]
    )
    op.create_index("idx_authorization_grants_client_software_id", "authorization_grants", ["client_software_id"])


def _create_operator_functions() -> None:
    op.execute(r"""
CREATE FUNCTION identity_anchor_immutable() RETURNS trigger LANGUAGE plpgsql AS $$
        BEGIN
            IF ROW(NEW.anchor_id, NEW.operator_id, NEW.trust_domain,
                   NEW.stable_external_user_key, NEW.created_at)
               IS DISTINCT FROM
               ROW(OLD.anchor_id, OLD.operator_id, OLD.trust_domain,
                   OLD.stable_external_user_key, OLD.created_at) THEN
                RAISE EXCEPTION 'IdentityAnchor identity and Operator link are immutable'
                    USING ERRCODE = '23514';
            END IF;
            RETURN NEW;
        END;
        $$
    """)

    op.execute(r"""
CREATE FUNCTION oidc_identity_immutable() RETURNS trigger LANGUAGE plpgsql AS $$
        BEGIN
            IF ROW(NEW.identity_id, NEW.anchor_id, NEW.issuer, NEW.subject, NEW.first_seen_at)
               IS DISTINCT FROM
               ROW(OLD.identity_id, OLD.anchor_id, OLD.issuer, OLD.subject, OLD.first_seen_at) THEN
                RAISE EXCEPTION 'OidcIdentity provenance and IdentityAnchor link are immutable'
                    USING ERRCODE = '23514';
            END IF;
            RETURN NEW;
        END;
        $$
    """)


def _create_client_software_functions() -> None:
    op.execute(r"""
CREATE FUNCTION client_software_invariants() RETURNS trigger LANGUAGE plpgsql AS $$
        DECLARE
            redirect_uri TEXT;
        BEGIN
            FOREACH redirect_uri IN ARRAY NEW.validated_redirect_uris LOOP
                IF btrim(redirect_uri) = '' THEN
                    RAISE EXCEPTION 'validated redirect URIs must be non-empty'
                        USING ERRCODE = '23514';
                END IF;
            END LOOP;
            IF cardinality(NEW.validated_redirect_uris) <>
               (SELECT count(DISTINCT item) FROM unnest(NEW.validated_redirect_uris) AS item) THEN
                RAISE EXCEPTION 'validated redirect URIs must not contain duplicates'
                    USING ERRCODE = '23514';
            END IF;
            IF TG_OP = 'UPDATE' AND
               ROW(NEW.client_software_id, NEW.registration_kind, NEW.oauth_client_id, NEW.created_at)
               IS DISTINCT FROM
               ROW(OLD.client_software_id, OLD.registration_kind, OLD.oauth_client_id, OLD.created_at) THEN
                RAISE EXCEPTION 'ClientSoftware registration identity is immutable'
                    USING ERRCODE = '23514';
            END IF;
            RETURN NEW;
        END;
        $$
    """)


def _create_agent_functions() -> None:
    op.execute(r"""
CREATE FUNCTION agent_invariants() RETURNS trigger LANGUAGE plpgsql AS $$
        BEGIN
            IF TG_OP = 'DELETE' THEN
                IF OLD.status <> 'draft' THEN
                    RAISE EXCEPTION 'activated Agent records are tombstoned, not deleted'
                        USING ERRCODE = '23514';
                END IF;
                RETURN OLD;
            END IF;
            IF TG_OP = 'UPDATE' THEN
                IF ROW(NEW.agent_id, NEW.owner_operator_id, NEW.created_at)
                   IS DISTINCT FROM ROW(OLD.agent_id, OLD.owner_operator_id, OLD.created_at) THEN
                    RAISE EXCEPTION 'Agent identity and owner are immutable'
                        USING ERRCODE = '23514';
                END IF;
                IF OLD.activated_at IS NOT NULL
                   AND NEW.activated_at IS DISTINCT FROM OLD.activated_at THEN
                    RAISE EXCEPTION 'Agent activation evidence is immutable'
                        USING ERRCODE = '23514';
                END IF;
                IF OLD.last_seen_at IS NOT NULL
                   AND (NEW.last_seen_at IS NULL OR NEW.last_seen_at < OLD.last_seen_at) THEN
                    RAISE EXCEPTION 'Agent last-seen evidence is monotonic'
                        USING ERRCODE = '23514';
                END IF;
                IF NEW.status <> OLD.status AND NOT (
                    (OLD.status = 'draft' AND NEW.status = 'active')
                    OR (OLD.status = 'draft' AND NEW.status = 'abandoned')
                    OR (OLD.status = 'active' AND NEW.status IN ('disabled', 'deleted'))
                    OR (OLD.status = 'disabled' AND NEW.status = 'deleted')
                    OR (
                        OLD.status = 'disabled' AND NEW.status = 'active'
                        AND EXISTS (
                            SELECT 1 FROM credential_bindings
                            WHERE agent_id = NEW.agent_id
                              AND kind = 'static'
                              AND status = 'active'
                        )
                        AND NOT EXISTS (
                            SELECT 1 FROM credential_bindings
                            WHERE agent_id = NEW.agent_id AND kind <> 'static'
                        )
                    )
                ) THEN
                    RAISE EXCEPTION 'illegal Agent status transition: % -> %',
                        OLD.status, NEW.status USING ERRCODE = '23514';
                END IF;
            END IF;
            RETURN NEW;
        END;
        $$
    """)

    op.execute(r"""
CREATE FUNCTION check_agent_active_bindings() RETURNS trigger LANGUAGE plpgsql AS $$
        DECLARE
            active_binding UUID;
        BEGIN
            IF TG_OP = 'DELETE' THEN
                RETURN OLD;
            END IF;
            IF NEW.status <> 'active' THEN
                SELECT binding_id INTO active_binding
                FROM credential_bindings
                WHERE agent_id = NEW.agent_id AND status = 'active'
                LIMIT 1;
                IF active_binding IS NOT NULL THEN
                    RAISE EXCEPTION 'non-active Agent cannot retain an active binding'
                        USING ERRCODE = '23514';
                END IF;
            END IF;
            IF NEW.status = 'abandoned' AND (
                EXISTS (
                    SELECT 1 FROM credential_bindings
                    WHERE agent_id = NEW.agent_id
                      AND status NOT IN ('revoked', 'expired', 'failed')
                )
                OR NOT EXISTS (
                    SELECT 1 FROM credential_bindings
                    WHERE agent_id = NEW.agent_id
                      AND status IN ('revoked', 'expired', 'failed')
                )
            ) THEN
                RAISE EXCEPTION 'abandoned Agent requires terminal bindings and no live binding'
                    USING ERRCODE = '23514';
            END IF;
            IF TG_OP = 'UPDATE' AND OLD.status = 'draft' AND NEW.status = 'active'
               AND NOT EXISTS (
                   SELECT 1 FROM credential_bindings
                   WHERE agent_id = NEW.agent_id AND status = 'active'
               ) THEN
                RAISE EXCEPTION 'first verified use must activate Agent and binding atomically'
                    USING ERRCODE = '23514';
            END IF;
            RETURN NEW;
        END;
        $$
    """)


def _create_credential_functions() -> None:
    op.execute(r"""
CREATE FUNCTION credential_binding_invariants() RETURNS trigger LANGUAGE plpgsql AS $$
        DECLARE
            predecessor_agent_id UUID;
            predecessor_kind TEXT;
            predecessor_generation BIGINT;
        BEGIN
            PERFORM 1 FROM agents WHERE agent_id = NEW.agent_id FOR UPDATE;
            IF NEW.supersedes_binding_id IS NOT NULL THEN
                SELECT agent_id, kind::TEXT, generation
                INTO predecessor_agent_id, predecessor_kind, predecessor_generation
                FROM credential_bindings
                WHERE binding_id = NEW.supersedes_binding_id;
                IF NOT FOUND
                   OR predecessor_agent_id <> NEW.agent_id
                   OR predecessor_kind <> NEW.kind::TEXT
                   OR predecessor_generation >= NEW.generation THEN
                    RAISE EXCEPTION 'binding predecessor must be an older binding of the same Agent and kind'
                        USING ERRCODE = '23514';
                END IF;
            END IF;

            IF TG_OP = 'UPDATE' THEN
                IF ROW(NEW.binding_id, NEW.agent_id, NEW.kind, NEW.generation,
                       NEW.supersedes_binding_id, NEW.created_at)
                   IS DISTINCT FROM
                   ROW(OLD.binding_id, OLD.agent_id, OLD.kind, OLD.generation,
                       OLD.supersedes_binding_id, OLD.created_at) THEN
                    RAISE EXCEPTION 'CredentialBinding identity and lineage are immutable'
                        USING ERRCODE = '23514';
                END IF;
                IF NEW.status <> OLD.status AND NOT (
                    (OLD.status = 'issuing' AND NEW.status IN ('issued', 'expired', 'failed'))
                    OR (OLD.status = 'issued' AND NEW.status IN ('active', 'revoked', 'expired', 'failed'))
                    OR (OLD.status = 'active' AND NEW.status IN ('revoked', 'expired'))
                ) THEN
                    RAISE EXCEPTION 'illegal CredentialBinding status transition: % -> %',
                        OLD.status, NEW.status USING ERRCODE = '23514';
                END IF;
                IF OLD.issued_at IS NOT NULL
                   AND NEW.issued_at IS DISTINCT FROM OLD.issued_at THEN
                    RAISE EXCEPTION 'binding issuance evidence is immutable'
                        USING ERRCODE = '23514';
                END IF;
                IF OLD.activated_at IS NOT NULL
                   AND NEW.activated_at IS DISTINCT FROM OLD.activated_at THEN
                    RAISE EXCEPTION 'binding activation evidence is immutable'
                        USING ERRCODE = '23514';
                END IF;
                IF OLD.ended_at IS NOT NULL
                   AND ROW(NEW.ended_at, NEW.end_reason)
                       IS DISTINCT FROM ROW(OLD.ended_at, OLD.end_reason) THEN
                    RAISE EXCEPTION 'binding terminal evidence is immutable'
                        USING ERRCODE = '23514';
                END IF;
            END IF;
            RETURN NEW;
        END;
        $$
    """)

    op.execute(r"""
CREATE FUNCTION static_credential_immutable() RETURNS trigger LANGUAGE plpgsql AS $$
        BEGIN
            RAISE EXCEPTION 'StaticCredential rows are immutable; rotate the binding instead'
                USING ERRCODE = '23514';
        END;
        $$
    """)

    op.execute(r"""
CREATE FUNCTION assert_binding_activation(target_binding_id uuid) RETURNS void LANGUAGE plpgsql AS $$
        DECLARE
            binding_agent UUID;
            binding_status TEXT;
            binding_generation BIGINT;
            binding_predecessor UUID;
            agent_status TEXT;
            maximum_generation BIGINT;
            predecessor_status TEXT;
        BEGIN
            SELECT binding.agent_id, binding.status::TEXT, binding.generation,
                   binding.supersedes_binding_id, agent.status::TEXT
            INTO binding_agent, binding_status, binding_generation,
                 binding_predecessor, agent_status
            FROM credential_bindings AS binding
            JOIN agents AS agent ON agent.agent_id = binding.agent_id
            WHERE binding.binding_id = target_binding_id;
            IF NOT FOUND OR binding_status <> 'active' THEN
                RETURN;
            END IF;
            IF agent_status <> 'active' THEN
                RAISE EXCEPTION 'only an active Agent may own an active binding'
                    USING ERRCODE = '23514';
            END IF;
            SELECT max(generation) INTO maximum_generation
            FROM credential_bindings WHERE agent_id = binding_agent;
            IF binding_generation <> maximum_generation THEN
                RAISE EXCEPTION 'a stale binding generation cannot become active'
                    USING ERRCODE = '23514';
            END IF;
            IF binding_predecessor IS NULL THEN
                IF binding_generation <> 1 THEN
                    RAISE EXCEPTION 'an initial active binding must be generation one'
                        USING ERRCODE = '23514';
                END IF;
            ELSE
                SELECT status::TEXT INTO predecessor_status
                FROM credential_bindings WHERE binding_id = binding_predecessor;
                IF predecessor_status NOT IN ('revoked', 'expired', 'failed') THEN
                    RAISE EXCEPTION 'replacement activation must terminally close its predecessor'
                        USING ERRCODE = '23514';
                END IF;
            END IF;
        END;
        $$
    """)

    op.execute(r"""
CREATE FUNCTION check_binding_activation() RETURNS trigger LANGUAGE plpgsql AS $$
        BEGIN
            IF TG_OP = 'DELETE' THEN
                RETURN OLD;
            END IF;
            PERFORM assert_binding_activation(NEW.binding_id);
            RETURN NEW;
        END;
        $$
    """)

    op.execute(r"""
CREATE FUNCTION assert_binding_subtype(target_binding_id uuid) RETURNS void LANGUAGE plpgsql AS $$
        DECLARE
            binding_kind TEXT;
            grant_count BIGINT;
            static_count BIGINT;
        BEGIN
            SELECT kind::TEXT INTO binding_kind
            FROM credential_bindings WHERE binding_id = target_binding_id;
            IF NOT FOUND THEN
                RETURN;
            END IF;
            SELECT count(*) INTO grant_count
            FROM authorization_grants WHERE binding_id = target_binding_id;
            SELECT count(*) INTO static_count
            FROM static_credentials WHERE binding_id = target_binding_id;
            IF (binding_kind = 'oauth' AND (grant_count <> 1 OR static_count <> 0))
               OR (binding_kind = 'static' AND (grant_count <> 0 OR static_count <> 1)) THEN
                RAISE EXCEPTION 'CredentialBinding must own exactly its enum-selected subtype'
                    USING ERRCODE = '23514';
            END IF;
        END;
        $$
    """)

    op.execute(r"""
CREATE FUNCTION check_subtype_from_binding() RETURNS trigger LANGUAGE plpgsql AS $$
        BEGIN
            IF TG_OP = 'DELETE' THEN
                PERFORM assert_binding_subtype(OLD.binding_id);
                RETURN OLD;
            END IF;
            PERFORM assert_binding_subtype(NEW.binding_id);
            RETURN NEW;
        END;
        $$
    """)

    op.execute(r"""
CREATE FUNCTION check_subtype_from_grant() RETURNS trigger LANGUAGE plpgsql AS $$
        BEGIN
            IF TG_OP = 'DELETE' THEN
                PERFORM assert_binding_subtype(OLD.binding_id);
                RETURN OLD;
            END IF;
            PERFORM assert_binding_subtype(NEW.binding_id);
            RETURN NEW;
        END;
        $$
    """)

    op.execute(r"""
CREATE FUNCTION check_subtype_from_static() RETURNS trigger LANGUAGE plpgsql AS $$
        BEGIN
            IF TG_OP = 'DELETE' THEN
                PERFORM assert_binding_subtype(OLD.binding_id);
                RETURN OLD;
            END IF;
            PERFORM assert_binding_subtype(NEW.binding_id);
            RETURN NEW;
        END;
        $$
    """)


def _create_enrollment_functions() -> None:
    op.execute(r"""
CREATE FUNCTION enrollment_interaction_invariants() RETURNS trigger LANGUAGE plpgsql AS $$
        DECLARE
            redirect_is_valid BOOLEAN;
        BEGIN
            SELECT NEW.redirect_uri = ANY(client.validated_redirect_uris)
            INTO redirect_is_valid
            FROM client_software AS client
            WHERE client.client_software_id = NEW.client_software_id
              AND client.oauth_client_id = NEW.client_id;
            IF redirect_is_valid IS DISTINCT FROM TRUE THEN
                RAISE EXCEPTION 'interaction redirect URI was not validated for its client software'
                    USING ERRCODE = '23514';
            END IF;

            IF TG_OP = 'INSERT' THEN
                IF NEW.phase <> 'awaiting_browser' THEN
                    RAISE EXCEPTION 'EnrollmentInteraction must begin in awaiting_browser'
                        USING ERRCODE = '23514';
                END IF;
                RETURN NEW;
            END IF;

            IF ROW(NEW.interaction_id, NEW.client_software_id, NEW.client_id,
                   NEW.redirect_uri, NEW.code_challenge, NEW.requested_scopes,
                   NEW.presentation_snapshot, NEW.upstream_authorization_url,
                   NEW.expires_at, NEW.correlation_release_after, NEW.created_at)
               IS DISTINCT FROM
               ROW(OLD.interaction_id, OLD.client_software_id, OLD.client_id,
                   OLD.redirect_uri, OLD.code_challenge, OLD.requested_scopes,
                   OLD.presentation_snapshot, OLD.upstream_authorization_url,
                   OLD.expires_at, OLD.correlation_release_after, OLD.created_at) THEN
                RAISE EXCEPTION 'EnrollmentInteraction correlation and presentation are immutable'
                    USING ERRCODE = '23514';
            END IF;

            IF NEW.phase <> OLD.phase AND NOT (
                (OLD.phase = 'awaiting_browser' AND NEW.phase IN ('awaiting_approval', 'expired', 'failed'))
                OR (OLD.phase = 'awaiting_approval' AND NEW.phase IN ('allowed', 'denied', 'expired', 'failed'))
                OR (OLD.phase = 'allowed' AND NEW.phase IN ('exchanging', 'expired', 'failed'))
                OR (OLD.phase = 'exchanging' AND NEW.phase IN ('completed', 'expired', 'failed'))
            ) THEN
                RAISE EXCEPTION 'illegal EnrollmentInteraction phase transition: % -> %',
                    OLD.phase, NEW.phase USING ERRCODE = '23514';
            END IF;

            IF OLD.browser_nonce_digest IS NULL AND NEW.browser_nonce_digest IS NOT NULL THEN
                RAISE EXCEPTION 'consumed browser nonce cannot be restored'
                    USING ERRCODE = '23514';
            END IF;
            IF OLD.browser_nonce_digest IS NOT NULL
               AND NEW.browser_nonce_digest IS NOT NULL
               AND NEW.browser_nonce_digest IS DISTINCT FROM OLD.browser_nonce_digest THEN
                RAISE EXCEPTION 'browser nonce cannot be replaced'
                    USING ERRCODE = '23514';
            END IF;

            IF OLD.browser_identity_id IS NOT NULL
               AND NEW.browser_identity_id IS DISTINCT FROM OLD.browser_identity_id THEN
                RAISE EXCEPTION 'browser identity is immutable once established'
                    USING ERRCODE = '23514';
            END IF;
            IF OLD.browser_identity_id IS NULL AND NEW.browser_identity_id IS NOT NULL
               AND NOT (OLD.phase = 'awaiting_browser' AND NEW.phase = 'awaiting_approval') THEN
                RAISE EXCEPTION 'browser identity may only be established on browser arrival'
                    USING ERRCODE = '23514';
            END IF;
            IF OLD.browser_binding_digest IS NULL AND NEW.browser_binding_digest IS NOT NULL
               AND NOT (OLD.phase = 'awaiting_browser' AND NEW.phase = 'awaiting_approval') THEN
                RAISE EXCEPTION 'consumed browser binding cannot be restored'
                    USING ERRCODE = '23514';
            END IF;
            IF OLD.browser_binding_digest IS NOT NULL
               AND NEW.browser_binding_digest IS NOT NULL
               AND NEW.browser_binding_digest IS DISTINCT FROM OLD.browser_binding_digest THEN
                RAISE EXCEPTION 'browser binding cannot be replaced'
                    USING ERRCODE = '23514';
            END IF;
            IF OLD.browser_binding_digest IS NOT NULL AND NEW.browser_binding_digest IS NULL
               AND NEW.phase NOT IN ('completed', 'denied', 'expired', 'failed') THEN
                RAISE EXCEPTION 'browser binding may only be cleared in a terminal phase'
                    USING ERRCODE = '23514';
            END IF;

            IF OLD.decision_digest IS NOT NULL
               AND NEW.decision_digest IS DISTINCT FROM OLD.decision_digest THEN
                RAISE EXCEPTION 'enrollment decision is immutable once recorded'
                    USING ERRCODE = '23514';
            END IF;
            IF OLD.decision_digest IS NULL AND NEW.decision_digest IS NOT NULL
               AND NOT (OLD.phase = 'awaiting_approval' AND NEW.phase IN ('allowed', 'denied')) THEN
                RAISE EXCEPTION 'decision may only be recorded by an allow or deny transition'
                    USING ERRCODE = '23514';
            END IF;

            IF OLD.reconnect_agent_id IS NOT NULL AND
               ROW(NEW.reconnect_agent_id, NEW.reconnect_predecessor_binding_id)
               IS DISTINCT FROM
               ROW(OLD.reconnect_agent_id, OLD.reconnect_predecessor_binding_id) THEN
                RAISE EXCEPTION 'reconnect target is immutable once selected'
                    USING ERRCODE = '23514';
            END IF;
            IF OLD.reconnect_agent_id IS NULL AND NEW.reconnect_agent_id IS NOT NULL
               AND NOT (OLD.phase = 'awaiting_approval' AND NEW.phase = 'allowed') THEN
                RAISE EXCEPTION 'reconnect target may only be selected when allowing enrollment'
                    USING ERRCODE = '23514';
            END IF;

            IF OLD.closed_at IS NOT NULL AND
               ROW(NEW.closed_at, NEW.closure_reason)
               IS DISTINCT FROM ROW(OLD.closed_at, OLD.closure_reason) THEN
                RAISE EXCEPTION 'closed interaction metadata is immutable'
                    USING ERRCODE = '23514';
            END IF;
            RETURN NEW;
        END;
        $$
    """)

    op.execute(r"""
CREATE FUNCTION enrollment_interaction_delete_guard() RETURNS trigger LANGUAGE plpgsql AS $$
        BEGIN
            IF clock_timestamp() < OLD.correlation_release_after THEN
                RAISE EXCEPTION 'EnrollmentInteraction cannot be deleted before correlation release'
                    USING ERRCODE = '23514';
            END IF;
            RETURN OLD;
        END;
        $$
    """)

    op.execute(r"""
CREATE FUNCTION correlation_reservation_invariants() RETURNS trigger LANGUAGE plpgsql AS $$
        BEGIN
            IF TG_OP = 'DELETE' THEN
                IF clock_timestamp() < OLD.release_after THEN
                    RAISE EXCEPTION 'correlation reservation cannot be released before its tombstone expiry'
                        USING ERRCODE = '23514';
                END IF;
                RETURN OLD;
            END IF;
            IF ROW(NEW.interaction_id, NEW.client_id, NEW.redirect_uri,
                   NEW.code_challenge, NEW.release_after)
               IS DISTINCT FROM
               ROW(OLD.interaction_id, OLD.client_id, OLD.redirect_uri,
                   OLD.code_challenge, OLD.release_after) THEN
                RAISE EXCEPTION 'correlation reservation is immutable'
                    USING ERRCODE = '23514';
            END IF;
            RETURN NEW;
        END;
        $$
    """)

    op.execute(r"""
CREATE FUNCTION assert_correlation_reservation(target_interaction_id uuid) RETURNS void LANGUAGE plpgsql AS $$
        DECLARE
            reservation_count BIGINT;
        BEGIN
            SELECT count(*) INTO reservation_count
            FROM enrollment_correlation_reservations
            WHERE interaction_id = target_interaction_id;
            IF reservation_count <> 1 THEN
                RAISE EXCEPTION 'EnrollmentInteraction must own exactly one correlation reservation'
                    USING ERRCODE = '23514';
            END IF;
        END;
        $$
    """)

    op.execute(r"""
CREATE FUNCTION check_new_interaction_correlation() RETURNS trigger LANGUAGE plpgsql AS $$
        BEGIN
            PERFORM assert_correlation_reservation(NEW.interaction_id);
            RETURN NEW;
        END;
        $$
    """)

    op.execute(r"""
CREATE FUNCTION assert_interaction_aggregate(target_interaction_id uuid) RETURNS void LANGUAGE plpgsql AS $$
        DECLARE
            interaction_phase TEXT;
            reconnect_agent UUID;
            reconnect_binding UUID;
            browser_operator UUID;
            reconnect_owner UUID;
            reconnect_status TEXT;
            reconnect_kind TEXT;
            pending_name_count BIGINT;
            grant_count BIGINT;
        BEGIN
            SELECT interaction.phase::TEXT,
                   interaction.reconnect_agent_id,
                   interaction.reconnect_predecessor_binding_id,
                   browser_anchor.operator_id
            INTO interaction_phase, reconnect_agent, reconnect_binding, browser_operator
            FROM enrollment_interactions AS interaction
            LEFT JOIN oidc_identities AS browser_identity
              ON browser_identity.identity_id = interaction.browser_identity_id
            LEFT JOIN identity_anchors AS browser_anchor
              ON browser_anchor.anchor_id = browser_identity.anchor_id
            WHERE interaction.interaction_id = target_interaction_id;
            IF NOT FOUND THEN
                RETURN;
            END IF;

            SELECT count(*) INTO pending_name_count
            FROM agent_name_reservations
            WHERE pending_interaction_id = target_interaction_id;
            SELECT count(*) INTO grant_count
            FROM authorization_grants
            WHERE enrollment_interaction_id = target_interaction_id;

            IF interaction_phase IN ('awaiting_browser', 'awaiting_approval') THEN
                IF pending_name_count <> 0 OR grant_count <> 0 THEN
                    RAISE EXCEPTION 'pre-decision interaction cannot own a name or grant'
                        USING ERRCODE = '23514';
                END IF;
            ELSIF interaction_phase = 'allowed' THEN
                IF grant_count <> 0 OR
                   ((reconnect_agent IS NULL AND pending_name_count <> 1)
                    OR (reconnect_agent IS NOT NULL AND pending_name_count <> 0)) THEN
                    RAISE EXCEPTION 'Allowed interaction must be exactly create-new or reconnect'
                        USING ERRCODE = '23514';
                END IF;
            ELSIF interaction_phase IN ('exchanging', 'completed') THEN
                IF pending_name_count <> 0 OR grant_count <> 1 THEN
                    RAISE EXCEPTION 'exchanging/completed interaction must own one resulting grant'
                        USING ERRCODE = '23514';
                END IF;
            ELSIF interaction_phase = 'denied' THEN
                IF pending_name_count <> 0 OR grant_count <> 0 THEN
                    RAISE EXCEPTION 'denied interaction cannot own a name or grant'
                        USING ERRCODE = '23514';
                END IF;
            ELSIF interaction_phase IN ('expired', 'failed') THEN
                IF pending_name_count <> 0 OR grant_count > 1 THEN
                    RAISE EXCEPTION 'closed interaction cannot retain a pending name'
                        USING ERRCODE = '23514';
                END IF;
            ELSE
                RAISE EXCEPTION 'unknown EnrollmentInteraction phase: %', interaction_phase
                    USING ERRCODE = '23514';
            END IF;

            IF reconnect_agent IS NOT NULL THEN
                SELECT agent.owner_operator_id, binding.status::TEXT, binding.kind::TEXT
                INTO reconnect_owner, reconnect_status, reconnect_kind
                FROM agents AS agent
                JOIN credential_bindings AS binding
                  ON binding.agent_id = agent.agent_id
                 AND binding.binding_id = reconnect_binding
                WHERE agent.agent_id = reconnect_agent;
                IF NOT FOUND OR reconnect_owner IS DISTINCT FROM browser_operator THEN
                    RAISE EXCEPTION 'reconnect target must belong to the browser Operator'
                        USING ERRCODE = '23514';
                END IF;
                IF interaction_phase = 'allowed'
                   AND (reconnect_status <> 'active' OR reconnect_kind <> 'oauth') THEN
                    RAISE EXCEPTION 'new reconnect authorization must target an active OAuth binding'
                        USING ERRCODE = '23514';
                END IF;
            END IF;
        END;
        $$
    """)

    op.execute(r"""
CREATE FUNCTION check_aggregate_from_interaction() RETURNS trigger LANGUAGE plpgsql AS $$
        BEGIN
            IF TG_OP = 'DELETE' THEN
                RETURN OLD;
            END IF;
            PERFORM assert_interaction_aggregate(NEW.interaction_id);
            RETURN NEW;
        END;
        $$
    """)

    op.execute(r"""
CREATE FUNCTION check_aggregate_from_grant() RETURNS trigger LANGUAGE plpgsql AS $$
        BEGIN
            IF TG_OP = 'DELETE' THEN
                PERFORM assert_interaction_aggregate(OLD.enrollment_interaction_id);
                RETURN OLD;
            END IF;
            PERFORM assert_interaction_aggregate(NEW.enrollment_interaction_id);
            RETURN NEW;
        END;
        $$
    """)

    op.execute(r"""
CREATE FUNCTION check_aggregate_from_name() RETURNS trigger LANGUAGE plpgsql AS $$
        DECLARE
            target_interaction_id UUID;
        BEGIN
            IF TG_OP = 'DELETE' THEN
                target_interaction_id := OLD.pending_interaction_id;
            ELSIF NEW.pending_interaction_id IS NOT NULL THEN
                target_interaction_id := NEW.pending_interaction_id;
            ELSE
                target_interaction_id := OLD.pending_interaction_id;
            END IF;
            IF target_interaction_id IS NOT NULL THEN
                PERFORM assert_interaction_aggregate(target_interaction_id);
            END IF;
            IF TG_OP = 'DELETE' THEN
                RETURN OLD;
            END IF;
            RETURN NEW;
        END;
        $$
    """)


def _create_agent_name_functions() -> None:
    op.execute(r"""
CREATE FUNCTION agent_name_invariants() RETURNS trigger LANGUAGE plpgsql AS $$
        DECLARE
            owning_agent_status TEXT;
        BEGIN
            IF TG_OP = 'DELETE' THEN
                IF OLD.agent_id IS NOT NULL THEN
                    SELECT status::TEXT INTO owning_agent_status
                    FROM agents WHERE agent_id = OLD.agent_id;
                    IF owning_agent_status IS DISTINCT FROM 'draft' THEN
                        RAISE EXCEPTION 'activated and historical Agent names remain reserved'
                            USING ERRCODE = '23514';
                    END IF;
                END IF;
                RETURN OLD;
            END IF;
            IF TG_OP = 'INSERT'
               AND NEW.originating_interaction_id IS NOT NULL
               AND NEW.pending_interaction_id IS NULL THEN
                RAISE EXCEPTION 'interaction-originated Agent names must begin as pending reservations'
                    USING ERRCODE = '23514';
            END IF;
            IF TG_OP = 'UPDATE' THEN
                IF ROW(NEW.reservation_id, NEW.display_name, NEW.display_name_key,
                       NEW.originating_interaction_id, NEW.created_at)
                   IS DISTINCT FROM
                   ROW(OLD.reservation_id, OLD.display_name, OLD.display_name_key,
                       OLD.originating_interaction_id, OLD.created_at) THEN
                    RAISE EXCEPTION 'Agent display-name reservations are immutable'
                        USING ERRCODE = '23514';
                END IF;
                IF ROW(NEW.pending_interaction_id, NEW.agent_id, NEW.activated_at)
                   IS DISTINCT FROM
                   ROW(OLD.pending_interaction_id, OLD.agent_id, OLD.activated_at)
                   AND NOT (
                       OLD.pending_interaction_id IS NOT NULL
                       AND OLD.agent_id IS NULL
                       AND OLD.activated_at IS NULL
                       AND NEW.pending_interaction_id IS NULL
                       AND NEW.agent_id IS NOT NULL
                       AND NEW.activated_at IS NOT NULL
                   ) THEN
                    RAISE EXCEPTION 'Agent name ownership may only transfer from interaction to Agent'
                        USING ERRCODE = '23514';
                END IF;
            END IF;
            RETURN NEW;
        END;
        $$
    """)

    op.execute(r"""
CREATE FUNCTION assert_name_promotion(target_reservation_id uuid) RETURNS void LANGUAGE plpgsql AS $$
        DECLARE
            origin_interaction UUID;
            pending_interaction UUID;
            owning_agent UUID;
            matching_grants BIGINT;
        BEGIN
            SELECT originating_interaction_id, pending_interaction_id, agent_id
            INTO origin_interaction, pending_interaction, owning_agent
            FROM agent_name_reservations
            WHERE reservation_id = target_reservation_id;
            IF NOT FOUND OR origin_interaction IS NULL OR pending_interaction IS NOT NULL THEN
                RETURN;
            END IF;
            SELECT count(*) INTO matching_grants
            FROM authorization_grants AS auth_grant
            JOIN credential_bindings AS binding ON binding.binding_id = auth_grant.binding_id
            WHERE auth_grant.enrollment_interaction_id = origin_interaction
              AND binding.agent_id = owning_agent;
            IF matching_grants <> 1 THEN
                RAISE EXCEPTION 'promoted Agent name must belong to its interaction resulting Agent'
                    USING ERRCODE = '23514';
            END IF;
        END;
        $$
    """)

    op.execute(r"""
CREATE FUNCTION check_name_promotion() RETURNS trigger LANGUAGE plpgsql AS $$
        BEGIN
            IF TG_OP <> 'DELETE' THEN
                PERFORM assert_name_promotion(NEW.reservation_id);
                RETURN NEW;
            END IF;
            RETURN OLD;
        END;
        $$
    """)


def _create_grant_functions() -> None:
    op.execute(r"""
CREATE FUNCTION lock_grant_authority() RETURNS trigger LANGUAGE plpgsql AS $$
        DECLARE
            target_operator UUID;
        BEGIN
            SELECT agent.owner_operator_id INTO target_operator
            FROM credential_bindings AS binding
            JOIN agents AS agent ON agent.agent_id = binding.agent_id
            WHERE binding.binding_id = NEW.binding_id
            FOR UPDATE OF agent;
            IF NOT FOUND THEN
                RAISE EXCEPTION 'AuthorizationGrant binding must exist before grant creation'
                    USING ERRCODE = '23503';
            END IF;
            PERFORM 1 FROM operators WHERE operator_id = target_operator FOR UPDATE;
            RETURN NEW;
        END;
        $$
    """)

    op.execute(r"""
CREATE FUNCTION authorization_grant_immutable() RETURNS trigger LANGUAGE plpgsql AS $$
        BEGIN
            IF ROW(NEW.grant_id, NEW.binding_id, NEW.authorizing_identity_id,
                   NEW.client_software_id, NEW.enrollment_interaction_id,
                   NEW.allowed_scopes, NEW.created_at)
               IS DISTINCT FROM
               ROW(OLD.grant_id, OLD.binding_id, OLD.authorizing_identity_id,
                   OLD.client_software_id, OLD.enrollment_interaction_id,
                   OLD.allowed_scopes, OLD.created_at) THEN
                RAISE EXCEPTION 'AuthorizationGrant provenance and scopes are immutable'
                    USING ERRCODE = '23514';
            END IF;
            IF OLD.initial_access_jti IS NOT NULL
               AND NEW.initial_access_jti IS DISTINCT FROM OLD.initial_access_jti THEN
                RAISE EXCEPTION 'initial access-token evidence cannot be changed or cleared'
                    USING ERRCODE = '23514';
            END IF;
            IF OLD.initial_refresh_jti IS NOT NULL
               AND NEW.initial_refresh_jti IS DISTINCT FROM OLD.initial_refresh_jti THEN
                RAISE EXCEPTION 'initial refresh-token evidence cannot be changed or cleared'
                    USING ERRCODE = '23514';
            END IF;
            IF OLD.token_family_persisted_at IS NOT NULL
               AND NEW.token_family_persisted_at IS DISTINCT FROM OLD.token_family_persisted_at THEN
                RAISE EXCEPTION 'token-family persistence evidence cannot be changed or cleared'
                    USING ERRCODE = '23514';
            END IF;
            RETURN NEW;
        END;
        $$
    """)

    op.execute(r"""
CREATE FUNCTION assert_grant_consistency(target_grant_id uuid, require_initial_state boolean) RETURNS void LANGUAGE plpgsql AS $$
        DECLARE
            binding_kind TEXT;
            binding_status TEXT;
            binding_agent UUID;
            binding_generation BIGINT;
            binding_predecessor UUID;
            agent_owner UUID;
            agent_status TEXT;
            owner_status TEXT;
            authorizing_operator UUID;
            browser_operator UUID;
            grant_client UUID;
            interaction_client UUID;
            interaction_phase TEXT;
            reconnect_agent UUID;
            reconnect_binding UUID;
            reconnect_binding_kind TEXT;
            reconnect_binding_status TEXT;
            current_name_origin UUID;
            grant_interaction UUID;
            scopes_are_narrowed BOOLEAN;
        BEGIN
            SELECT binding.kind::TEXT,
                   binding.status::TEXT,
                   binding.agent_id,
                   binding.generation,
                   binding.supersedes_binding_id,
                   agent.owner_operator_id,
                   agent.status::TEXT,
                   owner.status::TEXT,
                   authorizing_anchor.operator_id,
                   browser_anchor.operator_id,
                   auth_grant.client_software_id,
                   interaction.client_software_id,
                   interaction.phase::TEXT,
                   interaction.reconnect_agent_id,
                   interaction.reconnect_predecessor_binding_id,
                   reconnect_predecessor.kind::TEXT,
                   reconnect_predecessor.status::TEXT,
                   current_name.originating_interaction_id,
                   interaction.interaction_id,
                   auth_grant.allowed_scopes <@ interaction.requested_scopes
            INTO binding_kind, binding_status, binding_agent, binding_generation, binding_predecessor,
                 agent_owner, agent_status, owner_status, authorizing_operator,
                 browser_operator, grant_client, interaction_client, interaction_phase,
                 reconnect_agent, reconnect_binding, reconnect_binding_kind,
                 reconnect_binding_status, current_name_origin, grant_interaction,
                 scopes_are_narrowed
            FROM authorization_grants AS auth_grant
            JOIN credential_bindings AS binding ON binding.binding_id = auth_grant.binding_id
            JOIN agents AS agent ON agent.agent_id = binding.agent_id
            JOIN agent_name_reservations AS current_name
              ON current_name.reservation_id = agent.current_name_reservation_id
            JOIN operators AS owner ON owner.operator_id = agent.owner_operator_id
            JOIN oidc_identities AS authorizing_identity
              ON authorizing_identity.identity_id = auth_grant.authorizing_identity_id
            JOIN identity_anchors AS authorizing_anchor
              ON authorizing_anchor.anchor_id = authorizing_identity.anchor_id
            JOIN enrollment_interactions AS interaction
              ON interaction.interaction_id = auth_grant.enrollment_interaction_id
            LEFT JOIN oidc_identities AS browser_identity
              ON browser_identity.identity_id = interaction.browser_identity_id
            LEFT JOIN identity_anchors AS browser_anchor
              ON browser_anchor.anchor_id = browser_identity.anchor_id
            LEFT JOIN credential_bindings AS reconnect_predecessor
              ON reconnect_predecessor.binding_id = interaction.reconnect_predecessor_binding_id
            WHERE auth_grant.grant_id = target_grant_id;
            IF NOT FOUND THEN
                RETURN;
            END IF;

            IF binding_kind <> 'oauth' THEN
                RAISE EXCEPTION 'AuthorizationGrant requires an OAuth binding'
                    USING ERRCODE = '23514';
            END IF;
            IF require_initial_state AND binding_status <> 'issuing' THEN
                RAISE EXCEPTION 'AuthorizationGrant must begin on an issuing OAuth binding'
                    USING ERRCODE = '23514';
            END IF;
            IF owner_status <> 'active'
               OR authorizing_operator IS DISTINCT FROM agent_owner
               OR browser_operator IS DISTINCT FROM agent_owner THEN
                RAISE EXCEPTION 'grant, browser identity, and Agent must resolve to one active Operator'
                    USING ERRCODE = '23514';
            END IF;
            IF grant_client <> interaction_client THEN
                RAISE EXCEPTION 'grant client software must match its interaction'
                    USING ERRCODE = '23514';
            END IF;
            IF scopes_are_narrowed IS DISTINCT FROM TRUE THEN
                RAISE EXCEPTION 'grant scopes cannot broaden the requested client-facing scopes'
                    USING ERRCODE = '23514';
            END IF;
            IF interaction_phase NOT IN ('exchanging', 'completed', 'expired', 'failed') THEN
                RAISE EXCEPTION 'resulting grant requires an exchanging or closed interaction'
                    USING ERRCODE = '23514';
            END IF;

            IF reconnect_agent IS NULL THEN
                IF binding_predecessor IS NOT NULL OR binding_generation <> 1
                   OR current_name_origin IS DISTINCT FROM grant_interaction
                   OR agent_status NOT IN ('draft', 'active')
                   OR (require_initial_state AND agent_status <> 'draft') THEN
                    RAISE EXCEPTION 'create-new enrollment requires a draft Agent first binding'
                        USING ERRCODE = '23514';
                END IF;
            ELSIF binding_agent <> reconnect_agent OR binding_predecessor <> reconnect_binding
                  OR reconnect_binding_kind <> 'oauth'
                  OR (require_initial_state AND reconnect_binding_status <> 'active')
                  OR agent_status <> 'active' THEN
                RAISE EXCEPTION 'reconnect grant must replace the selected binding on its active Agent'
                    USING ERRCODE = '23514';
            END IF;
        END;
        $$
    """)

    op.execute(r"""
CREATE FUNCTION check_grant_consistency() RETURNS trigger LANGUAGE plpgsql AS $$
        BEGIN
            IF TG_OP = 'DELETE' THEN
                RETURN OLD;
            END IF;
            PERFORM assert_grant_consistency(NEW.grant_id, TG_OP = 'INSERT');
            RETURN NEW;
        END;
        $$
    """)


def _create_triggers() -> None:
    # Row triggers reject a bad write at once.
    for table, name, events in (
        ("agents", "agent_invariants", "INSERT OR DELETE OR UPDATE"),
        ("agent_name_reservations", "agent_name_invariants", "INSERT OR DELETE OR UPDATE"),
        ("authorization_grants", "authorization_grant_immutable", "UPDATE"),
        ("authorization_grants", "lock_grant_authority", "INSERT OR UPDATE"),
        ("client_software", "client_software_invariants", "INSERT OR UPDATE"),
        ("credential_bindings", "credential_binding_invariants", "INSERT OR UPDATE"),
        ("enrollment_correlation_reservations", "correlation_reservation_invariants", "DELETE OR UPDATE"),
        ("enrollment_interactions", "enrollment_interaction_delete_guard", "DELETE"),
        ("enrollment_interactions", "enrollment_interaction_invariants", "INSERT OR UPDATE"),
        ("identity_anchors", "identity_anchor_immutable", "UPDATE"),
        ("oidc_identities", "oidc_identity_immutable", "UPDATE"),
        ("static_credentials", "static_credential_immutable", "UPDATE"),
    ):
        op.execute(f"CREATE TRIGGER trg_{name} BEFORE {events} ON {table} FOR EACH ROW EXECUTE FUNCTION {name}()")
    # Constraint triggers check the rows that must agree with each other, at commit.
    for table, name, events, function in (
        ("agents", "agent_active_bindings", "INSERT OR UPDATE", "check_agent_active_bindings"),
        ("credential_bindings", "binding_activation", "INSERT OR UPDATE", "check_binding_activation"),
        ("credential_bindings", "binding_subtype", "INSERT OR DELETE OR UPDATE", "check_subtype_from_binding"),
        ("authorization_grants", "grant_subtype", "INSERT OR DELETE OR UPDATE", "check_subtype_from_grant"),
        ("static_credentials", "static_subtype", "INSERT OR DELETE OR UPDATE", "check_subtype_from_static"),
        ("authorization_grants", "grant_consistency", "INSERT OR UPDATE", "check_grant_consistency"),
        (
            "authorization_grants",
            "grant_interaction_aggregate",
            "INSERT OR DELETE OR UPDATE",
            "check_aggregate_from_grant",
        ),
        ("enrollment_interactions", "interaction_aggregate", "INSERT OR UPDATE", "check_aggregate_from_interaction"),
        (
            "agent_name_reservations",
            "name_interaction_aggregate",
            "INSERT OR DELETE OR UPDATE",
            "check_aggregate_from_name",
        ),
        ("agent_name_reservations", "name_promotion", "INSERT OR UPDATE", "check_name_promotion"),
        ("enrollment_interactions", "new_interaction_has_correlation", "INSERT", "check_new_interaction_correlation"),
    ):
        op.execute(
            f"CREATE CONSTRAINT TRIGGER ctrg_{name} AFTER {events} ON {table} "
            f"DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION {function}()"
        )
