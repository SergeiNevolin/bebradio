import json
from dataclasses import replace
from pathlib import Path
from types import SimpleNamespace

import pytest
from httpx import ASGITransport, AsyncClient


def _fake_ytdlp_result(payloads):
    return SimpleNamespace(returncode=0, stdout="\n".join(json.dumps(p) for p in payloads))


def test_soundcloud_search_maps_results(settings, monkeypatch):
    from providers.soundcloud import SoundCloudProvider

    provider = SoundCloudProvider(settings)
    payload = {
        "id": "64973162",
        "title": "Rusty Nails - Moderat",
        "uploader": "Illusion Superficielle",
        "duration": 270.859,
        "webpage_url": "https://soundcloud.com/illusionsuperficielle/rusty-nails-moderat",
        "thumbnails": [
            {"url": "https://img.test/small.jpg"},
            {"url": "https://img.test/large.jpg"},
        ],
    }
    captured = {}

    def fake_run(args, timeout=60):
        captured["args"] = args
        return _fake_ytdlp_result([payload])

    monkeypatch.setattr(provider, "_run", fake_run)

    items = provider.search("Rusty Nails", 3)

    assert len(items) == 1
    item = items[0]
    assert item["source"] == "soundcloud"
    assert item["title"] == "Rusty Nails - Moderat"
    assert item["artist"] == "Illusion Superficielle"
    assert item["duration"] == 270.859
    assert item["thumbnail"] == "https://img.test/large.jpg"
    assert item["url"] == payload["webpage_url"]
    assert item["media_id"] == provider.media_id("64973162")
    assert "scsearch3:Rusty Nails" in captured["args"]


def test_soundcloud_resolve_and_download(settings, monkeypatch):
    from providers.soundcloud import SoundCloudProvider

    provider = SoundCloudProvider(settings)
    source_url = "https://soundcloud.com/artist/song"
    payload = {
        "id": "12345",
        "title": "Song",
        "uploader": "Artist",
        "duration": 180,
        "webpage_url": source_url,
        "thumbnail": "https://img.test/song.jpg",
    }
    calls = []

    monkeypatch.setattr(provider, "_run", lambda args, timeout=60: calls.append(args) or _fake_ytdlp_result([payload]))

    resolved = provider.resolve(source_url)
    assert resolved["media_id"] == provider.media_id("12345")
    assert resolved["source"] == "soundcloud"
    assert resolved["source_url"] == source_url
    assert len(resolved["id"]) == 8
    assert resolved["id"] != provider.resolve(source_url)["id"]

    calls.clear()
    assert provider.download(source_url, Path("/tmp/media_x.m4a")) is True
    assert len(calls) == 1
    audio = calls[0]
    assert audio[audio.index("-f") + 1] == "bestaudio/best"
    assert audio[audio.index("-o") + 1].endswith("media_x.%(ext)s")
    assert "--write-subs" not in audio


def test_zvuk_disabled_without_token(settings):
    from providers.zvuk import ZvukProvider

    provider = ZvukProvider(settings)

    assert provider.configured is False
    assert provider.search("song", 5) == []
    assert provider.resolve("https://zvuk.com/track/1") is None
    assert provider.download("https://zvuk.com/track/1", Path("/tmp/media_x.m4a")) is False


def test_zvuk_search_and_resolve_map_metadata(settings, monkeypatch):
    from providers.zvuk import ZvukProvider

    provider = ZvukProvider(replace(settings, zvuk_token="token"))
    track = SimpleNamespace(
        id="5896627",
        title="Nothing Else Matters",
        duration=388,
        release=SimpleNamespace(image=SimpleNamespace(src="https://img.test/cover.jpg")),
        get_artists_str=lambda: "Metallica",
    )
    search_calls = []

    def search(query, **kwargs):
        search_calls.append((query, kwargs))
        return SimpleNamespace(tracks=SimpleNamespace(items=[track]))

    client = SimpleNamespace(search=search, get_track=lambda track_id: track)
    monkeypatch.setattr(provider, "_client", lambda: client)

    items = provider.search("Metallica Nothing Else Matters", 3)
    assert len(items) == 1
    assert search_calls[0][0] == "Metallica Nothing Else Matters"
    assert search_calls[0][1]["tracks"] is True
    assert search_calls[0][1]["artists"] is False
    item = items[0]
    assert item["source"] == "zvuk"
    assert item["title"] == "Nothing Else Matters"
    assert item["artist"] == "Metallica"
    assert item["duration"] == 388
    assert item["thumbnail"] == "https://img.test/cover.jpg"
    assert item["url"] == "https://zvuk.com/track/5896627"
    assert item["media_id"] == provider.media_id("5896627")

    resolved = provider.resolve("https://zvuk.com/track/5896627?utm=1")
    assert resolved["media_id"] == provider.media_id("5896627")
    assert resolved["source"] == "zvuk"
    assert resolved["source_url"] == "https://zvuk.com/track/5896627"
    assert len(resolved["id"]) == 8


