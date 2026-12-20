#!/usr/bin/env python3
"""What Gmail says when someone stands on it, and in its news: how many are
unread and from whom the newest is — from its state as it is now, never the
list's length (it keeps only the newest twenty). Short: read in 5 seconds.
See engine/core/want_voice.go for how a voice script is run."""
import json
import sys


def line(state: dict) -> str:
    try:
        count = int(state.get("count") or 0)
    except (TypeError, ValueError):
        count = 0
    if count <= 0:
        return "新しいメールはないよ"
    sender = str(state.get("first_sender") or "").strip()
    if len(sender) > 12:
        sender = sender[:12] + "…"
    return f"未読{count}通。新しいのは{sender}から" if sender else f"未読{count}通あるよ"


def main() -> None:
    data = json.loads(sys.argv[1]) if len(sys.argv) > 1 else {}
    state = data.get("state") or {}
    if (state.get("gmail_status") or "") == "waiting_auth":
        print(json.dumps({"say": "Gmail の許可を待ってるよ"}, ensure_ascii=False))
        return
    print(json.dumps({"say": line(state), "mood": "calm"}, ensure_ascii=False))


if __name__ == "__main__":
    main()
