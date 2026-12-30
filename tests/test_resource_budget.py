import pytest

from scripts.history_smoke import enforce_budget


def test_resource_budget_accepts_the_exact_rss_limit():
    enforce_budget(20 * 1024, 0, 20)


@pytest.mark.parametrize("rss, swap", [(20 * 1024 + 1, 0), (12 * 1024, 1)])
def test_resource_budget_rejects_excess_memory_or_any_swap(rss, swap):
    with pytest.raises(SystemExit, match="Resource budget exceeded"):
        enforce_budget(rss, swap, 20)