def test_zvuk_download_falls_back_to_mid_and_writes_mp3(settings, monkeypatch, tmp_path):
    from providers.zvuk import ZvukProvider
    from zvuk_music import Quality
    from zvuk_music.exceptions import SubscriptionRequiredError

    provider = ZvukProvider(replace(settings, zvuk_token="token"))
    requested = []

    def get_stream_url(track_id, quality):
        requested.append(quality)
        if quality == Quality.HIGH:
            raise SubscriptionRequiredError("high needs subscription")
        return "https://cdn.test/track/42/audio.mp3"

    monkeypatch.setattr(provider, "_client", lambda: SimpleNamespace(get_stream_url=get_stream_url))

    def fake_fetch(url, destination):
        assert url == "https://cdn.test/track/42/audio.mp3"
        destination.write_bytes(b"mp3-bytes")

    monkeypatch.setattr(provider, "_fetch_stream", fake_fetch)

    output = tmp_path / "media_x.m4a"
    assert provider.download("https://zvuk.com/track/42", output) is True
    assert requested == [Quality.HIGH, Quality.MID]
    assert (tmp_path / "media_x.mp3").read_bytes() == b"mp3-bytes"


def test_zvuk_refuses_preview_stream(settings, monkeypatch, tmp_path):
    from providers.zvuk import ZvukProvider
    from zvuk_music import Quality
    from zvuk_music.exceptions import SubscriptionRequiredError

    provider = ZvukProvider(replace(settings, zvuk_token="anonymous"))

    def get_stream_url(track_id, quality):
        if quality == Quality.HIGH:
            raise SubscriptionRequiredError("high needs subscription")
        return "https://cdn.test/track/42/preview"

    monkeypatch.setattr(provider, "_client", lambda: SimpleNamespace(get_stream_url=get_stream_url))
    monkeypatch.setattr(provider, "_fetch_stream", lambda *args: pytest.fail("preview must not be fetched"))

    assert provider.download("https://zvuk.com/track/42", tmp_path / "media_x.m4a") is False


def test_media_service_routes_provider_by_url(settings, fake_s3):
    from service import MediaService

    service = MediaService(settings, fake_s3)

    assert service.provider_for_url("https://soundcloud.com/a/b").name == "soundcloud"
    assert service.provider_for_url("https://on.soundcloud.com/abc").name == "soundcloud"
    assert service.provider_for_url("https://zvuk.com/track/42").name == "zvuk"
    assert service.provider_for_url("https://example.com/video").name == "youtube"


@pytest.mark.asyncio
async def test_search_endpoint_forwards_source(settings, fake_s3, monkeypatch):
    from api import create_app
    from service import MediaService

    service = MediaService(settings, fake_s3)
    service.start()
    app = create_app(service)
    captured = {}

    async def search(query, limit, source="youtube"):
        captured.update(query=query, limit=limit, source=source)
        return [{"title": "Hit", "source": source}]

    monkeypatch.setattr(service, "search", search)

    async with AsyncClient(transport=ASGITransport(app=app), base_url="http://test") as client:
        response = await client.post("/v1/search", json={"query": "song", "source": "soundcloud"})

    assert response.status_code == 200
    assert captured == {"query": "song", "limit": 5, "source": "soundcloud"}
    assert response.json()[0]["source"] == "soundcloud"


@pytest.mark.asyncio
async def test_search_endpoint_rejects_unknown_source(settings, fake_s3):
    from api import create_app
    from service import MediaService

    service = MediaService(settings, fake_s3)
    service.start()
    app = create_app(service)

    async with AsyncClient(transport=ASGITransport(app=app), base_url="http://test") as client:
        response = await client.post("/v1/search", json={"query": "song", "source": "unknown"})

    assert response.status_code == 400
