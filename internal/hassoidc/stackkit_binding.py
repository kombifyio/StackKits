"""StackKits owner-subject binding for pinned auth_oidc; see README.md."""
import asyncio
import hashlib
import hmac
import json
import re
import secrets
from datetime import datetime, timedelta, timezone
from importlib.metadata import version
from aiohttp import web
from homeassistant.components.http import HomeAssistantView, current_request
from homeassistant.auth import InvalidAuthError
from .stores.state_store import MAX_DEVICE_CODE_ATTEMPTS, StateStore

POLICY_PATH = "/etc/stackkit/home-assistant-identity.json"
KEY = "stackkit_auth_oidc_binding"

# A personal app host (docs/IDENTITY-STACKKITS.md, "Personal app host"). The
# Access Gate stands before every such name and says whose it is; the router
# replaces a copy of that header a client sends.
APP_HOST = re.compile(r"app-[a-z2-7]{26}\..+")
SUBJECT_HEADER = "Stackkit-Access-Subject"

# Sign-ins open at the same time under one host name. A name is one phone's;
# the normal address serves the whole household. Beyond that nobody starts one.
APP_HOST_STATES = 40
OTHER_HOST_STATES = 200


def subject_hash(issuer, subject):
    # Exact upstream v1.2.1 identity derivation, not username or email.
    return hashlib.sha256(f"{issuer}.{subject}".encode("utf-8")).hexdigest()


def read_policy():
    # The Home Assistant image supplies these two; every other dependency is a
    # private vendored package, with no pip invocation or sys.path changes. A
    # minimum, because an in-track update of Home Assistant brings newer ones.
    for name, minimum in (("Jinja2", (3, 1)), ("cryptography", (45, 0))):
        if tuple(int(part) for part in version(name).split(".")[:2]) < minimum:
            raise ValueError("Home Assistant is older than its OIDC extension admits")
    with open(POLICY_PATH, encoding="utf-8") as stream:
        policy = json.load(stream)
    if set(policy) != {"issuer", "subject"} or not all(isinstance(v, str) and v for v in policy.values()):
        raise ValueError("Invalid StackKits identity custody")
    return policy


def request_host(request):
    """The host a request came for, as the router matched it."""
    return request.headers.get("Host", "").lower().rsplit(":", 1)[0].rstrip(".")


def app_host_subject(hass, request):
    """Whose personal app host this request came through, as this provider
    names people. None on every other way in, "" where the gate named nobody."""
    if request is None or not APP_HOST.fullmatch(request_host(request)):
        return None
    subject = request.headers.getall(SUBJECT_HEADER, [])
    if len(subject) != 1 or not subject[0]:
        return ""
    return subject_hash(hass.data[KEY]["policy"]["issuer"], subject[0])


def belongs(user, expected):
    """Only the account linked to that person's passkey sign-in is theirs. A
    local account nobody linked belongs to nobody the gate knows."""
    return bool(expected) and any(
        c.auth_provider_type == "auth_oidc" and c.auth_provider_id == "default" and c.data.get("sub") == expected
        for c in user.credentials
    )


def bind_app_hosts(hass):
    """Under a personal app host only its person's tokens count. These are the
    methods every way to sign in goes through: a bearer token and the first
    message of a WebSocket, a new access token from a code or a refresh token,
    and an address signed for a session. Other requests are not touched."""
    auth = hass.auth
    validate, create, by_id = auth.async_validate_access_token, auth.async_create_access_token, auth.async_get_refresh_token

    by_value = auth.async_get_refresh_token_by_token

    def foreign(user):
        expected = app_host_subject(hass, current_request.get())
        return expected is not None and not belongs(user, expected)

    def validate_access_token(token):
        found = validate(token)
        return None if found is not None and foreign(found.user) else found

    def create_access_token(refresh_token, remote_ip=None):
        if foreign(refresh_token.user):
            # Nobody was given a refresh token that was never used.
            if refresh_token.last_used_at is None:
                auth.async_remove_refresh_token(refresh_token)
            raise InvalidAuthError("This address belongs to another person")
        return create(refresh_token, remote_ip)

    def get_refresh_token(token_id):
        found = by_id(token_id)
        request = current_request.get()
        # Home Assistant's own content user signs what it shows to everybody.
        if found is None or found.user.system_generated or request is None or "authSig" not in request.query:
            return found
        return None if foreign(found.user) else found

    def get_refresh_token_by_value(value):
        # Renewing and signing out look the token up by itself. Somebody
        # else's is unknown here, so it can be neither tested nor ended.
        found = by_value(value)
        return None if found is not None and foreign(found.user) else found

    auth.async_get_refresh_token_by_token = get_refresh_token_by_value
    auth.async_validate_access_token = validate_access_token
    auth.async_create_access_token = create_access_token
    auth.async_get_refresh_token = get_refresh_token


