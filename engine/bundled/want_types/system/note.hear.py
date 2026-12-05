#!/usr/bin/env python3
"""What a note does with a murmur it heard (spec.hear): it writes it down — at
the end of its content, a line of its own: what a want on the board said
(after its name), or what was shared to it from off the board (a link, words).
Done at once, unasked: it writes only to itself. See
engine/core/want_hearer.go (append_text)."""
import json
import sys


def line_of(heard: dict) -> str:
    text = (heard.get("text") or "").strip()
    if not text:
        return ""
    who = heard.get("from_want_name") or ""
    # Shared from outside: what was shared, as it is. From a want: whose words.
    if heard.get("from_want_type") == "outside" or not who:
        return text
    return f"{who}: {text}"


def main() -> None:
    given = json.loads(sys.argv[1])
    line = line_of(given.get("heard") or {})
    if not line:
        print(json.dumps({}))
        return
    print(json.dumps({
        "do": [{"action": "append_text", "payload": {"field": "content", "text": line}}],
        "say": "メモに書き足しました",
    }, ensure_ascii=False))


if __name__ == "__main__":
    main()
