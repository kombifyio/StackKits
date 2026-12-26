"""Exercise the actual packaged patch with HA's narrow auth/storage boundary."""
import asyncio
import compileall
import importlib
import sys
import types
from contextvars import ContextVar
from pathlib import Path

# Only the framework boundary is replaced. Credential and group effects are
# exercised through the real packaged view and verified-login hook.
class Denied(Exception):
    pass

class View:
    def json(self, value):
        return value

class TooMany(Exception):
    def __init__(self, **_): pass

class Storage:
    def __class_getitem__(cls, _): return cls
    def __init__(self, *_, **__): pass
    async def async_load(self): return None
    async def async_save(self, _): await asyncio.sleep(0)

for name in ("aiohttp", "homeassistant", "homeassistant.components", "homeassistant.components.http", "homeassistant.auth", "homeassistant.core", "homeassistant.helpers", "homeassistant.helpers.storage"):
    sys.modules[name] = types.ModuleType(name)
sys.modules["aiohttp"].web = types.SimpleNamespace(HTTPForbidden=Denied, HTTPConflict=Denied, HTTPTooManyRequests=TooMany)
sys.modules["homeassistant.components.http"].HomeAssistantView = View
current_request = ContextVar("current_request", default=None)
sys.modules["homeassistant.components.http"].current_request = current_request
sys.modules["homeassistant.auth"].InvalidAuthError = Denied
sys.modules["homeassistant.core"].HomeAssistant = object
sys.modules["homeassistant.helpers.storage"].Store = Storage
directory = Path(sys.argv[1]).parent
assert compileall.compile_dir(str(directory), quiet=1)
# The component as a package, without its entry point and the framework it needs.
for name, path in (("packaged", directory), ("packaged.stores", directory / "stores"), ("packaged.tools", directory / "tools")):
    sys.modules[name] = types.ModuleType(name)
    sys.modules[name].__path__ = [str(path)]
binding = importlib.import_module("packaged.stackkit_binding")


def user(identity, owner=False, admin=False):
    return types.SimpleNamespace(id=identity, is_owner=owner, is_admin=admin or owner, is_active=True, system_generated=False, credentials=[], groups=[types.SimpleNamespace(id="system-admin" if admin or owner else "system-users")])

class Auth:
    def __init__(self, users): self.users = users
    async def async_get_users(self): return self.users
    async def async_get_user_by_credentials(self, credential):
        return next((u for u in self.users if credential in u.credentials), None)
    async def async_link_user(self, account, credential):
        if await self.async_get_user_by_credentials(credential) is not None: raise Denied()
        account.credentials.append(credential)
    async def async_update_user(self, account, group_ids):
        account.groups = [types.SimpleNamespace(id=g) for g in group_ids]
        account.is_admin = "system-admin" in group_ids

class Provider:
    def __init__(self, hass): self.hass = hass
    def async_create_credentials(self, data): return types.SimpleNamespace(auth_provider_type="auth_oidc", auth_provider_id="default", data=data)
    async def async_credentials(self):
        return [c for u in self.hass.auth.users for c in u.credentials if c.auth_provider_type == "auth_oidc"]

class Request(dict):
    def __init__(self, account, data=None): super().__init__(hass_user=account);self.data=data
    async def json(self): return self.data

async def denied(operation):
    try: await operation
    except Denied: return
    raise AssertionError("unauthorized operation succeeded")

