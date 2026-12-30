import base64
import csv
import hashlib
import io
import struct
import zipfile

import pytest

from scripts.build_native_wheel import build


def sample_elf(path, machine):
    data = bytearray(64)
    data[:6] = b"\x7fELF\x02\x01"
    struct.pack_into("<H", data, 18, machine)
    path.write_bytes(data)
    return path


def test_platform_wheel_metadata_and_record(tmp_path):
    binary = sample_elf(tmp_path / "input", 183)
    wheel = build(binary, "arm64", tmp_path, {"LICENSE": b"sample"})
    assert wheel.name.endswith("-py3-none-linux_aarch64.whl")
    with zipfile.ZipFile(wheel) as archive:
        binary_info = archive.getinfo("pitakt_native/pitakt")
        assert (binary_info.external_attr >> 16) & 0o777 == 0o755
        record = next(name for name in archive.namelist() if name.endswith("/RECORD"))
        rows = list(csv.reader(io.StringIO(archive.read(record).decode())))
        assert {row[0] for row in rows} == set(archive.namelist())
        for path, digest, length in rows:
            if path != record:
                payload = archive.read(path)
                expected = (
                    base64.urlsafe_b64encode(hashlib.sha256(payload).digest())
                    .decode()
                    .rstrip("=")
                )
                assert digest == "sha256=" + expected
                assert int(length) == len(payload)
        assert any(path.endswith("/licenses/LICENSE") for path in archive.namelist())


def test_platform_wheel_rejects_mismatched_binary(tmp_path):
    binary = sample_elf(tmp_path / "input", 62)
    with pytest.raises(ValueError, match="ELF binary for arm64"):
        build(binary, "arm64", tmp_path, {"LICENSE": b"sample"})
