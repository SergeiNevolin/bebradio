import hashlib
import logging
import re
import secrets
from pathlib import Path
from typing import Optional
from urllib.parse import urlparse

from config import Settings

log = logging.getLogger(__name__)

_TRACK_ID_RE = re.compile(r"/track/(\d+)")


class ZvukProvider:
    name = "zvuk"

    def __init__(self, settings: Settings) -> None:
        self._token = (settings.zvuk_token or "").strip()

    @property
    def configured(self) -> bool:
        return bool(self._token)

    @staticmethod
    def matches_url(url: str) -> bool:
        host = (urlparse(url or "").hostname or "").lower()
        return (
            host in ("zvuk.com", "sber.fm")
            or host.endswith(".zvuk.com")
            or host.endswith(".sber.fm")
        )

    @staticmethod
    def provider_item_id(url: str) -> str:
        match = _TRACK_ID_RE.search(url or "")
        return match.group(1) if match else ""

    @classmethod
    def media_id(cls, provider_item_id: str) -> str:
        digest = hashlib.sha256(f"{cls.name}:{provider_item_id}".encode()).hexdigest()
        return f"media_{digest[:32]}"

    def _client(self):
        from zvuk_music import Client

        return Client(token=self._token)

    @staticmethod
    def _cover(track) -> str:
        release = getattr(track, "release", None)
        image = getattr(release, "image", None) if release is not None else None
        if isinstance(image, dict):
            src = image.get("src") or ""
        else:
            get_url = getattr(image, "get_url", None)
            if callable(get_url):
                try:
                    return get_url(300, 300) or ""
                except Exception:  # noqa: BLE001 - cover is optional metadata
                    pass
            src = getattr(image, "src", "") or ""
        if src:
            return src.replace("{size}", "300x300")
        get_cover_url = getattr(track, "get_cover_url", None)
        if callable(get_cover_url):
            try:
                return get_cover_url() or ""
            except Exception:  # noqa: BLE001 - cover is optional metadata
                pass
        return ""

    @staticmethod
    def _artist(track) -> str:
        try:
            artist = track.get_artists_str()
        except Exception:  # noqa: BLE001 - metadata fallback
            artist = ""
        if artist:
            return artist
        names = [getattr(a, "title", "") for a in (getattr(track, "artists", None) or [])]
        return ", ".join(n for n in names if n) or "Unknown"

    def _item(self, track, *, row_id: str) -> dict:
        track_id = str(getattr(track, "id", "") or "")
        source_url = f"https://zvuk.com/track/{track_id}"
        return {
            "id": row_id,
            "media_id": self.media_id(track_id),
            "source": self.name,
            "title": getattr(track, "title", None) or "Unknown",
            "artist": self._artist(track),
            "thumbnail": self._cover(track),
            "duration": int(getattr(track, "duration", 0) or 0),
            "url": source_url,
            "source_url": source_url,
        }

    def search(self, query: str, limit: int) -> list[dict]:
        if not self.configured:
            return []
        try:
            result = self._client().search(
                query, limit=limit, tracks=True,
                artists=False, releases=False, playlists=False,
                podcasts=False, episodes=False, profiles=False, books=False,
            )
        except Exception:  # noqa: BLE001 - keep other search sources working
            log.exception("zvuk search failed")
            return []
        tracks = getattr(getattr(result, "tracks", None), "items", None) or []
        items = []
        for track in tracks[:limit]:
            track_id = str(getattr(track, "id", "") or "")
            if not track_id:
                continue
            media_id = self.media_id(track_id)
            items.append(self._item(track, row_id=media_id))
        return items

    def resolve(self, url: str) -> Optional[dict]:
        track_id = self.provider_item_id(url)
        if not self.configured or not track_id:
            return None
        try:
            track = self._client().get_track(track_id)
        except Exception:  # noqa: BLE001 - provider failure means unresolved
            log.exception("zvuk resolve failed")
            return None
        if track is None:
            return None
        return self._item(track, row_id=secrets.token_hex(4))

    @staticmethod
    def _stream_url(client, track_id: str) -> str:
        from zvuk_music import Quality
        from zvuk_music.exceptions import QualityNotAvailableError, SubscriptionRequiredError

        try:
            return client.get_stream_url(track_id, Quality.HIGH)
        except (SubscriptionRequiredError, QualityNotAvailableError):
            return client.get_stream_url(track_id, Quality.MID)

    @staticmethod
    def _fetch_stream(url: str, destination: Path) -> None:
        import httpx

        destination.parent.mkdir(parents=True, exist_ok=True)
        try:
            with httpx.stream(
                "GET", url, follow_redirects=True,
                timeout=httpx.Timeout(120.0, connect=15.0),
                headers={"User-Agent": "Mozilla/5.0"},
            ) as response:
                response.raise_for_status()
                with destination.open("wb") as output:
                    for chunk in response.iter_bytes(chunk_size=64 * 1024):
                        output.write(chunk)
        except Exception:
            destination.unlink(missing_ok=True)
            raise

    def download(self, source_url: str, output_path: Path) -> bool:
        track_id = self.provider_item_id(source_url)
        if not self.configured or not track_id:
            return False
        try:
            stream_url = self._stream_url(self._client(), track_id)
        except Exception:  # noqa: BLE001 - report download failure to storage
            log.exception("zvuk stream url failed")
            return False
        # Anonymous access serves /preview (tens of seconds). Never cache it
        # as if it were the full track: a valid token is required.
        if not stream_url or "/preview" in stream_url:
            log.warning("zvuk returned preview only for track %s", track_id)
            return False
        destination = output_path.with_suffix(".mp3")
        try:
            self._fetch_stream(stream_url, destination)
        except Exception:  # noqa: BLE001 - report download failure to storage
            log.exception("zvuk download failed for track %s", track_id)
            return False
        return destination.is_file() and destination.stat().st_size > 0
