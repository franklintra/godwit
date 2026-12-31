#!/usr/bin/env -S uv run --quiet --script
# /// script
# requires-python = ">=3.11"
# dependencies = ["pyjwt[crypto]"]
# ///
"""Creates (or replaces) Godwit's development profiles in team PR275K8GK8.

The account belongs to someone else: every item made here is named "godwit ...",
so that its holder can find it and revoke it, and nothing with another name is
changed. It uses the App Store Connect key and the development certificate of
~/Developer/iphone-signing (the same team).

It creates the App IDs that are missing (Push Notifications on the app's), then
the profiles "godwit app", "godwit widgets", "godwit share" and "godwit notify"
in Tools/profiles/. The keychain groups need nothing: a profile grants every
group of the team.

Devices: the iPhone (DEVICE_UDID in iphone-signing/.env), the iPad, those of the
current profiles, and every UDID on the command line. A device the team does not
have is registered first; it takes one of the account's 100 places for a year.

    Tools/provision.py [UDID ...]
"""

import base64
import plistlib
import subprocess
import sys
from pathlib import Path
from urllib.parse import quote

SIGNING = Path.home() / "Developer/iphone-signing"
sys.path.insert(0, str(SIGNING / "scripts"))
from asc import load_env, request  # noqa: E402

OUT = Path(__file__).resolve().parent / "profiles"
IPAD = "00008122-0019456202F1001C"
# App ID, name of the App ID and of its profile, file.
TARGETS = [
    ("org.tranie.godwit", "godwit app", "app"),
    ("org.tranie.godwit.widgets", "godwit widgets", "widgets"),
    ("org.tranie.godwit.share", "godwit share", "share"),
    ("org.tranie.godwit.notify", "godwit notify", "notify"),
]
CAPABILITIES = {"org.tranie.godwit": ["PUSH_NOTIFICATIONS"]}


def api(method, path, body=None):
    status, data = request(method, path, body)
    if status >= 400:
        sys.exit(f"{method} {path.split('?')[0]}: error {status}: {data}")
    return data


def certificate_id():
    serial = subprocess.run(
        ["openssl", "x509", "-inform", "DER", "-in", SIGNING / "certs/dev.cer", "-noout", "-serial"],
        capture_output=True, text=True, check=True,
    ).stdout.strip().split("=")[1]
    for cert in api("GET", "/v1/certificates?limit=200")["data"]:
        if cert["attributes"]["serialNumber"].upper() == serial.upper():
            return cert["id"]
    sys.exit("certs/dev.cer of iphone-signing is not on the account: run its scripts/provision.py")


def bundle_id(identifier, name):
    # The filter also gives identifiers that only start like this one.
    for b in api("GET", f"/v1/bundleIds?filter[identifier]={identifier}&limit=200")["data"]:
        if b["attributes"]["identifier"] == identifier:
            return b["id"]
    body = {"data": {"type": "bundleIds", "attributes": {"identifier": identifier, "name": name, "platform": "IOS"}}}
    created = api("POST", "/v1/bundleIds", body)["data"]
    print(f"{identifier}: App ID created ({created['id']})")
    return created["id"]


def ensure_capabilities(bundle, identifier):
    wanted = CAPABILITIES.get(identifier, [])
    if not wanted:
        return
    have = {c["attributes"]["capabilityType"] for c in api("GET", f"/v1/bundleIds/{bundle}/bundleIdCapabilities")["data"]}
    for capability in wanted:
        if capability in have:
            continue
        api("POST", "/v1/bundleIdCapabilities", {"data": {
            "type": "bundleIdCapabilities",
            "attributes": {"capabilityType": capability},
            "relationships": {"bundleId": {"data": {"type": "bundleIds", "id": bundle}}},
        }})
        print(f"{identifier}: added {capability}")


def device_id(udid):
    for d in api("GET", f"/v1/devices?filter[udid]={udid}")["data"]:
        if d["attributes"]["udid"].upper() == udid.upper():
            return d["id"]
    name = f"godwit {udid[:8]}"
    body = {"data": {"type": "devices", "attributes": {"name": name, "udid": udid, "platform": "IOS"}}}
    device = api("POST", "/v1/devices", body)["data"]
    print(f"device {udid}: registered ({name})")
    return device["id"]


def current_udids():
    path = OUT / "app.mobileprovision"
    if not path.exists():
        return []
    plist = subprocess.run(["security", "cms", "-D", "-i", path], capture_output=True, check=True).stdout
    return plistlib.loads(plist).get("ProvisionedDevices", [])


def make_profile(name, bundle, cert, devices):
    for p in api("GET", f"/v1/profiles?filter[name]={quote(name)}&limit=200")["data"]:
        if p["attributes"]["name"] == name:
            api("DELETE", f"/v1/profiles/{p['id']}")
    return api("POST", "/v1/profiles", {"data": {
        "type": "profiles",
        "attributes": {"name": name, "profileType": "IOS_APP_DEVELOPMENT"},
        "relationships": {
            "bundleId": {"data": {"type": "bundleIds", "id": bundle}},
            "certificates": {"data": [{"type": "certificates", "id": cert}]},
            "devices": {"data": [{"type": "devices", "id": device} for device in devices]},
        },
    }})["data"]


if __name__ == "__main__":
    udids = list(dict.fromkeys([load_env()["DEVICE_UDID"], IPAD, *current_udids(), *sys.argv[1:]]))
    cert, devices = certificate_id(), [device_id(udid) for udid in udids]
    print(f"{len(devices)} devices")
    OUT.mkdir(exist_ok=True)
    for identifier, name, slug in TARGETS:
        bundle = bundle_id(identifier, name)
        ensure_capabilities(bundle, identifier)
        profile = make_profile(name, bundle, cert, devices)
        (OUT / f"{slug}.mobileprovision").write_bytes(base64.b64decode(profile["attributes"]["profileContent"]))
        print(f"{name}: expires {profile['attributes']['expirationDate']}")
