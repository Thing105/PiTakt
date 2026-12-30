from pitakt.alerts import AlertEvent, AlertRules


def rule(threshold=80, **changes):
    return (
        dict(enabled=True, threshold=threshold, duration=0, cooldown=30, hysteresis=5)
        | changes
    )


def test_duration_hysteresis_and_recovery():
    rules = AlertRules({"cpu": rule(duration=10)}, recovery=True, interval=5)
    assert rules.evaluate({"cpu": 85}, 0) == []
    assert rules.evaluate({"cpu": 80}, 5) == []
    assert rules.evaluate({"cpu": 82}, 10) == [AlertEvent("cpu", False, 82)]
    assert rules.evaluate({"cpu": 77}, 15) == []
    assert rules.evaluate({"cpu": 75}, 20) == [AlertEvent("cpu", True, 75)]
    assert rules.evaluate({"cpu": 75}, 25) == []


def test_no_repeat_and_reopen_after_cooldown():
    rules = AlertRules({"ram": rule()}, recovery=True, interval=5)
    assert rules.evaluate({"ram": 90}, 0) == [AlertEvent("ram", False, 90)]
    assert rules.evaluate({"ram": 90}, 30) == []
    assert rules.evaluate({"ram": 70}, 31) == [AlertEvent("ram", True, 70)]
    assert rules.evaluate({"ram": 90}, 32) == [AlertEvent("ram", False, 90)]
    assert rules.evaluate({"ram": 70}, 35) == [AlertEvent("ram", True, 70)]
    assert rules.evaluate({"ram": 90}, 40) == []
    assert rules.evaluate({"ram": 90}, 62) == [AlertEvent("ram", False, 90)]


def test_missing_samples_reset_duration_without_clearing_open_alarm():
    rules = AlertRules({"cpu": rule(duration=10)}, recovery=True, interval=5)
    assert rules.evaluate({"cpu": 95}, 0) == []
    assert rules.evaluate({"cpu": 95}, 20) == []
    assert rules.evaluate({"cpu": float("nan")}, 25) == []
    assert rules.evaluate({"cpu": 95}, 30) == []
    assert rules.evaluate({"cpu": 95}, 40) == [AlertEvent("cpu", False, 95)]
    assert rules.evaluate({}, 45) == []
    assert rules.evaluate({"cpu": 30}, 50) == [AlertEvent("cpu", True, 30)]


def test_dip_below_threshold_restarts_minimum_duration():
    rules = AlertRules({"disk": rule(duration=10)}, recovery=True, interval=5)
    assert rules.evaluate({"disk": 90}, 0) == []
    assert rules.evaluate({"disk": 79}, 5) == []
    assert rules.evaluate({"disk": 90}, 10) == []
    assert rules.evaluate({"disk": 90}, 15) == []
    assert rules.evaluate({"disk": 90}, 20) == [AlertEvent("disk", False, 90)]


def test_temperature_levels_and_disabled_recovery():
    rules = AlertRules(
        {"temperature": rule(70), "critical": rule(80), "cpu": rule(enabled=False)},
        recovery=False,
        interval=5,
    )
    assert rules.evaluate({"cpu": 100, "temperature": 70}, 0) == [
        AlertEvent("temperature", False, 70)
    ]
    assert rules.evaluate({"temperature": 85}, 5) == [AlertEvent("critical", False, 85)]
    assert rules.evaluate({"temperature": 64}, 10) == []
    assert rules.evaluate({"temperature": 85}, 40) == [
        AlertEvent("temperature", False, 85),
        AlertEvent("critical", False, 85),
    ]


def test_firmware_and_swap_with_no_capacity():
    rules = AlertRules(
        {
            "voltage": rule(1, hysteresis=0),
            "throttle": rule(1, hysteresis=0),
            "swap": rule(),
        },
        recovery=True,
        interval=5,
    )
    assert rules.evaluate(
        {"voltage": True, "throttle": None, "swap": 95, "swap_total": 0}, 0
    ) == [AlertEvent("voltage", False, True)]
    assert rules.evaluate(
        {"voltage": False, "throttle": True, "swap": 95, "swap_total": 1024}, 5
    ) == [
        AlertEvent("voltage", True, False),
        AlertEvent("throttle", False, True),
        AlertEvent("swap", False, 95),
    ]
