#!/usr/bin/env python3
"""What a bed says: someone going to sleep in it (its news: slept), else what
it does for whoever lies in it. Short — read in 5 seconds. See
engine/core/want_voice.go for how a voice script is run."""
import json
import sys


def main() -> None:
    data = json.loads(sys.argv[1]) if len(sys.argv) > 1 else {}
    state = data.get("state") or {}
    on = state.get("characters") or []
    if (data.get("event") or {}).get("kind") == "output":
        say = "おやすみ。通知は止めておくね" if on else None
    elif on:
        say = "ぐっすり寝てるよ"
    else:
        say = "おやすみ、通知はなくなるよ"
    print(json.dumps({"say": say, "mood": "calm"}, ensure_ascii=False))


if __name__ == "__main__":
    main()
