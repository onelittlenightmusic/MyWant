#!/usr/bin/env python3
"""What a date_and_time want says when someone stands on it: the time it
holds — now, for a live clock (`now` on), else the date and time chosen.
Hours and minutes, not seconds: the line is kept until the want changes, and
the seconds are volatile (not a change), so a second said would be stale by
the time it was heard again.
See engine/core/want_voice.go for how a voice script is run."""
import json
import sys
from datetime import date

WEEKDAYS = "月火水木金土日"


def as_int(value):
    try:
        return int(value)
    except (TypeError, ValueError):
        return None


def clock(hour: int, minute: int) -> str:
    """15時ちょうど, 9時5分."""
    return f"{hour}時ちょうど" if minute == 0 else f"{hour}時{minute}分"


def day(text: str) -> str:
    """2026-12-14 → 12月14日(月); a year not this one is said too."""
    try:
        d = date.fromisoformat(text)
    except (TypeError, ValueError):
        return ""
    year = "" if d.year == date.today().year else f"{d.year}年"
    return f"{year}{d.month}月{d.day}日({WEEKDAYS[d.weekday()]})"


def line(state: dict, params: dict) -> str:
    hour, minute = as_int(state.get("hour")), as_int(state.get("minute"))
    if hour is None or minute is None:
        return ""
    when = clock(hour, minute)
    zone = params.get("time_zone") or ""
    # A clock in another zone says which: 「America/New_York」 → New_York.
    where = zone.rsplit("/", 1)[-1].replace("_", " ") if zone and zone != "Asia/Tokyo" else ""
    if params.get("now") in (True, "true", "True"):
        return f"{where}は今{when}だよ" if where else f"今{when}だよ"
    on = day(state.get("date") or "")
    if not on and not state.get("datetime"):
        return ""
    head = f"{where}の" if where else ""
    return f"{head}{on} {when}だよ" if on else f"{head}{when}だよ"


def main() -> None:
    want = json.loads(sys.argv[1])
    # News (a new answer) is left as it is: a clock's answer changes every
    # minute, and a notice for each would be noise.
    if want.get("event"):
        print(json.dumps({"say": None}))
        return
    said = line(want.get("state") or {}, want.get("params") or {})
    print(json.dumps({"say": said or None}, ensure_ascii=False))


if __name__ == "__main__":
    main()
