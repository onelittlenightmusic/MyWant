#!/usr/bin/env python3
"""What a reminder does with a murmur it heard (spec.hear): for each item with
a time that came (change: added — a reservation made), it asks when to be
reminded — 30 minutes, an hour or a day before, any of them (an hour
recommended); for each that went (removed — cancelled), whether to take away
the reminders it made for it (yes recommended). Asked of the person through
the robot, together, about the item: "お任せ" takes the recommendations.
Whatever type said it: the item's set labels (time, place) and key are all it
reads. See engine/core/want_hearer.go and engine/server/asks.go."""
import json
import sys
from datetime import datetime, timezone

# When to be reminded: its label, the reminder's ahead, and whether it is
# the one recommended.
AHEADS = [("30分前", "30 minutes", False), ("1時間前", "60 minutes", True), ("前日", "1 day", False)]


def when(label):
    try:
        t = datetime.fromisoformat(label)
    except (TypeError, ValueError):
        return None
    return t if t.tzinfo else None  # a reminder needs an instant


def main() -> None:
    given = json.loads(sys.argv[1])
    heard = given.get("heard") or {}
    who = heard.get("from_want_name") or "予定"
    now = datetime.now(timezone.utc)
    proposals = []
    topics = []
    for change in heard.get("change") or []:
        for item in change.get("items") or []:
            labels = item.get("labels") or {}
            t = when(labels.get("time"))
            key = item.get("key")
            if t is None or not key:
                continue
            place = labels.get("place") or ""
            at = t.strftime("%-m/%-d %H:%M")
            what = f"{place}の{at}" if place else at
            if change.get("kind") == "added" and t > now:
                choices = [{
                    "label": label,
                    "action": "create_want",
                    "about": key,
                    "want": {
                        "type": "reminder",
                        "name": f"{what}のリマインダー（{label}）",
                        "params": {"message": f"{what}（{who}）", "event_time": t.isoformat(),
                                   "ahead": ahead, "require_reaction": False},
                    },
                } for label, ahead, _ in AHEADS]
                proposals.append({
                    "id": "remind",
                    "ask": f"「{who}」に{what}が入りました。いつリマインドしますか？",
                    "choices": choices + [{"label": "いらない"}],
                    "multi": True,
                    "recommended": [label for label, _, rec in AHEADS if rec],
                })
                topics.append(what)
            elif change.get("kind") == "removed":
                proposals.append({
                    "id": "remove_reminder",
                    "action": "delete_wants",
                    "about": key,
                    "ask": f"「{who}」の{what}がなくなりました。そのリマインダーを消しますか？",
                    "recommended": ["はい"],
                })
                topics.append(what)
    out = {"proposals": proposals}
    if proposals:
        out["topic"] = "、".join(dict.fromkeys(topics)) + "のリマインダー"
        out["say"] = "リマインダー、どうする？"
    print(json.dumps(out, ensure_ascii=False))


if __name__ == "__main__":
    main()