async def run():
    owner, household = user("existing-owner", owner=True), user("existing-household")
    local = types.SimpleNamespace(auth_provider_type="homeassistant", auth_provider_id=None, data={"username":"owner","password_hash":"unchanged"})
    owner.credentials.append(local)
    hass = types.SimpleNamespace(auth=Auth([owner,household]), data={})
    provider = Provider(hass)
    policy = {"issuer":"https://id.lab.home","subject":"immutable-owner-subject"}
    hass.data[binding.KEY] = {"policy":policy,"provider":provider,"lock":asyncio.Lock()}
    view = binding.OwnerBindingView(hass)
    payload = dict(policy, userId=owner.id)
    # First household SSO must never race onboarding to become the first owner.
    await denied(binding.verify_login_binding(provider,None,"household",{"role":"system-users"}))
    await denied(view.post(Request(household,dict(payload,userId=household.id))))
    await denied(view.post(Request(owner,dict(payload,subject="household-subject"))))
    assert owner.credentials == [local] and not household.is_owner
    linked = await view.post(Request(owner,payload))
    assert linked["linked"] and linked["userId"] == owner.id
    assert owner.credentials[0] is local and local.data["password_hash"] == "unchanged"
    credentials = list(owner.credentials)
    assert await view.post(Request(owner,payload)) == linked
    assert owner.credentials == credentials
    assert await view.get(Request(owner)) == linked
    # The patch updates an already existing admin's grants after IdP demotion.
    old = provider.async_create_credentials({"sub":"household"})
    household.credentials.append(old);household.is_admin=True;household.groups=[types.SimpleNamespace(id="system-admin")]
    await binding.verify_login_binding(provider,old,"household",{"role":"system-users"})
    assert not household.is_admin and not household.is_owner
    assert household.credentials == [old] and owner.credentials == credentials
    await denied(binding.verify_login_binding(provider,old,"household",{"role":"invalid"}))
    # Conflicting immutable identity may not be stolen from another account.
    owner.credentials.remove(credentials[1]);household.credentials.append(credentials[1])
    await denied(view.post(Request(owner,payload)))
    assert credentials[1] in household.credentials and owner.credentials == [local]


APP = "app-abcdefghijklmnopqrstuvwxyz.home.example"

def request(host, subject=None, query=None):
    headers = Headers({"Host": host} | ({"Stackkit-Access-Subject": subject} if subject is not None else {}))
    return types.SimpleNamespace(headers=headers, query=query or {})

class Headers(dict):
    def getall(self, name, default): return [self[name]] if name in self else default


async def tokens():
    """Under a personal app host only its person's tokens count, elsewhere nothing changes."""
    issuer = "https://id.lab.home"
    linked = lambda sub: types.SimpleNamespace(auth_provider_type="auth_oidc", auth_provider_id="default", data={"sub": binding.subject_hash(issuer, sub)})
    member, removed, local, content = user("member"), user("removed"), user("local"), user("content")
    member.credentials.append(linked("member")); removed.credentials.append(linked("removed"))
    local.credentials.append(types.SimpleNamespace(auth_provider_type="homeassistant", auth_provider_id=None, data={"username": "member"}))
    content.system_generated = True
    known = {u.id: types.SimpleNamespace(user=u, last_used_at=1) for u in (member, removed, local, content)}
    gone = []
    auth = types.SimpleNamespace(async_validate_access_token=known.get, async_create_access_token=lambda token, remote=None: "access-" + token.user.id,
                                 async_get_refresh_token=known.get, async_get_refresh_token_by_token=known.get, async_remove_refresh_token=gone.append)
    hass = types.SimpleNamespace(auth=auth, data={binding.KEY: {"policy": {"issuer": issuer, "subject": "owner"}}})
    binding.bind_app_hosts(hass)

    def works(name, signed=False):
        current = current_request.get()
        if current is not None: current.query = {"authSig": "x"} if signed else {}
        if signed: return auth.async_get_refresh_token(name) is not None
        opened = auth.async_validate_access_token(name) is not None
        try: assert auth.async_create_access_token(known[name]) == "access-" + name
        except Denied: assert not opened and auth.async_get_refresh_token_by_token(name) is None; return False
        assert opened and auth.async_get_refresh_token_by_token(name) is not None
        return True

    for elsewhere in (None, request("smart-home.home.example"), request("smart-home.home.example", "somebody"), request("app-short.home.example")):
        current_request.set(elsewhere)
        assert all(works(name) and works(name, True) for name in known)
    for host in (APP, APP.upper(), APP + ":443", APP + "."):
        current_request.set(request(host, "member"))
        assert works("member") and works("member", True) and works("content", True)
        for name in ("removed", "local", "content"): assert not works(name), name
        assert not works("removed", True) and not works("local", True)
        # Without the gate's word nobody is the person.
        for subject in (None, ""):
            current_request.set(request(host, subject))
            assert not any(works(name) for name in known)
    assert not gone
    known["removed"].last_used_at = None
    current_request.set(request(APP, "member"))
    assert not works("removed") and gone == [known["removed"]]


