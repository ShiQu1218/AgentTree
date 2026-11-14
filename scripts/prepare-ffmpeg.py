"""Prepare the pinned static Windows FFmpeg payload; no runtime downloads."""
import argparse
import hashlib
from pathlib import Path
import tempfile
import urllib.request
import zipfile

VERSION = "9.0.2"
URL = f"https://www.gyan.dev/ffmpeg/builds/packages/ffmpeg-{VERSION}-essentials_build.zip"
SHA256 = "60f467265b1e312373dbcd92200c2618a74850f98d3d078e94296bb3fa2047ba"
ROOT = Path(__file__).resolve().parents[1]


def prepare(archive, output, expected=SHA256):
    with archive.open("rb") as stream:
        actual = hashlib.file_digest(stream, "sha256").hexdigest()
    if actual != expected:
        raise ValueError("FFmpeg archive SHA-256 mismatch")
    with zipfile.ZipFile(archive) as source:
        selected = {}
        for item in source.infolist():
            name = item.filename
            if name.endswith("/bin/ffmpeg.exe"):
                selected["ffmpeg.exe"] = source.read(item)
            elif name.endswith("/LICENSE") or name.endswith("/LICENSE.txt"):
                selected["LICENSE.txt"] = source.read(item)
            elif name.endswith("/README.txt"):
                selected["README.txt"] = source.read(item)
        if set(selected) != {"ffmpeg.exe", "LICENSE.txt", "README.txt"}:
            raise ValueError("FFmpeg archive is missing the static executable or notices")
        selected["NOTICE.txt"] = (
            f"FFmpeg {VERSION}, static GPLv3 build by Gyan Doshi\n"
            f"Binary archive: {URL}\nSHA256: {SHA256}\n"
            f"FFmpeg source: https://ffmpeg.org/releases/ffmpeg-{VERSION}.tar.xz\n"
            "Build configuration and linked libraries: run ffmpeg.exe -buildconf\n"
            "Upstream build information/dependency list: https://www.gyan.dev/ffmpeg/builds/\n"
            "AgentTree does not modify this executable. See LICENSE.txt and README.txt.\n"
        ).encode()
        output.parent.mkdir(parents=True, exist_ok=True)
        with zipfile.ZipFile(output, "w", compression=zipfile.ZIP_DEFLATED, compresslevel=6) as target:
            for name, data in selected.items():
                info = zipfile.ZipInfo(name)
                info.compress_type = zipfile.ZIP_DEFLATED
                target.writestr(info, data)


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--archive", type=Path)
    args = parser.parse_args()
    output = ROOT / "internal/ffmpeg/payload/windows-amd64.zip"
    with tempfile.TemporaryDirectory(prefix="agenttree-ffmpeg-") as temp:
        archive = args.archive or Path(temp) / "ffmpeg.zip"
        if not args.archive:
            with urllib.request.urlopen(URL, timeout=60) as response, archive.open("wb") as dest:
                size = 0
                while chunk := response.read(1024 * 1024):
                    size += len(chunk)
                    if size > 256 * 1024 * 1024:
                        raise ValueError("FFmpeg archive exceeds size limit")
                    dest.write(chunk)
        prepare(archive, output)
    print(f"Prepared {output.name}: {output.stat().st_size} bytes")


if __name__ == "__main__":
    main()
