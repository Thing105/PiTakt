"""Run the binary bundled in the platform-specific pip wheel."""

import os
import sys
from pathlib import Path


def main():
    directory = Path(__file__).resolve().parent
    os.environ["PITAKT_ASSETS_DIR"] = str(directory / "static")
    executable = directory / "pitakt"
    os.execv(executable, ["pitakt-native", *sys.argv[1:]])
