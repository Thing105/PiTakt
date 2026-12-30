"""Evaluate sensor and utilization rules using monotonic sample times."""

from collections import namedtuple
from math import isfinite

METRICS = {
    "temperature": "temperature",
    "critical": "temperature",
    "cpu": "cpu",
    "ram": "ram",
    "swap": "swap",
    "disk": "disk",
    "voltage": "voltage",
    "throttle": "throttle",
}


AlertEvent = namedtuple("AlertEvent", ("rule", "recovered", "value"))


class RuleState:
    __slots__ = ("above_since", "active", "last_open")

    def __init__(self):
        self.above_since = None
        self.active = False
        self.last_open = None

    def observe(self, rule, value, now, recovery):
        threshold = rule["threshold"]
        if value is None:
            self.above_since = None
            return None

        if self.active:
            if value < threshold and value <= threshold - rule["hysteresis"]:
                self.active = False
                return "recovered" if recovery else None
            return None

        if value < threshold:
            self.above_since = None
            return None

        if self.above_since is None:
            self.above_since = now
        if now - self.above_since < rule["duration"]:
            return None
        if self.last_open is not None and now - self.last_open < rule["cooldown"]:
            return None

        self.active = True
        self.last_open = now
        self.above_since = None
        return "opened"


class AlertRules:
    def __init__(self, rules, recovery, interval):
        self.rules = {
            key: rule
            for key, rule in rules.items()
            if rule["enabled"] and key in METRICS
        }
        self.state = {key: RuleState() for key in self.rules}
        self.recovery = recovery
        self.max_gap = interval * 2
        self.last_sample = None

    def evaluate(self, snapshot, now):
        if self.last_sample is not None and now - self.last_sample > self.max_gap:
            for state in self.state.values():
                state.above_since = None
        self.last_sample = now
        events = []
        for key, rule in self.rules.items():
            value = snapshot.get(METRICS[key])
            if not isinstance(value, (int, float)) or not isfinite(value):
                value = None
            if key == "swap" and not snapshot.get("swap_total"):
                value = None
            outcome = self.state[key].observe(rule, value, now, self.recovery)
            if outcome:
                events.append(AlertEvent(key, outcome == "recovered", value))
        return events
