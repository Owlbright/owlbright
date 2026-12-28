# Owlbright read-aloud worker: keeps Kokoro loaded and turns text into WAV
# files. One JSON request per line on stdin, one JSON reply per line on stdout.
import json
import sys
import wave

import re
import types
import unicodedata

import numpy as np


# Kokoro's text front end (misaki) uses espeak-ng for words missing from its
# dictionary. espeak-ng and phonemizer are GPL, so they aren't installed; this
# module stands in for misaki.espeak with a fallback of our own: try the word
# without accents, then as dictionary pieces ("Owlbright" = owl + bright), and spell
# short all-caps abbreviations letter by letter. Anything else is skipped.
# Names Owlbright says often that no dictionary has, as sound-alike words.
SOUNDS_LIKE = {"kokoro": "co co row", "qwen": "chew when", "ollama": "oh llama", "mlx": "M L X", "gguf": "G G U F",
               "deepseek": "deep seek", "lmstudio": "L M studio", "ds4": "D S four"}


class _Fallback:
    def __init__(self, british=False, **_):
        self.british = british
        self.g2p = None
        self.busy = False

    def _say(self, text):
        if self.g2p is None:
            from misaki import en
            self.g2p = en.G2P(trf=False, british=self.british, fallback=None, unk="")
        ps, tokens = self.g2p(text)
        if not ps or any(t.phonemes in (None, "") for t in tokens if t.text.strip() and t.text.isalpha()):
            return None
        return ps

    def _pieces(self, w, memo):
        # Fewest dictionary pieces (at least 2 letters each) that make up w.
        if w in memo:
            return memo[w]
        best = None
        ps = self._say(w) if len(w) >= 2 else None
        if ps:
            best = [ps]
        else:
            for i in range(len(w) - 2, 1, -1):
                head = self._say(w[:i])
                if not head:
                    continue
                rest = self._pieces(w[i:], memo)
                if rest and (best is None or 1 + len(rest) < len(best)):
                    best = [head] + rest
        memo[w] = best
        return best

    def __call__(self, tk):
        if self.busy:
            return (None, None)
        self.busy = True
        try:
            word = tk.text
            plain = unicodedata.normalize("NFKD", word).encode("ascii", "ignore").decode()
            if plain and plain != word:
                ps = self._say(plain)
                if ps:
                    return (ps, 2)
            w = plain or word
            alike = SOUNDS_LIKE.get(w.lower())
            if alike:
                ps = self._say(alike)
                if ps:
                    return (ps, 2)
            camel = re.findall(r"[A-Z]+(?![a-z])|[A-Z]?[a-z]+|[0-9]+", w)
            if len(camel) > 1 and "".join(camel) == w:
                said = [self._say(" ".join(c) if c.isupper() else c) for c in camel]
                if all(said):
                    return (" ".join(said), 2)
            if not w.isalpha():
                return (None, None)
            if w.isupper() and len(w) <= 5:  # an abbreviation: spell it
                ps = self._say(" ".join(w))
                return (ps, 1) if ps else (None, None)
            parts = self._pieces(w.lower(), {}) if len(w) <= 20 else None
            if parts and len(parts) <= 4:
                return ("".join(parts), 1)
            return (None, None)
        finally:
            self.busy = False


_espeak = types.ModuleType("misaki.espeak")
_espeak.EspeakFallback = _Fallback
sys.modules["misaki.espeak"] = _espeak

from mlx_audio.tts.utils import load_model  # noqa: E402

MODEL = sys.argv[1] if len(sys.argv) > 1 else "mlx-community/Kokoro-82M-bf16"
model = load_model(model_path=MODEL)
print(json.dumps({"ready": True}), flush=True)

for line in sys.stdin:
    try:
        req = json.loads(line)
        voice = req.get("voice") or "af_heart"
        parts = []
        rate = 24000
        for r in model.generate(text=req["text"], voice=voice, speed=float(req.get("speed") or 1.0),
                                lang_code=voice[0], split_pattern=r"\n+"):
            parts.append(np.array(r.audio, dtype=np.float32).reshape(-1))
            rate = r.sample_rate
        audio = np.concatenate(parts) if parts else np.zeros(0, dtype=np.float32)
        pcm = (np.clip(audio, -1, 1) * 32767).astype("<i2")
        with wave.open(req["out"], "wb") as w:
            w.setnchannels(1)
            w.setsampwidth(2)
            w.setframerate(rate)
            w.writeframes(pcm.tobytes())
        print(json.dumps({"ok": True}), flush=True)
    except Exception as e:  # report and keep serving
        print(json.dumps({"ok": False, "error": str(e)[:300]}), flush=True)