async def register_binding(hass, provider, config):
    policy = await hass.async_add_executor_job(read_policy)
    if config.get("discovery_url") != policy["issuer"] + "/.well-known/openid-configuration" or config.get("client_id") != "stackkit-smart-home":
        raise ValueError("Home Assistant OIDC configuration differs from identity custody")
    if config.get("features", {}).get("automatic_user_linking", False):
        raise ValueError("Username-based OIDC account linking is not admitted")
    hass.data[KEY] = {"policy": policy, "provider": provider, "lock": asyncio.Lock()}
    bind_app_hosts(hass)
    hass.http.register_view(OwnerBindingView(hass))
    hass.http.register_view(AppAccessView(hass))


async def verify_login_binding(provider, credential, sub, meta):
    """Converge existing OIDC role grants; never change owner/local auth."""
    state = provider.hass.data[KEY]
    expected = subject_hash(state["policy"]["issuer"], state["policy"]["subject"])
    # Do not let a first OIDC login race onboarding and become HA's first owner.
    owners = [user for user in await provider.hass.auth.async_get_users() if user.is_owner]
    if len(owners) != 1 or not any(c.auth_provider_type == "auth_oidc" and c.auth_provider_id == "default" and c.data.get("sub") == expected for c in owners[0].credentials):
        raise InvalidAuthError("The local owner must finish OIDC binding first")
    role = meta.get("role")
    if role not in ("system-admin", "system-users"):
        raise InvalidAuthError("OIDC role is not admitted")
    if credential is None:
        if sub == expected:
            raise InvalidAuthError("The owner must complete authenticated account binding first")
        return
    user = await provider.hass.auth.async_get_user_by_credentials(credential)
    if user is None:
        raise InvalidAuthError("Existing OIDC credential has no account")
    if user.is_owner:
        if sub != expected or role != "system-admin":
            raise InvalidAuthError("OIDC credential conflicts with owner authority")
        return
    if sub == expected:
        raise InvalidAuthError("Owner subject is bound to a non-owner account")
    if {group.id for group in user.groups} != {role}:
        await provider.hass.auth.async_update_user(user, group_ids=[role])


class OwnerBindingView(HomeAssistantView):
    url = "/api/stackkit/auth_oidc/owner"
    name = "api:stackkit:auth_oidc:owner"
    requires_auth = True

    def __init__(self, hass):
        self.hass = hass

    def owner(self, request):
        user = request.get("hass_user")
        if user is None or not user.is_owner or not user.is_admin or not user.is_active or user.system_generated:
            raise web.HTTPForbidden()
        return user

    async def binding(self, user, create):
        state = self.hass.data[KEY]
        policy, provider = state["policy"], state["provider"]
        expected = subject_hash(policy["issuer"], policy["subject"])
        async with state["lock"]:
            found = None
            for credential in await provider.async_credentials():
                linked = await self.hass.auth.async_get_user_by_credentials(credential)
                if credential.data.get("sub") == expected:
                    if found is not None or linked is None or linked.id != user.id:
                        raise web.HTTPConflict()
                    found = credential
                elif linked is not None and linked.id == user.id:
                    raise web.HTTPConflict()
            if found is None and create:
                found = provider.async_create_credentials({"sub": expected})
                await self.hass.auth.async_link_user(user, found)
            return {"userId": user.id, "subjectHash": expected, "linked": found is not None}

    async def get(self, request):
        return self.json(await self.binding(self.owner(request), False))

    async def post(self, request):
        user = self.owner(request)
        data = await request.json()
        policy = self.hass.data[KEY]["policy"]
        if not isinstance(data, dict) or set(data) != {"issuer", "subject", "userId"} or data["issuer"] != policy["issuer"] or data["subject"] != policy["subject"] or data["userId"] != user.id:
            raise web.HTTPForbidden()
        return self.json(await self.binding(user, True))


