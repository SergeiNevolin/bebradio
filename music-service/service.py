import asyncio
import logging

from config import Settings
from uploads import UploadJobs, UploadStorage
from providers.soundcloud import SoundCloudProvider
from providers.youtube import YouTubeProvider
from providers.zvuk import ZvukProvider
from s3store import S3Store
from storage import MediaStorage

log = logging.getLogger(__name__)


class MediaService:
    def __init__(self, settings: Settings, s3: S3Store | None = None) -> None:
        self.settings = settings
        self.youtube = YouTubeProvider(settings)
        self.soundcloud = SoundCloudProvider(settings)
        self.zvuk = ZvukProvider(settings)
        self.providers = {
            provider.name: provider
            for provider in (self.youtube, self.soundcloud, self.zvuk)
        }
        if not self.zvuk.configured:
            log.warning("ZVUK_TOKEN is not set: Zvuk provider is disabled")
        store = s3 if s3 is not None else S3Store.from_settings(settings)
        self.storage = MediaStorage(settings, self._download, store)
        self.uploads = UploadStorage(settings, store)
        self.upload_jobs = UploadJobs(self.uploads, settings)

    def start(self) -> None:
        self.storage.init()
        self.uploads.init()

    def provider_for_url(self, url: str):
        for provider in self.providers.values():
            matches_url = getattr(provider, "matches_url", None)
            if callable(matches_url) and matches_url(url):
                return provider
        # Unknown hosts keep the old yt-dlp-generic behaviour.
        return self.youtube

    def _download(self, source_url: str, output_path) -> bool:
        return self.provider_for_url(source_url).download(source_url, output_path)

    async def search(self, query: str, limit: int, source: str = "youtube") -> list[dict]:
        provider = self.providers.get(source or "youtube")
        if provider is None:
            raise ValueError(f"Unsupported search source: {source}")
        return await asyncio.to_thread(provider.search, query, limit)

    async def resolve(self, url: str) -> dict | None:
        return await asyncio.to_thread(self.provider_for_url(url).resolve, url)

    async def related(self, source_url: str, limit: int) -> list[str]:
        return await asyncio.to_thread(self.youtube.related, source_url, limit)

    async def captions_from_disk(self, media_id: str, lang: str) -> dict:
        return await asyncio.to_thread(self._read_captions, media_id, lang)

    def _read_captions(self, media_id: str, lang: str) -> dict:
        empty = {"lang": "", "auto": False, "cues": []}
        found = self.storage.captions_data(media_id, lang)
        if found is None:
            return empty
        name, text = found
        try:
            cues = YouTubeProvider.parse_vtt_text(text)
        except OSError:
            return empty
        # media_<hash>.<lang>.vtt  or  media_<hash>.auto.<lang>.vtt
        parts = name.split(".")
        return {
            "lang": parts[-2] if len(parts) >= 3 else "",
            "auto": ".auto." in name,
            "cues": cues,
        }

    async def ensure(self, source_url: str, media_id: str) -> bool:
        return await self.storage.ensure(source_url, media_id)

    def set_references(self, media_ids: list[str]) -> None:
        self.storage.set_references(media_ids)
