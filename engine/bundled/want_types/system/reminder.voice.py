#!/usr/bin/env python3
"""What a reminder says: its message, when it is time — so whoever hears it
(a character's mind listening for reminders, spec.hear) hears what it was set
to remind of, not only that it went off.

- Its news (delivered, approved): the message itself.
- Ran out with nobody answering: the message, and that nobody answered.
- Rejected: nothing.
- Standing on it before it is time: the message, and how long until.

See engine/core/want_voice.go for how a voice script is run.
"""
import json
import sys


def flat(state: dict) -> dict:
    """The want's state, its labels (current, goal, …) folded away."""
    out = dict(state)
    for label in ("current", "goal", "plan", "internal"):
        if isinstance(state.get(label), dict):
            out.update(state[label])
    return out


def main() -> None:
    data = json.loads(sys.argv[1]) if len(sys.argv) > 1 else {}
    params = data.get("params") or {}
    s = flat(data.get("state") or {})
    msg = str(params.get("message") or "").strip()
    event = data.get("event") or {}
    result = str(event.get("result") or s.get("reaction_result") or "")
    say, mood = None, "calm"
    if not msg:
        pass
    elif event.get("kind") == "output" or result:
        if result == "timeout":
            say, mood = f"「{msg}」…反応がないまま時間切れになったよ", "worried"
        elif result != "rejected":
            say, mood = msg, "eager"
    else:
        left = str(s.get("time_remaining") or "")
        say = f"{left}後に「{msg}」って知らせるね" if left and left != "0s" else msg
    out = {"say": say}
    if say:
        out["mood"] = mood
    print(json.dumps(out, ensure_ascii=False))


if __name__ == "__main__":
    main()