class AppAccessView(HomeAssistantView):
    """Answers the Access Gate whether a bearer token or a webhook address is
    that of the person a personal app host belongs to. Without a question it
    says that this version binds those names at all. It tells a caller nothing
    about a secret they do not already hold."""

    url = "/api/stackkit/app-access"
    name = "api:stackkit:app_access"
    requires_auth = False

    def __init__(self, hass):
        self.hass = hass

    async def get(self, request):
        if any(len(request.headers.getall(name, [])) > 1 for name in (SUBJECT_HEADER, "Stackkit-App-Webhook", "Authorization")):
            raise web.HTTPBadRequest()
        subject = request.headers.get(SUBJECT_HEADER, "")
        webhook = request.headers.get("Stackkit-App-Webhook")
        scheme, _, token = request.headers.get("Authorization", "").partition(" ")
        expected = subject_hash(self.hass.data[KEY]["policy"]["issuer"], subject) if subject else ""
        allowed = bool(expected)
        if webhook is not None:
            allowed = allowed and await self.webhook_belongs(webhook, expected)
        elif scheme:
            found = self.hass.auth.async_validate_access_token(token) if scheme == "Bearer" else None
            allowed = allowed and found is not None and belongs(found.user, expected)
        return self.json({"schema": "stackkit.app-access/v1", "allowed": allowed})

    async def webhook_belongs(self, webhook, expected):
        for entry in self.hass.config_entries.async_entries("mobile_app"):
            # A registration that is switched off takes no calls any more.
            stored = entry.data.get("webhook_id")
            if entry.disabled_by is None and isinstance(stored, str) and hmac.compare_digest(stored.encode(), webhook.encode()):
                user = await self.hass.auth.async_get_user(entry.data.get("user_id"))
                return user is not None and user.is_active and belongs(user, expected)
        return False


class BoundStateStore(StateStore):
    """The sign-ins waiting for the browser. Upstream draws a code without
    looking whether it is taken, links the first sign-in that has it and keeps
    every ended one, so many open sign-ins could catch somebody else's code."""

    def _open(self):
        """Drop what has ended and return the rest."""
        for state_id in [key for key, state in self._data.items() if self._is_expired(state)]:
            del self._data[state_id]
        return self._data

    async def async_create_state_from_url(self, redirect_uri, ip):
        if self._data is None:
            raise RuntimeError("Data not loaded")
        request = current_request.get()
        host = request_host(request) if request is not None else ""
        limit = APP_HOST_STATES if APP_HOST.fullmatch(host) else OTHER_HOST_STATES
        if sum(state.get("stackkit_host") == host for state in self._open().values()) >= limit:
            raise web.HTTPTooManyRequests(text="Too many sign-ins are open. Try again in five minutes.", headers={"Retry-After": "300"})
        # Upstream's record, whole before anything waits: calls at the same time
        # would otherwise not count each other.
        state_id = self._generate_id()
        self._data[state_id] = {
            "id": state_id,
            "redirect_uri": redirect_uri,
            "device_code": None,
            "device_code_attempts": 0,
            "user_details": None,
            "expiration": (datetime.now(timezone.utc) + timedelta(minutes=5)).isoformat(),
            "ip_address": ip,
            "stackkit_host": host,
            "stackkit_subject": app_host_subject(self.hass, request),
        }
        await self._async_save()
        return state_id

    def _generate_code(self):
        taken = {state["device_code"] for state in self._open().values()}
        while (code := f"{secrets.randbelow(10**6):06d}") in taken:
            pass
        return code

    async def async_link_state_to_code(self, state_id, code, ip):
        if self._data is None:
            raise RuntimeError("Data not loaded")
        donor = self._open().get(state_id)
        if not donor or not self._is_valid(donor, ip) or donor["user_details"] is None or donor.get("device_code_attempts", 0) >= MAX_DEVICE_CODE_ATTEMPTS:
            return False
        waiting = [state for state in self._data.values() if code and state["device_code"] == code]
        # The app that shows the code runs under somebody's own name; only that
        # person's sign-in may go there.
        if len(waiting) != 1 or waiting[0].get("stackkit_subject") not in (None, donor["user_details"].get("sub")):
            donor["device_code_attempts"] = donor.get("device_code_attempts", 0) + 1
            await self._async_save()
            return False
        waiting[0]["user_details"], waiting[0]["device_code"] = donor["user_details"], None
        del self._data[state_id]
        await self._async_save()
        return True


STREAMS = {}


def take_stream(state_id):
    """One waiting stream per sign-in: a phone that comes back takes the place of
    its own old connection, so there are never more streams than sign-ins."""
    STREAMS[state_id] = turn = object()
    return turn


def holds_stream(state_id, turn):
    return STREAMS.get(state_id) is turn


def end_stream(state_id, turn):
    if holds_stream(state_id, turn):
        del STREAMS[state_id]
