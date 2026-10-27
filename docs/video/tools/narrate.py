"""Narration for the video tutorials, using Kokoro TTS.

  narrate.py lines <lines.json> <outdir>
      lines.json is [{"id": ..., "text": ...}]. Writes <outdir>/<id>.wav for
      each line (reusing a clip when its text, voice and speed are unchanged)
      and prints {"id": seconds} as JSON.

  narrate.py mix <timeline.json> <clipdir> <out.wav>
      timeline.json is {"duration": s, "clips": [{"id": ..., "at": s}]}.
      Places each clip at its start time on one track.

Words in pronunciations.json (next to this directory) are replaced with
their IPA spelling after phonemization, so the rest of the sentence keeps
its natural stress.
"""
import hashlib
import json
import os
import sys

import numpy as np
import soundfile as sf

HERE = os.path.dirname(os.path.abspath(__file__))
MODELS = os.environ.get("TS_VIDEO_MODELS", os.path.expanduser("~/.local/share/ts-video/models"))
VOICE = os.environ.get("TS_VIDEO_VOICE", "bm_lewis")
SPEED = float(os.environ.get("TS_VIDEO_SPEED", "1.0"))
RATE = 24000


def phonemes(kokoro, text, pron):
    ph = kokoro.tokenizer.phonemize(text, "en-gb")
    for word, ipa in pron.items():
        if word in text:
            ph = ph.replace(kokoro.tokenizer.phonemize(word, "en-gb"), ipa)
    return ph


def lines(path, outdir):
    from kokoro_onnx import Kokoro

    with open(os.path.join(HERE, "..", "pronunciations.json")) as f:
        pron = json.load(f)
    with open(path) as f:
        items = json.load(f)
    os.makedirs(outdir, exist_ok=True)
    kokoro = None
    durations = {}
    for item in items:
        key = hashlib.sha256(json.dumps([item["text"], VOICE, SPEED, pron], ensure_ascii=False).encode()).hexdigest()[:16]
        wav, stamp = os.path.join(outdir, item["id"] + ".wav"), os.path.join(outdir, item["id"] + ".key")
        if not (os.path.exists(wav) and os.path.exists(stamp) and open(stamp).read() == key):
            kokoro = kokoro or Kokoro(os.path.join(MODELS, "kokoro-v1.0.onnx"), os.path.join(MODELS, "voices-v1.0.bin"))
            samples, rate = kokoro.create(phonemes(kokoro, item["text"], pron), voice=VOICE, speed=SPEED, is_phonemes=True)
            sf.write(wav, samples, rate)
            with open(stamp, "w") as f:
                f.write(key)
            print(f"  narrated {item['id']}", file=sys.stderr)
        durations[item["id"]] = round(sf.info(wav).duration, 3)
    print(json.dumps(durations))


def mix(path, clipdir, out):
    with open(path) as f:
        timeline = json.load(f)
    track = np.zeros(int((timeline["duration"] + 1) * RATE), dtype=np.float32)
    for clip in timeline["clips"]:
        samples, rate = sf.read(os.path.join(clipdir, clip["id"] + ".wav"), dtype="float32")
        assert rate == RATE, f"{clip['id']}: sample rate {rate}"
        start = int(clip["at"] * RATE)
        end = min(len(track), start + len(samples))
        track[start:end] += samples[: end - start]
    peak = float(np.max(np.abs(track))) or 1.0
    sf.write(out, track * min(1.0, 0.89 / peak), RATE)


if __name__ == "__main__":
    if sys.argv[1] == "lines":
        lines(sys.argv[2], sys.argv[3])
    elif sys.argv[1] == "mix":
        mix(sys.argv[2], sys.argv[3], sys.argv[4])
    else:
        sys.exit(__doc__)
