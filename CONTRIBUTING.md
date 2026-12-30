# Contributing

Use Python 3.11 or newer on Linux. Install the project and run its checks in a
virtual environment.

```sh
python -m pip install -e '.[test]'
ruff check .
ruff format --check .
python -m pytest -q
```

Describe the behavior you changed and the systems you tested. Report actual
measurements and name the platform. Keep commits focused and write public
documentation in English. Exclude credentials, device names, configuration
overrides and private development notes.
