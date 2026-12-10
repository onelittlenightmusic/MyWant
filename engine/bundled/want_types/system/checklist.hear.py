#!/usr/bin/env python3
"""What a checklist does with a murmur it heard (spec.hear).

Shared to it from off the board (spec.hear any-outside: the person's own
share, from another app) — put on the list at once, unasked: each line of the
words an item (a list shared from a notes app is a list here), or — a link —
one item, its words and the link.

From a want on the board: the things the speaker advised taking along (advice
of kind "bring") that are not on the list yet, each proposed as an item —
asked of the person, not added.

See engine/core/want_hearer.go for how a hear script is run."""
import json
import sys
import time


def shared_items(heard: dict) -> list:
    """The items a share from outside makes: a link's words and the link as
    one; else each line of the words."""
    fields = heard.get("fields") or {}
    text = str(fields.get("text") or "").strip()
    url = str(fields.get("url") or "").strip()
    if not text and not url:
        text = str(heard.get("text") or "").strip()
    if url:
        words = " ".join(line.strip() for line in text.splitlines() if line.strip())
        return [f"{words} {url}".strip() if url not in words else words]
    out = []
    for line in text.splitlines():
        # A list's own marks are not the item: 「- 牛乳」「・卵」「1. パン」.
        line = line.strip().lstrip("-・*•□☐✓✔ ").strip()
        if line[:1].isdigit():
            head, _, rest = line.partition(" ")
            if head.rstrip(".)、").isdigit() and rest:
                line = rest.strip()
        if line:
            out.append(line)
    return out


def main() -> None:
    given = json.loads(sys.argv[1])
    want = given.get("want") or {}
    heard = given.get("heard") or {}
    items = (want.get("state") or {}).get("items") or []
    if isinstance(items, str):
        try:
            items = json.loads(items)
        except ValueError:
            items = []
    # An item is {id, text, done}, or — as a list is first given — its text.
    have = {str(i.get("text", "") if isinstance(i, dict) else i).strip() for i in items}

    if heard.get("from_want_type") == "outside":
        do, added = [], []
        for text in shared_items(heard):
            if text in have:
                continue
            have.add(text)
            do.append({"action": "append_item", "payload": {
                "field": "items",
                "value": {"id": f"item-{int(time.time() * 1000)}-{len(do)}", "text": text, "done": False},
            }})
            added.append(text)
        out = {"do": do}
        if added:
            out["say"] = (f"「{added[0]}」を足しました" if len(added) == 1
                          else f"{len(added)} 件をリストに足しました")
        else:
            out["say"] = "もうリストにあります"
        print(json.dumps(out, ensure_ascii=False))
        return

    proposals = []
    for advice in heard.get("advice") or []:
        if advice.get("kind") != "bring":
            continue
        item = str(advice.get("item", "")).strip()
        if not item or item in have:
            continue
        why = str(advice.get("why", "")).strip()
        who = heard.get("from_want_name") or "天気"
        reason = f"「{who}」によると{why}。" if why else f"「{who}」からの話です。"
        proposals.append({
            "id": "add_item",
            "action": "append",
            "field": "items",
            "value": {"id": f"item-{int(time.time() * 1000)}-{len(proposals)}", "text": item, "done": False},
            "ask": f"{reason}「{want.get('name', 'チェックリスト')}」に「{item}」を足しますか？",
            "why": why,
        })
        have.add(item)

    out = {"proposals": proposals}
    if proposals:
        out["say"] = "、".join(p["value"]["text"] for p in proposals) + "、持っていく？"
    print(json.dumps(out, ensure_ascii=False))


if __name__ == "__main__":
    main()
