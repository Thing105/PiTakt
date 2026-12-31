# Contributing

Use Python 3.11 or newer on Linux. Install the project and run its checks in a
virtual environment.

```sh
python -m pip install -e '.[test]'
ruff check .
ruff format --check .
python -m pytest -q
```

For dashboard changes, run the Chromium checks with both history settings.

```sh
python -m pip install '.[browser]'
python -m playwright install --with-deps chromium --only-shell
python scripts/browser_smoke.py --quick
python scripts/browser_smoke.py --quick --history --ntfy
```

Describe the behavior you changed and the systems you tested. Report actual
measurements and name the platform. Keep commits focused and write public
documentation in English. Exclude credentials, device names, configuration
overrides and private development notes.
