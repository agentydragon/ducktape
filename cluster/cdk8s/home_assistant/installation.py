"""Manage Home Assistant, the reader account and both service tokens."""

from cdk8s import ApiObjectMetadata, App, Chart
from homeassistant_installation_crds.works.allegedly.m.homeassistant import (
    Installation,
    InstallationSpec,
    InstallationSpecForProvider,
    InstallationSpecForProviderHttp,
    InstallationSpecProviderConfigRef,
)
from homeassistant_long_lived_access_token_crds.works.allegedly.m.homeassistant import (
    LongLivedAccessToken,
    LongLivedAccessTokenSpec,
    LongLivedAccessTokenSpecForProvider,
    LongLivedAccessTokenSpecForProviderUserRef,
    LongLivedAccessTokenSpecProviderConfigRef,
)
from homeassistant_providerconfig_crds.works.allegedly.m.homeassistant import (
    ProviderConfig,
    ProviderConfigSpec,
    ProviderConfigSpecCredentials,
    ProviderConfigSpecCredentialsSecretRef,
)
from homeassistant_user_crds.works.allegedly.m.homeassistant import (
    User,
    UserSpec,
    UserSpecForProvider,
    UserSpecForProviderPasswordSecretRef,
    UserSpecProviderConfigRef,
)

from cluster.cdk8s.external_secrets.minted_secret import mint_bearer_secret
from cluster.cdk8s.home_assistant import app as ha
from cluster.cdk8s.home_assistant.namespace import NAMESPACE
from cluster.cdk8s.manifest_roots import GENERATED_ROOT
from cluster.cdk8s.secret_ref import SecretRef

NAME = "home-assistant-installation"
OUTPUT_DIR = f"{GENERATED_ROOT}/{NAME}"


def chart(app: App) -> Chart:
    chart = Chart(app, NAME, disable_resource_name_hashes=True)
    config = ProviderConfig(
        chart,
        "config",
        metadata=ApiObjectMetadata(name="default", namespace=NAMESPACE),
        spec=ProviderConfigSpec(
            owner_username=ha.OWNER_USERNAME,
            server_url=f"http://{ha.SERVICE.authority}",
            client_id=ha.CLIENT_ID,
            credentials=ProviderConfigSpecCredentials(
                source="Secret",
                secret_ref=ProviderConfigSpecCredentialsSecretRef(
                    name=ha.BREAK_GLASS_PASSWORD.secret.name, namespace=NAMESPACE, key=ha.BREAK_GLASS_PASSWORD.key
                ),
            ),
        ),
    )
    Installation(
        chart,
        "installation",
        metadata=ApiObjectMetadata(name="home-assistant", namespace=NAMESPACE),
        spec=InstallationSpec(
            provider_config_ref=InstallationSpecProviderConfigRef(kind="ProviderConfig", name=config.name),
            management_policies=["Observe", "Create", "Update"],
            for_provider=InstallationSpecForProvider(
                owner_display_name=ha.OWNER_DISPLAY_NAME,
                time_zone=ha.TIME_ZONE,
                location_secret=ha.LOCATION.name,
                http=InstallationSpecForProviderHttp(
                    server_host=["127.0.0.1"],
                    server_port=ha.BACKEND.number,
                    trusted_proxies=["127.0.0.1/32"],
                    cors_allowed_origins=["https://cast.home-assistant.io"],
                    use_x_forwarded_for=True,
                    login_attempts_threshold=-1,
                    ip_ban_enabled=True,
                    use_x_frame_options=True,
                ),
            ),
        ),
    )
    username = "agentplane-reader"
    password = SecretRef(namespace=NAMESPACE, name=f"{username}-login")
    mint_bearer_secret(chart, password.name, target=password)
    reader = User(
        chart,
        f"user-{username}",
        metadata=ApiObjectMetadata(name=username, namespace=NAMESPACE),
        spec=UserSpec(
            provider_config_ref=UserSpecProviderConfigRef(kind="ProviderConfig", name=config.name),
            management_policies=["Observe", "Create", "Update"],
            for_provider=UserSpecForProvider(
                username=username,
                password_secret_ref=UserSpecForProviderPasswordSecretRef(name=password.name, key="password"),
            ),
        ),
    )
    for client_name, secret, user_ref in (
        ("ha-mcp-cluster", ha.HA_MCP_TOKEN, None),
        (
            "agentplane-egress-reader",
            ha.AGENTPLANE_READER_TOKEN,
            LongLivedAccessTokenSpecForProviderUserRef(name=reader.name),
        ),
    ):
        LongLivedAccessToken(
            chart,
            f"token-{client_name}",
            metadata=ApiObjectMetadata(name=client_name, namespace=NAMESPACE),
            spec=LongLivedAccessTokenSpec(
                provider_config_ref=LongLivedAccessTokenSpecProviderConfigRef(kind="ProviderConfig", name=config.name),
                management_policies=["Observe", "Create", "Update"],
                for_provider=LongLivedAccessTokenSpecForProvider(
                    client_name=client_name,
                    secret_name=secret.name,
                    owner=True if user_ref is None else None,
                    user_ref=user_ref,
                ),
            ),
        )
    return chart