async def sign_ins():
    """No two open sign-ins share a code, few are open, and a code leads one person only."""
    issuer = "https://id.lab.home"
    sub = lambda name: binding.subject_hash(issuer, name)
    hass = types.SimpleNamespace(data={binding.KEY: {"policy": {"issuer": issuer, "subject": "owner"}}})
    store = binding.BoundStateStore(hass)
    await store.async_load()

    async def app(subject="owner", host=APP):
        current_request.set(request(host, subject))
        state = await store.async_create_state_from_url("https://" + host + "/auth/authorize", "172.18.0.5")
        return state, await store.async_generate_code_for_state(state)
    async def browser(name):
        current_request.set(request("smart-home.home.example"))
        state = await store.async_create_state_from_url("https://smart-home.home.example/", "172.18.0.5")
        await store.async_add_userinfo_to_state(state, {"sub": sub(name)})
        return state
    async def full(operation):
        try: await operation
        except TooMany: return
        raise AssertionError("one sign-in too many was opened")

    # A stranger fills the name; the person's sign-in that was open still works.
    mine, code = await app()
    strangers = [await app() for _ in range(binding.APP_HOST_STATES - 1)]
    await full(app())
    assert len({c for _, c in strangers} | {code}) == binding.APP_HOST_STATES
    donor = await browser("owner")
    assert await store.async_link_state_to_code(donor, code, "172.18.0.5")
    assert await store.async_is_state_ready(mine, "172.18.0.5")
    for state, _ in strangers: assert not await store.async_is_state_ready(state, "172.18.0.5")
    # The donor and the code are spent.
    assert not await store.async_link_state_to_code(donor, code, "172.18.0.5")
    assert not await store.async_link_state_to_code(await browser("owner"), code, "172.18.0.5")
    # Calls at the same time count each other.
    crowd = await asyncio.gather(*(app(host=APP.replace("abc", "cde")) for _ in range(300)), return_exceptions=True)
    assert sum(not isinstance(one, TooMany) for one in crowd) == binding.APP_HOST_STATES
    # Another name still has room, and so has the normal address.
    other, other_code = await app("member", APP.replace("abc", "bcd"))
    # A code of somebody's own name takes nobody else's sign-in.
    donor = await browser("owner")
    assert not await store.async_link_state_to_code(donor, other_code, "172.18.0.5")
    assert await store.async_link_state_to_code(await browser("member"), other_code, "172.18.0.5")
    # Two sign-ins with one code, however they came about, link to nobody.
    data = store.get_data()
    data[strangers[0][0]]["device_code"] = data[strangers[1][0]]["device_code"]
    assert not await store.async_link_state_to_code(donor, strangers[1][1], "172.18.0.5")
    # Guessing ends after a few wrong codes.
    for _ in range(20): await store.async_link_state_to_code(donor, "none", "172.18.0.5")
    assert not await store.async_link_state_to_code(donor, strangers[2][1], "172.18.0.5")
    # What has ended is dropped and makes room, and states of the version before stay readable.
    for state in data.values(): state["expiration"] = "2020-01-01T00:00:00+00:00"
    data["old"] = {"id": "old", "redirect_uri": "https://x/", "device_code": "123456", "device_code_attempts": 0, "user_details": None, "expiration": "2999-01-01T00:00:00+00:00", "ip_address": "172.18.0.5"}
    donor = await browser("member")
    assert set(data) == {"old", donor}
    assert await store.async_link_state_to_code(donor, "123456", "172.18.0.5")
    # The normal address has a limit of its own, far above a household's use.
    for _ in range(binding.OTHER_HOST_STATES): await browser("owner")
    await full(browser("owner"))
    await app()
    # One stream per sign-in: the newest.
    first = binding.take_stream("a"); second = binding.take_stream("a")
    binding.end_stream("a", first)
    assert not binding.holds_stream("a", first) and binding.holds_stream("a", second)
    binding.end_stream("a", second)
    assert not binding.STREAMS


async def main():
    for part in (run, tokens, sign_ins): await part()

asyncio.run(main())
