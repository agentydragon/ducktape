"""Adopt the existing Home Assistant installation and its two consumer Secrets."""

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
            server_url=ha.ENDPOINT.url,
            client_id=ha.ENDPOINT.client_id,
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
            management_policies=["Observe"],
            for_provider=InstallationSpecForProvider(
                owner_display_name=ha.OWNER_DISPLAY_NAME,
                time_zone=ha.TIME_ZONE,
                location_secret=ha.LOCATION.name,
                http=InstallationSpecForProviderHttp(
                    server_host=ha.HTTP_CONFIG.server_host,
                    server_port=ha.HTTP_CONFIG.server_port,
                    trusted_proxies=ha.HTTP_CONFIG.trusted_proxies,
                    cors_allowed_origins=ha.HTTP_CONFIG.cors_allowed_origins,
                    use_x_forwarded_for=ha.HTTP_CONFIG.use_x_forwarded_for,
                    login_attempts_threshold=ha.HTTP_CONFIG.login_attempts_threshold,
                    ip_ban_enabled=ha.HTTP_CONFIG.ip_ban_enabled,
                    use_x_frame_options=ha.HTTP_CONFIG.use_x_frame_options,
                ),
            ),
        ),
    )
    for username in sorted({token.read_only_user for token in ha.TOKENS if token.read_only_user}):
        # Stage the password now. Reference it from User only after the legacy
        # token CronJob has stopped resetting the login.
        password = SecretRef(namespace=NAMESPACE, name=f"{username}-login")
        mint_bearer_secret(chart, password.name, target=password)
        User(
            chart,
            f"user-{username}",
            metadata=ApiObjectMetadata(name=username, namespace=NAMESPACE),
            spec=UserSpec(
                provider_config_ref=UserSpecProviderConfigRef(kind="ProviderConfig", name=config.name),
                management_policies=["Observe"],
                for_provider=UserSpecForProvider(username=username),
            ),
        )
    for token in ha.TOKENS:
        LongLivedAccessToken(
            chart,
            f"token-{token.client_name}",
            metadata=ApiObjectMetadata(name=token.client_name, namespace=NAMESPACE),
            spec=LongLivedAccessTokenSpec(
                provider_config_ref=LongLivedAccessTokenSpecProviderConfigRef(kind="ProviderConfig", name=config.name),
                management_policies=["Observe"],
                for_provider=LongLivedAccessTokenSpecForProvider(
                    client_name=token.client_name,
                    secret_name=token.secret_name,
                    owner=True if token.read_only_user is None else None,
                    user_ref=LongLivedAccessTokenSpecForProviderUserRef(name=token.read_only_user)
                    if token.read_only_user
                    else None,
                ),
            ),
        )
    return chart
