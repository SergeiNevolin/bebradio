import json
from pathlib import Path


def test_provider_media_id_is_stable_and_opaque(settings):
    from providers.youtube import YouTubeProvider

    provider = YouTubeProvider(settings)
    first = provider.media_id("dQw4w9WgXcQ")
    second = provider.media_id("dQw4w9WgXcQ")

    assert first == second
    assert first.startswith("media_")
    assert "dQw4w9WgXcQ" not in first


def test_resolve_returns_media_service_contract(settings, monkeypatch):
    from providers.youtube import YouTubeProvider

    provider = YouTubeProvider(settings)
    payload = {
        "id": "dQw4w9WgXcQ",
        "title": "Song",
        "uploader": "Artist",
        "thumbnail": "https://img.test/song.jpg",
        "duration": 180,
        "webpage_url": "https://youtube.com/watch?v=dQw4w9WgXcQ",
    }

    class Result:
        returncode = 0
        stdout = json.dumps(payload)

    monkeypatch.setattr(provider, "_run", lambda *args, **kwargs: Result())

    result = provider.resolve("https://youtu.be/dQw4w9WgXcQ")

    assert result["media_id"] == provider.media_id("dQw4w9WgXcQ")
    assert result["title"] == "Song"
    # Identity travels with the data: a fresh row id per call.
    assert len(result["id"]) == 8
    again = provider.resolve("https://youtu.be/dQw4w9WgXcQ")
    assert again["id"] != result["id"]
    assert again["media_id"] == result["media_id"]


def test_search_skips_invalid_json_and_empty_items(settings, monkeypatch):
    from providers.youtube import YouTubeProvider

    provider = YouTubeProvider(settings)

    class Result:
        returncode = 0
        stdout = "not json\n" + json.dumps({"title": "Missing ID"}) + "\n" + json.dumps({"id": "abc12345678", "title": "Found"})

    monkeypatch.setattr(provider, "_run", lambda *args, **kwargs: Result())

    result = provider.search("found", 5)

    assert len(result) == 1
    assert result[0]["title"] == "Found"
    assert result[0]["media_id"].startswith("media_")


def test_download_fetches_audio_only(settings, monkeypatch):
    from providers.youtube import YouTubeProvider

    provider = YouTubeProvider(settings)
    calls = []

    def fake_run(args, timeout=60):
        calls.append(args)
        return object()  # truthy => success

    monkeypatch.setattr(provider, "_run", fake_run)

    ok = provider.download("https://youtu.be/x", Path("/tmp/media_x.m4a"))

    assert ok is True
    assert len(calls) == 1
    audio = calls[0]
    assert "--write-subs" not in audio and "--write-auto-subs" not in audio
    assert "-f" in audio and audio[audio.index("-f") + 1] == "bestaudio/best"
    assert "-o" in audio and audio[audio.index("-o") + 1].endswith("media_x.%(ext)s")


def test_download_returns_false_when_audio_pass_fails(settings, monkeypatch):
    from providers.youtube import YouTubeProvider

    provider = YouTubeProvider(settings)
    calls = []

    def fake_run(args, timeout=60):
        calls.append(args)
        return None  # audio pass fails

    monkeypatch.setattr(provider, "_run", fake_run)

    assert provider.download("https://youtu.be/x", Path("/tmp/media_x.m4a")) is False
    assert len(calls) == 1


def test_parse_vtt_removes_tags_and_decodes_entities(settings):
    from providers.youtube import YouTubeProvider

    raw = """WEBVTT\n\n00:00:01.000 --> 00:00:03.500\n<b>Hello &amp; welcome</b>\n"""

    cues = YouTubeProvider._parse_vtt(raw)

    assert cues == [{"start": 1.0, "dur": 2.5, "text": "Hello & welcome"}]


def test_parse_vtt_file_reads_and_parses(settings, tmp_path):
    from providers.youtube import YouTubeProvider

    vtt = tmp_path / "media_x.en.vtt"
    vtt.write_text(
        "WEBVTT\n\n00:00:01.000 --> 00:00:03.000 align:start position:0%\n"
        "<00:00:01.240><c>Hello</c> there\n"
    )

    assert YouTubeProvider.parse_vtt_file(vtt) == [
        {"start": 1.0, "dur": 2.0, "text": "Hello there"}
    ]
