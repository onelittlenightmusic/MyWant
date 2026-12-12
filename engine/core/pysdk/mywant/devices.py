"""Devices — the browsers and apps connected: /api/v1/devices.

A device appears by connecting (it announces itself every thirty seconds),
so there is no create; its settings — which devices take browser work (any
of them the next errand), which sends its location — are kept on this machine.
"""

from __future__ import annotations

from typing import Optional

from .client import _q


class Devices:
    def __init__(self, client):
        self._c = client

    def list(self) -> list:
        """Each with whether it takes browser work (home), sends its location, and its characters."""
        return (self._c.request("GET", "/api/v1/devices") or {}).get("devices") or []

    def get(self, id: str) -> dict:
        return self._c.request("GET", f"/api/v1/devices/{_q(id)}")

    def forget(self, id: str) -> None:
        """Off the list, off every character, unpinned where it was pinned."""
        self._c.request("DELETE", f"/api/v1/devices/{_q(id)}")

    def settings(self) -> dict:
        return self._c.request("GET", "/api/v1/devices/settings")

    def update_settings(self, *, browser_devices: Optional[list] = None,
                        home_browser_device: Optional[str] = None,
                        active_location_device: Optional[str] = None,
                        location_want_id: Optional[str] = None) -> dict:
        """Any of them; "" unsets. browser_devices: the devices that take
        browser work, whichever asks first ([] any device);
        home_browser_device: that one alone (as before there were several)."""
        body = {}
        if browser_devices is not None:
            body["browserDevices"] = list(browser_devices)
        for k, v in (("homeBrowserDevice", home_browser_device),
                     ("activeLocationDevice", active_location_device),
                     ("locationWantId", location_want_id)):
            if v is not None:
                body[k] = v
        return self._c.request("PUT", "/api/v1/devices/settings", body)
