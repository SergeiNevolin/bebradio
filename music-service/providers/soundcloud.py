import hashlib
import json
import logging
import secrets
import subprocess
import time
from pathlib import Path
from typing import Optional
from urllib.parse import urlparse

from config import Settings

log = logging.getLogger(__name__)


class SoundCloudProvider:
    name = "soundcloud"

    def __init__(self, settings: Settings) -> None:
        self._common_args = ["yt-dlp"]

    @staticmethod
    def matches_url(url: str) -> bool:
        host = (urlparse(url or "").hostname or "").lower()
        return host == "soundcloud.com" or host.endswith(".soundcloud.com")

    @classmethod
    def media_id(cls, provider_item_id: str) -> str:
        digest = hashlib.sha256(f"{cls.name}:{provider_item_id}".encode()).hexdigest()
        return f"media_{digest[:32]}"

    @staticmethod
    def _thumbnail(data: dict) -> str:
        if data.get("thumbnail"):
            return data["thumbnail"]
        for thumbnail in reversed(data.get("thumbnails") or []):
            if isinstance(thumbnail, dict) and thumbnail.get("url"):
                return thumbnail["url"]
        return ""

    @classmethod
    def _item(cls, data: dict, *, row_id: str, source_url: str) -> dict:
        return {
            "id": row_id,
            "media_id": cls.media_id(str(data.get("id", ""))),
            "source": cls.name,
            "title": data.get("title", "Unknown"),
            "artist": data.get("uploader") or data.get("creator") or "Unknown",
            "thumbnail": cls._thumbnail(data),
            "duration": data.get("duration", 0) or 0,
            "url": source_url,
            "source_url": source_url,
        }

    def _run(self, args: list[str], timeout: int = 60) -> Optional[subprocess.CompletedProcess]:
        for attempt in range(2):
            try:
                result = subprocess.run(args, capture_output=True, text=True, timeout=timeout)
                if result.returncode == 0:
                    return result
                if attempt == 0:
                    time.sleep(2)
            except (subprocess.TimeoutExpired, OSError):
                if attempt == 1:
                    log.exception("yt-dlp SoundCloud failed")
        return None

    def resolve(self, url: str) -> Optional[dict]:
        result = self._run([
            *self._common_args, "--dump-json", "--no-download", "--no-playlist", url,
        ], 75)
        if not result:
            return None
        try:
            data = json.loads(result.stdout)
        except json.JSONDecodeError:
            return None
        if not data.get("id"):
            return None
        source_url = data.get("webpage_url") or url
        item = self._item(data, row_id=secrets.token_hex(4), source_url=source_url)
        if not item["thumbnail"]:
            item["thumbnail"] = ""
        return item

    def search(self, query: str, limit: int) -> list[dict]:
        result = self._run([
            *self._common_args, f"scsearch{limit}:{query}",
            "--dump-json", "--no-download", "--flat-playlist",
        ], 45)
        if not result:
            return []
        items = []
        for line in result.stdout.strip().splitlines():
            try:
                data = json.loads(line)
            except json.JSONDecodeError:
                continue
            if not data.get("id"):
                continue
            source_url = data.get("webpage_url") or data.get("url") or ""
            if not source_url:
                continue
            media_id = self.media_id(str(data["id"]))
            item = self._item(data, row_id=media_id, source_url=source_url)
            items.append(item)
        return items[:limit]

    def download(self, source_url: str, output_path: Path) -> bool:
        audio_tmpl = str(output_path.with_suffix(".%(ext)s"))
        return bool(self._run([
            *self._common_args, "-f", "bestaudio/best", "--no-playlist",
            "-o", audio_tmpl, source_url,
        ], 120))
