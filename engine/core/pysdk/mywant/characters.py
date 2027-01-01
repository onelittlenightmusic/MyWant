"""Characters — who moves on the board: /api/v1/characters."""

from __future__ import annotations

from typing import Any, Iterable, Optional, Union

from .client import _csv, _q, _send


def _document(metadata: dict, spec: dict) -> dict:
    return {"apiVersion": "mywant.io/v1", "kind": "Character", "metadata": metadata, "spec": spec}


class Characters:
    def __init__(self, client):
        self._c = client

    def list(self) -> list:
        """Every one, as a Character document: metadata, spec, status."""
        return self._c.request("GET", "/api/v1/characters").get("items") or []

    def get(self, id: str) -> dict:
        return self._c.request("GET", f"/api/v1/characters/{_q(id)}")

    def create(self, name: str, *, labels: Optional[dict] = None, **spec: Any) -> dict:
        """Their spec: avatar, color, shape, about, watch, …"""
        return self._c.request("POST", "/api/v1/characters", _document({"name": name, "labels": labels or {}}, spec))

    def update(self, id: str, *, name: Optional[str] = None, labels: Optional[dict] = None, **spec: Any) -> dict:
        """What is given of their spec, laid on it; None takes away, the rest is left as it is."""
        metadata = {"id": id}
        if name is not None:
            metadata["name"] = name
        if labels is not None:
            metadata["labels"] = labels
        return self._c.request("POST", "/api/v1/characters/apply", _document(metadata, spec))

    def apply(self, document: dict) -> dict:
        """Lay a Character document on the one it names (by id, else by name), or make one."""
        return self._c.request("POST", "/api/v1/characters/apply", document)

    def delete(self, *ids: str) -> Any:
        """One, or several in one request."""
        if len(ids) == 1:
            return self._c.request("DELETE", f"/api/v1/characters/{_q(ids[0])}")
        return self._c.request("DELETE", "/api/v1/characters", query={"ids": _csv(ids)})

    def set_label(self, id: str, key: str, value: str) -> dict:
        return self._c.request("POST", f"/api/v1/characters/{_q(id)}/labels", {"key": key, "value": value})

    def remove_label(self, id: str, key: str) -> dict:
        return self._c.request("DELETE", f"/api/v1/characters/{_q(id)}/labels/{_q(key)}")

    def export(self, ids: Optional[Iterable[str]] = None) -> str:
        """As YAML; all, or these."""
        query = {"ids": _csv(ids)} if ids else None
        return self._c.request("POST", "/api/v1/characters/export", query=query, text=True)

    def import_(self, data: Union[str, list]) -> list:
        """One of an id already here is updated; any other is added. Their ids."""
        return (_send(self._c, "POST", "/api/v1/characters/import", data) or {}).get("imported") or []
