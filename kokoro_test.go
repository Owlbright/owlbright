package main

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

func TestSpeechChunks(t *testing.T) {
	text := "Hi there. " + strings.Repeat("This is a longer sentence that keeps going. ", 12) + "Done!"
	c := speechChunks(text)
	if len(c) < 3 || c[0] != "Hi there." {
		t.Fatalf("chunks: %q", c)
	}
	for _, x := range c[1:] {
		if len(x) > 360 {
			t.Fatalf("chunk too long (%d): %q", len(x), x)
		}
	}
	if strings.Join(c, " ") != strings.TrimSpace(strings.Join(strings.Fields(text), " ")) {
		t.Fatalf("text lost:\n%q", c)
	}
	if got := speechChunks("No full stop at the end"); len(got) != 1 {
		t.Fatalf("got %q", got)
	}
	if got := speechChunks("   "); len(got) != 0 {
		t.Fatalf("got %q", got)
	}
}

func TestKokoroVoiceNamesAndSpeed(t *testing.T) {
	if kokoroVoiceID(kokoroDefault) != "af_heart" || kokoroVoiceID("Kokoro George (British, male)") != "bm_george" {
		t.Fatal("voice ids")
	}
	if kokoroVoiceID("Samantha (en_US)") != "" || kokoroVoiceID("") != "" {
		t.Fatal("system voices aren't Kokoro")
	}
	if kokoroSpeed(0) != 1 || kokoroSpeed(175) != 1 || kokoroSpeed(1000) != 2 || kokoroSpeed(10) != 0.5 {
		t.Fatal("speed")
	}
}

func TestSettingsMoveToKokoroVoice(t *testing.T) {
	st := Settings{Version: 9}
	st.Voice.SayVoice = ""
	st = normalizeSettings(st)
	if st.Voice.SayVoice != kokoroDefault {
		t.Fatalf("default voice: %q", st.Voice.SayVoice)
	}
	st = Settings{Version: 9}
	st.Voice.SayVoice = "Samantha (en_US)"
	st = normalizeSettings(st)
	if st.Voice.SayVoice != "Samantha (en_US)" {
		t.Fatal("a picked voice must stay")
	}
	st = Settings{Version: 10}
	st = normalizeSettings(st)
	if st.Voice.SayVoice != "" {
		t.Fatal("choosing System voice after the migration must stick")
	}
}

// Runs the real Kokoro worker: OWLBRIGHT_LIVE_KOKORO=1 go test -run KokoroLive .
func TestKokoroLive(t *testing.T) {
	if os.Getenv("OWLBRIGHT_LIVE_KOKORO") == "" || kokoroPython() == "" {
		t.Skip("set OWLBRIGHT_LIVE_KOKORO=1 with Kokoro installed")
	}
	start := time.Now()
	w, err := startKokoro(kokoroPython())
	if err != nil {
		t.Fatal(err)
	}
	defer w.close()
	t.Logf("started in %v", time.Since(start))
	for i, s := range []string{"Hello.", "This is the second piece, a little longer than the first one."} {
		start = time.Now()
		f, err := w.say(context.Background(), s, "af_heart", 1, i)
		if err != nil {
			t.Fatal(err)
		}
		fi, err := os.Stat(f)
		if err != nil || fi.Size() < 10000 {
			t.Fatalf("wav %v %v", fi, err)
		}
		t.Logf("%q: %v, %d bytes", s, time.Since(start), fi.Size())
	}
}
